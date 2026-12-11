package server

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/converter"
)

//go:embed web/*
var webFS embed.FS

type Server struct {
	cfgPath    string
	cfg        config.Config
	mu         sync.Mutex
	templateMu sync.Mutex
	uploads    map[string]uploadEntry
	outputs    map[string]outputEntry
	workDir    string
	version    string
	httpServer *http.Server
}

type uploadEntry struct {
	Path      string
	Name      string
	CreatedAt time.Time
}

type outputEntry struct {
	Path      string
	Name      string
	CreatedAt time.Time
	Temporary bool
}

func New(cfgPath string, cfg config.Config, version string) (*Server, error) {
	workDir := filepath.Join(os.TempDir(), "sayt-vigruzka")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, fmt.Errorf("create work dir: %w", err)
	}
	cleanupStaleUpdateInstallers(workDir)
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	return &Server{
		cfgPath: cfgPath,
		cfg:     cfg,
		uploads: map[string]uploadEntry{},
		outputs: map[string]outputEntry{},
		workDir: workDir,
		version: version,
	}, nil
}

func (s *Server) Router() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/config/reset", s.handleConfigReset)
	mux.HandleFunc("/api/mail/settings", s.handleMailSettings)
	mux.HandleFunc("/api/mail/send", s.handleMailSend)
	mux.HandleFunc("/api/output-directory/select", s.handleSelectOutputDirectory)
	mux.HandleFunc("/api/output-directory/clear", s.handleClearOutputDirectory)
	mux.HandleFunc("/api/update", s.handleUpdate)
	mux.HandleFunc("/api/inspect", s.handleInspect)
	mux.HandleFunc("/api/template", s.handleTemplate)
	mux.HandleFunc("/api/template/import", s.handleTemplateImport)
	mux.HandleFunc("/api/categories", s.handleCategories)
	mux.HandleFunc("/api/convert", s.handleConvert)
	mux.HandleFunc("/api/download/", s.handleDownload)
	mux.HandleFunc("/api/shutdown", s.handleShutdown)
	mux.HandleFunc("/api/health", s.handleHealth)

	// Static files are embedded in the executable. Never let a browser keep an
	// older embedded UI after the running executable has been updated.
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		// SPA-ish: serve index.html for root
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			data, err := fs.ReadFile(sub, "index.html")
			if err != nil {
				http.Error(w, "index not found", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(data)
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	return withLogging(mux)
}

func (s *Server) Run(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	actualAddr := ln.Addr().String()
	baseURL := "http://" + actualAddr
	browserURL := baseURL + "/?app_version=" + url.QueryEscape(s.version)
	log.Printf("Сервер запущен: %s", baseURL)
	log.Printf("Конфиг: %s", s.cfgPath)
	log.Printf("Рабочая папка: %s", s.workDir)

	s.httpServer = &http.Server{
		Handler:           s.Router(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	// Open browser after listener is ready.
	if os.Getenv("SAYT_VIGRUZKA_NO_OPEN") != "1" {
		go func() {
			time.Sleep(300 * time.Millisecond)
			OpenBrowser(browserURL)
		}()
	}

	// Periodic cleanup
	go s.cleanupLoop()

	if err := s.httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (s *Server) cleanupLoop() {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		s.cleanupOldFiles()
	}
}

func (s *Server) cleanupOldFiles() {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-2 * time.Hour)
	for id, e := range s.uploads {
		if e.CreatedAt.Before(cutoff) {
			_ = os.Remove(e.Path)
			delete(s.uploads, id)
		}
	}
	for id, e := range s.outputs {
		if !e.CreatedAt.Before(cutoff) {
			continue
		}
		if e.Temporary {
			_ = os.Remove(e.Path)
			delete(s.outputs, id)
			continue
		}
		if _, err := os.Stat(e.Path); err != nil {
			delete(s.outputs, id)
		}
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"app":     "sayt-vigruzka",
		"version": s.version,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		cfg := publicConfig(s.cfg)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPost:
		if !isSameLocalOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Изменять настройки можно только из окна приложения"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		var cfg config.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный JSON: " + err.Error()})
			return
		}
		incomingPassword := strings.TrimSpace(cfg.Settings.Mail.Password)
		cfg.Settings.Mail.Password = ""
		cfg.Normalize()
		cfg.Migrate()
		if err := cfg.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Ошибка в конфиге: " + err.Error()})
			return
		}

		s.mu.Lock()
		if incomingPassword == "" {
			cfg.Settings.Mail.Password = s.cfg.Settings.Mail.Password
		} else {
			protectedPassword, err := protectSecret(incomingPassword)
			if err != nil {
				s.mu.Unlock()
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось безопасно сохранить пароль почты: " + err.Error()})
				return
			}
			cfg.Settings.Mail.Password = protectedPassword
		}
		conflicts := cfg.AliasConflicts()
		saveErr := config.Save(s.cfgPath, cfg)
		s.cfg = cfg
		responseConfig := publicConfig(cfg)
		s.mu.Unlock()

		resp := map[string]any{"ok": true, "config": responseConfig, "alias_conflicts": conflicts}
		if saveErr != nil {
			resp["warning"] = "Настройки применены, но не сохранены на диск: " + saveErr.Error()
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		methodNotAllowed(w)
	}
}

func publicConfig(cfg config.Config) config.Config {
	cfg.Settings.Mail.Password = ""
	return cfg
}

func (s *Server) handleConfigReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Сбрасывать настройки можно только из окна приложения"})
		return
	}
	cfg := config.DefaultConfig()
	saveErr := config.Save(s.cfgPath, cfg)
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	resp := map[string]any{"ok": true, "config": cfg}
	if saveErr != nil {
		resp["warning"] = "Настройки сброшены, но не сохранены на диск: " + saveErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleInspect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	// limit upload size (100 MB)
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать файл: " + err.Error()})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Файл не загружен: " + err.Error()})
		return
	}
	defer file.Close()

	filename := filepath.Base(header.Filename)
	if !strings.HasSuffix(strings.ToLower(filename), ".xlsx") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Поддерживаются только файлы .xlsx"})
		return
	}

	token := randomID()
	savePath := filepath.Join(s.workDir, "upload_"+token+"_"+sanitizeName(filename))
	if err := saveUploadedFile(file, savePath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить файл: " + err.Error()})
		return
	}

	s.mu.Lock()
	cfg := s.cfg
	s.uploads[token] = uploadEntry{Path: savePath, Name: filename, CreatedAt: time.Now()}
	s.mu.Unlock()

	headerRow := 0
	if v := strings.TrimSpace(r.FormValue("header_row")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			headerRow = n
		}
	}
	sheetName := strings.TrimSpace(r.FormValue("sheet_name"))

	result, err := converter.Inspect(savePath, cfg, headerRow, sheetName)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Ошибка чтения файла: " + err.Error()})
		return
	}
	// Show the original file name, not the internal upload temp name.
	result.Source.FileName = filename

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"source_token": token,
		"result":       result,
	})
}

func (s *Server) handleCategories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	query := r.URL.Query()
	token := strings.TrimSpace(query.Get("source_token"))
	if token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не указан исходный файл"})
		return
	}
	columnIndex, err := strconv.Atoi(query.Get("column_index"))
	if err != nil || columnIndex < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный индекс столбца"})
		return
	}

	s.mu.Lock()
	cfg := s.cfg
	entry, ok := s.uploads[token]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Исходный файл не найден. Загрузите файл заново."})
		return
	}
	if _, err := os.Stat(entry.Path); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Исходный файл недоступен. Загрузите файл заново."})
		return
	}

	headerRow := cfg.Settings.HeaderRow
	if value := strings.TrimSpace(query.Get("header_row")); value != "" {
		if parsed, parseErr := strconv.Atoi(value); parseErr == nil && parsed > 0 {
			headerRow = parsed
		}
	}
	categories, err := converter.UniqueColumnValues(entry.Path, headerRow, query.Get("sheet_name"), columnIndex)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать значения столбца: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": categories})
}

type convertRequest struct {
	SourceToken          string            `json:"source_token"`
	HeaderRow            int               `json:"header_row"`
	SheetName            string            `json:"sheet_name"`
	Mapping              map[string]int    `json:"mapping"`
	IncludeLegend        *bool             `json:"include_legend"`
	CategoryReplacements map[string]string `json:"category_replacements"`
	CategoryOverrides    map[int]string    `json:"category_overrides"`
	TemplateMode         bool              `json:"template_mode"`
}

func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	var req convertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный JSON: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.SourceToken) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не указан source_token. Сначала загрузите файл."})
		return
	}

	s.mu.Lock()
	cfg := s.cfg
	entry, ok := s.uploads[req.SourceToken]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Исходный файл не найден. Загрузите файл заново."})
		return
	}
	if _, err := os.Stat(entry.Path); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Исходный файл недоступен. Загрузите файл заново."})
		return
	}

	var templateCategories map[string]string
	if req.TemplateMode {
		items, err := s.readTemplate()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось загрузить шаблон: " + err.Error()})
			return
		}
		if len(items) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Режим шаблона включён, но шаблон пуст. Сначала загрузите или заполните шаблон."})
			return
		}
		templateCategories = make(map[string]string, len(items))
		for _, item := range items {
			templateCategories[item.Barcode] = item.Category
		}
	}

	importerName := ""
	if importerIndex, mapped := req.Mapping["prop_importer"]; mapped && importerIndex >= 0 {
		importerValue, err := converter.FirstNonEmptyColumnValue(entry.Path, req.HeaderRow, req.SheetName, importerIndex)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось определить импортёра для имени файла: " + err.Error()})
			return
		}
		importerName = importerValue
	}
	outName := converter.DefaultOutputName(importerName, time.Now())
	outID := randomID()
	outPath := filepath.Join(s.workDir, "out_"+outID+"_"+sanitizeName(outName))
	temporaryOutput := true
	savedPath := ""
	if configuredDirectory := strings.TrimSpace(cfg.Settings.OutputDirectory); configuredDirectory != "" {
		outputDirectory, err := filepath.Abs(filepath.Clean(configuredDirectory))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный путь сохранения: " + err.Error()})
			return
		}
		if err := os.MkdirAll(outputDirectory, 0o755); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось открыть папку сохранения: " + err.Error()})
			return
		}
		outPath, outName, err = reserveAvailableOutputPath(outputDirectory, outName)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось выбрать имя выходного файла: " + err.Error()})
			return
		}
		temporaryOutput = false
		savedPath = outPath
	}

	result, err := converter.Convert(cfg, converter.ConvertRequest{
		SourcePath:           entry.Path,
		HeaderRow:            req.HeaderRow,
		SheetName:            req.SheetName,
		Mapping:              req.Mapping,
		OutputPath:           outPath,
		IncludeLegend:        req.IncludeLegend,
		CategoryReplacements: req.CategoryReplacements,
		CategoryOverrides:    req.CategoryOverrides,
		TemplateMode:         req.TemplateMode,
		TemplateCategories:   templateCategories,
	})
	if err != nil {
		_ = os.Remove(outPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Ошибка конвертации: " + err.Error()})
		return
	}

	s.mu.Lock()
	s.outputs[outID] = outputEntry{Path: outPath, Name: outName, CreatedAt: time.Now(), Temporary: temporaryOutput}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"download_id": outID,
		"file_name":   outName,
		"saved_path":  savedPath,
		"result":      result,
	})
}

func reserveAvailableOutputPath(directory, filename string) (string, string, error) {
	filename = sanitizeName(filepath.Base(filename))
	ext := filepath.Ext(filename)
	base := strings.TrimSuffix(filename, ext)
	for suffix := 0; suffix < 10000; suffix++ {
		candidate := filename
		if suffix > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", base, suffix, ext)
		}
		path := filepath.Join(directory, candidate)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			return "", "", err
		}
		return path, candidate, nil
	}
	return "", "", fmt.Errorf("не удалось подобрать свободное имя после 9999 попыток")
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/download/")
	id = strings.TrimSpace(id)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не указан id"})
		return
	}
	s.mu.Lock()
	entry, ok := s.outputs[id]
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Файл не найден"})
		return
	}
	f, err := os.Open(entry.Path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Файл недоступен"})
		return
	}
	defer f.Close()
	stat, _ := f.Stat()

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", contentDisposition(entry.Name))
	if stat != nil {
		w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Приложение останавливается..."})
	go func() {
		time.Sleep(300 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if s.httpServer != nil {
			_ = s.httpServer.Shutdown(ctx)
		}
	}()
}

func contentDisposition(filename string) string {
	// RFC 5987-ish: provide both ASCII fallback and UTF-8 encoded filename*.
	safe := sanitizeASCII(filename)
	if safe == "" {
		safe = "download.xlsx"
	}
	return fmt.Sprintf("attachment; filename=\"%s\"; filename*=UTF-8''%s", safe, urlEncode(filename))
}

func sanitizeASCII(name string) string {
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteRune('_')
		}
		// drop non-ascii
	}
	return b.String()
}

func urlEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func saveUploadedFile(src multipart.File, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

func sanitizeName(name string) string {
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteRune('_')
		} else if r > 127 {
			// keep unicode letters/digits (Cyrillic) - but for filename safety replace with _
			// actually better keep them? On Windows it's fine. But mixed is messy.
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "file.xlsx"
	}
	return out
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func methodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

func OpenBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// Prefer app mode (no browser tabs/address bar), maximized window.
		if browser := findWindowsBrowser(); browser != "" {
			cmd = browserAppCommand(browser, url)
		} else {
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
		}
	case "darwin":
		// Try Chrome/Edge app mode first; fall back to default browser.
		for _, c := range []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		} {
			if _, err := os.Stat(c); err == nil {
				cmd = exec.Command(c, "--app="+url)
				break
			}
		}
		if cmd == nil {
			cmd = exec.Command("open", url)
		}
	default:
		// linux
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium-browser", "chromium", "microsoft-edge", "microsoft-edge-stable"} {
			if p, err := exec.LookPath(name); err == nil {
				cmd = exec.Command(p, "--app="+url)
				break
			}
		}
		if cmd == nil {
			if _, err := exec.LookPath("xdg-open"); err == nil {
				cmd = exec.Command("xdg-open", url)
			} else {
				cmd = exec.Command("cmd.exe", "/c", "start", url)
			}
		}
	}
	if cmd == nil {
		return
	}
	_ = cmd.Start()
}

func browserAppCommand(browserPath, url string) *exec.Cmd {
	escapedBrowser := strings.ReplaceAll(browserPath, "'", "''")
	escapedURL := strings.ReplaceAll(url, "'", "''")
	// Start maximized via PowerShell so the window fills the screen but keeps the taskbar visible.
	ps := fmt.Sprintf("Start-Process -FilePath '%s' -ArgumentList '--app=%s --start-maximized' -WindowStyle Maximized", escapedBrowser, escapedURL)
	return exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-Command", ps)
}

func findWindowsBrowser() string {
	// PATH first.
	for _, name := range []string{"msedge.exe", "chrome.exe"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	// Common install locations.
	localAppData := os.Getenv("LOCALAPPDATA")
	programFiles := os.Getenv("ProgramFiles")
	programFilesX86 := os.Getenv("ProgramFiles(x86)")
	candidates := []string{
		filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

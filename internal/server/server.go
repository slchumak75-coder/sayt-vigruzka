// Package server — локальный веб-интерфейс программы: HTTP-сервер на
// 127.0.0.1, раздаёт встроенную HTML-страницу и JSON-API.
//
// Все данные обрабатываются локально: файл никуда не отправляется,
// сервер не слушает внешние адреса.
package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/columns"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/convert"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/mapping"
)

//go:embed web
var webFS embed.FS

// maxUpload — ограничение размера загружаемого файла.
const maxUpload = 100 << 20 // 100 МБ

// maxProfileSize — ограничение размера JSON профиля.
const maxProfileSize = 2 << 20 // 2 МБ

// profilesDir — каталог профилей (относительно рабочей каталога,
// обычно это каталог с .exe).
const profilesDir = "profiles"

// profileNameRe — допустимые имена профилей (кириллица, латиница, цифры).
var profileNameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}_\- ]{0,63}$`)

// Config — параметры запуска сервера.
type Config struct {
	Port        int
	OpenBrowser bool
	Version     string
}

// Run поднимает сервер и (по желанию) открывает браузер.
func Run(cfg Config) error {
	version := cfg.Version
	if version == "" {
		version = "dev"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		serveEmbedded(w, r, "web/index.html", "text/html; charset=utf-8")
	})
	mux.HandleFunc("GET /style.css", func(w http.ResponseWriter, r *http.Request) {
		serveEmbedded(w, r, "web/style.css", "text/css; charset=utf-8")
	})
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) {
		serveEmbedded(w, r, "web/app.js", "application/javascript; charset=utf-8")
	})
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"version": version})
	})
	mux.HandleFunc("GET /api/defaults", handleDefaults)
	mux.HandleFunc("POST /api/parse", handleParse)
	mux.HandleFunc("POST /api/preview", handlePreview)
	mux.HandleFunc("POST /api/convert", handleConvert)
	mux.HandleFunc("GET /api/profiles", handleProfilesList)
	mux.HandleFunc("GET /api/profiles/{name}", handleProfileGet)
	mux.HandleFunc("POST /api/profiles/{name}", handleProfileSave)
	mux.HandleFunc("DELETE /api/profiles/{name}", handleProfileDelete)

	ln, port, err := listen(cfg.Port)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	fmt.Printf("Конвертер запущен: %s\nОткройте эту страницу в браузере (она откроется автоматически).\n", url)
	fmt.Println("Для остановки закройте это окно или нажмите Ctrl+C.")
	if cfg.OpenBrowser {
		openBrowser(url)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}

// listen слушает 127.0.0.1:port; если порт занят — ищет следующие
// до 30 вариантов, затем берёт любой свободный.
func listen(port int) (net.Listener, int, error) {
	if port <= 0 {
		port = 8765
	}
	for p := port; p < port+30; p++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err == nil {
			return ln, p, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, 0, fmt.Errorf("не удалось открыть порт: %w", err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func serveEmbedded(w http.ResponseWriter, r *http.Request, path, contentType string) {
	data, err := webFS.ReadFile(path)
	if err != nil {
		http.Error(w, "файл интерфейса не найден", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// colInfo — описание столбца формата для интерфейса.
type colInfo struct {
	ID          int    `json:"id"`
	Key         string `json:"key"`
	Description string `json:"description"`
	AsText      bool   `json:"asText"`
}

func handleDefaults(w http.ResponseWriter, r *http.Request) {
	cols := make([]colInfo, 0, len(columns.All))
	for _, c := range columns.All {
		cols = append(cols, colInfo{ID: c.ID, Key: c.Key, Description: c.Description, AsText: c.AsText})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"columns": cols,
		"mapping": mapping.Default(),
	})
}

// readUpload достаёт из запроса файл и профиль сопоставления.
func readUpload(r *http.Request) (*mapping.Mapping, []byte, string, error) {
	if err := r.ParseMultipartForm(maxUpload); err != nil {
		return nil, nil, "", fmt.Errorf("не удалось прочитать запрос: %w", err)
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		return nil, nil, "", fmt.Errorf("файл не передан (нужно поле «file»)")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxUpload+1))
	if err != nil {
		return nil, nil, "", fmt.Errorf("не удалось прочитать файл: %w", err)
	}
	if len(data) > maxUpload {
		return nil, nil, "", fmt.Errorf("файл больше %d МБ", maxUpload>>20)
	}

	m := mapping.Default()
	if js := strings.TrimSpace(r.FormValue("mapping")); js != "" {
		m = &mapping.Mapping{}
		if err := json.Unmarshal([]byte(js), m); err != nil {
			return nil, nil, "", fmt.Errorf("некорректные настройки сопоставления: %w", err)
		}
	}
	m.NormalizeFill()
	return m, data, hdr.Filename, nil
}

func openWorkbook(data []byte) (*excelize.File, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть Excel-файл: %w", err)
	}
	return f, nil
}

// parseResponse — ответ /api/parse.
type parseResponse struct {
	Filename string `json:"filename"`
	convert.ParseInfo
}

func handleParse(w http.ResponseWriter, r *http.Request) {
	m, data, filename, err := readUpload(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	f, err := openWorkbook(data)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer f.Close()

	info, err := convert.Parse(f, m)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, parseResponse{Filename: filename, ParseInfo: *info})
}

func handlePreview(w http.ResponseWriter, r *http.Request) {
	m, data, _, err := readUpload(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := convert.Preview(bytes.NewReader(data), m, 15)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func handleConvert(w http.ResponseWriter, r *http.Request) {
	m, data, filename, err := readUpload(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := convert.Convert(bytes.NewReader(data), m)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}

	base := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	base = sanitizeFilename(base)
	if base == "" {
		base = "выгрузка"
	}
	outName := base + "_выгрузка.xlsx"

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition",
		"attachment; filename*=UTF-8''"+urlPathEscape(outName))
	w.Header().Set("X-Row-Count", fmt.Sprint(res.RowCount))
	_, _ = w.Write(res.Buffer.Bytes())
}

// urlPathEscape кодирует имя файла для filename* (RFC 5987).
func urlPathEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || strings.ContainsRune("-_.~", r) {
			b.WriteRune(r)
			continue
		}
		for _, by := range []byte(string(r)) {
			fmt.Fprintf(&b, "%%%02X", by)
		}
	}
	return b.String()
}

func sanitizeFilename(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\n', '\r', '\t':
			return '_'
		default:
			return r
		}
	}, s)
	return strings.TrimSpace(s)
}

// --- профили ----------------------------------------------------------------

func profilePath(name string) (string, error) {
	if !profileNameRe.MatchString(name) {
		return "", fmt.Errorf("недопустимое имя профиля (буквы, цифры, пробелы, «-», «_»; до 64 символов)")
	}
	return filepath.Join(profilesDir, name+".json"), nil
}

func handleProfilesList(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(profilesDir)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"profiles": []string{}})
			return
		}
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, strings.TrimSuffix(e.Name(), ".json"))
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{"profiles": names})
}

func handleProfileGet(w http.ResponseWriter, r *http.Request) {
	path, err := profilePath(r.PathValue("name"))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			jsonError(w, http.StatusNotFound, "профиль не найден")
			return
		}
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

func handleProfileSave(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	path, err := profilePath(name)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxProfileSize+1))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body) > maxProfileSize {
		jsonError(w, http.StatusBadRequest, "профиль слишком большой")
		return
	}
	m := &mapping.Mapping{}
	if err := json.Unmarshal(body, m); err != nil {
		jsonError(w, http.StatusBadRequest, "некорректный JSON профиля: "+err.Error())
		return
	}
	m.NormalizeFill()
	m.Name = name
	saved, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.MkdirAll(profilesDir, 0o755); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.WriteFile(path, saved, 0o644); err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name})
}

func handleProfileDelete(w http.ResponseWriter, r *http.Request) {
	path, err := profilePath(r.PathValue("name"))
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

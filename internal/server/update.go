package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const maxUpdateInstallerSize = 250 << 20

var updateInstallerName = regexp.MustCompile(`(?i)^sayt-vigruzka-[a-z0-9._-]+-setup\.exe$`)
var updateInstallerDuplicateSuffix = regexp.MustCompile(`(?i)\s+\(\d+\)\.exe$`)

func normalizeUpdateInstallerName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	return updateInstallerDuplicateSuffix.ReplaceAllString(name, ".exe")
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Запуск установщика разрешён только из окна приложения"})
		return
	}
	if runtime.GOOS != "windows" {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "Запуск Windows-установщика доступен только в Windows"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUpdateInstallerSize)
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать установщик: " + err.Error()})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выберите установщик .exe"})
		return
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > maxUpdateInstallerSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "Размер установщика должен быть не более 250 МБ"})
		return
	}
	filename := normalizeUpdateInstallerName(header.Filename)
	if !updateInstallerName.MatchString(filename) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выберите установщик sayt-vigruzka-*-setup.exe; portable .exe не подходит для обновления"})
		return
	}

	installerPath := filepath.Join(s.workDir, "update_"+randomID()+"_"+sanitizeName(filename))
	if err := saveUploadedFile(file, installerPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить установщик: " + err.Error()})
		return
	}
	if err := validateWindowsExecutable(installerPath); err != nil {
		_ = os.Remove(installerPath)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выбранный файл не похож на Windows-установщик: " + err.Error()})
		return
	}

	command := exec.Command(installerPath)
	command.Dir = filepath.Dir(installerPath)
	if err := command.Start(); err != nil {
		_ = os.Remove(installerPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось запустить установщик: " + err.Error()})
		return
	}
	go func() {
		_ = command.Wait()
	}()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Установщик запущен. Приложение сейчас закроется."})
	go func() {
		time.Sleep(700 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if s.httpServer != nil {
			_ = s.httpServer.Shutdown(ctx)
		}
	}()
}

func isSameLocalOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if !strings.EqualFold(parsed.Host, r.Host) {
		return false
	}
	host := strings.Trim(parsed.Hostname(), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateWindowsExecutable(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	var signature [2]byte
	if _, err := io.ReadFull(file, signature[:]); err != nil {
		return err
	}
	if signature[0] != 'M' || signature[1] != 'Z' {
		return errors.New("отсутствует заголовок MZ")
	}
	return nil
}

func cleanupStaleUpdateInstallers(directory string) {
	paths, err := filepath.Glob(filepath.Join(directory, "update_*_sayt-vigruzka-*-setup.exe"))
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-48 * time.Hour)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
	}
}

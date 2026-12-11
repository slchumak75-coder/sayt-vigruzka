package server

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func (s *Server) handleSelectOutputDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Выбирать папку сохранения можно только из окна приложения"})
		return
	}
	if runtime.GOOS != "windows" {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "Выбор папки сохранения через окно приложения доступен только в Windows"})
		return
	}

	s.mu.Lock()
	currentDirectory := s.cfg.Settings.OutputDirectory
	s.mu.Unlock()

	selectedDirectory, canceled, err := pickOutputDirectory(r.Context(), currentDirectory)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось выбрать папку сохранения: " + err.Error()})
		return
	}
	if canceled {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "canceled": true, "output_directory": currentDirectory})
		return
	}

	selectedDirectory = strings.TrimSpace(selectedDirectory)
	if selectedDirectory == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Окно выбора вернуло пустой путь"})
		return
	}
	absoluteDirectory, err := filepath.Abs(filepath.Clean(selectedDirectory))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный путь к папке: " + err.Error()})
		return
	}
	info, err := os.Stat(absoluteDirectory)
	if err != nil || !info.IsDir() {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выбранная папка недоступна"})
		return
	}

	saveErr := s.persistOutputDirectory(absoluteDirectory)
	response := map[string]any{"ok": true, "output_directory": absoluteDirectory}
	if saveErr != nil {
		response["warning"] = "Папка применена, но настройки не сохранены на диск: " + saveErr.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleClearOutputDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Изменять папку сохранения можно только из окна приложения"})
		return
	}

	saveErr := s.persistOutputDirectory("")
	response := map[string]any{"ok": true, "output_directory": ""}
	if saveErr != nil {
		response["warning"] = "Настройки применены, но не сохранены на диск: " + saveErr.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) persistOutputDirectory(directory string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg := s.cfg
	cfg.Settings.OutputDirectory = strings.TrimSpace(directory)
	cfg.Normalize()
	err := config.Save(s.cfgPath, cfg)
	s.cfg = cfg
	return err
}

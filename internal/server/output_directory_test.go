package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestClearOutputDirectoryPersistsAndKeepsOtherSettings(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.DefaultConfig()
	cfg.Settings.OutputDirectory = filepath.Join(t.TempDir(), "exports")
	cfg.Settings.Mail.Host = "smtp.example.com"
	srv, err := New(configPath, cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/output-directory/clear", nil)
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("clear output directory status = %d, body=%s", response.Code, response.Body.String())
	}

	saved, exists, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if !exists {
		t.Fatal("saved config file does not exist")
	}
	if saved.Settings.OutputDirectory != "" {
		t.Fatalf("saved output directory = %q, want empty", saved.Settings.OutputDirectory)
	}
	if saved.Settings.Mail.Host != "smtp.example.com" {
		t.Fatalf("clearing output directory changed SMTP settings: %+v", saved.Settings.Mail)
	}
}

func TestOutputDirectoryActionsRejectCrossOriginRequests(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	for _, path := range []string{"/api/output-directory/select", "/api/output-directory/clear"} {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, nil)
		request.Header.Set("Origin", "https://attacker.example")
		response := httptest.NewRecorder()
		srv.Router().ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("POST %s status = %d, want %d; body=%s", path, response.Code, http.StatusForbidden, response.Body.String())
		}
	}
}

func TestClearOutputDirectoryReturnsEmptyPath(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/output-directory/clear", nil)
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("clear output directory status = %d, body=%s", response.Code, response.Body.String())
	}
	var result struct {
		OutputDirectory string `json:"output_directory"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode clear response: %v", err)
	}
	if result.OutputDirectory != "" {
		t.Fatalf("clear response output directory = %q, want empty", result.OutputDirectory)
	}
}

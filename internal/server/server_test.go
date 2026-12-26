package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestRouterReportsVersionAndDisablesStaticCaching(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "v0.12.12")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	handler := srv.Router()

	healthResponse := httptest.NewRecorder()
	handler.ServeHTTP(healthResponse, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if healthResponse.Code != http.StatusOK {
		t.Fatalf("health status = %d, want %d", healthResponse.Code, http.StatusOK)
	}
	var health map[string]any
	if err := json.Unmarshal(healthResponse.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if health["app"] != "sayt-vigruzka" || health["version"] != "v0.12.12" {
		t.Fatalf("unexpected health response: %v", health)
	}

	for _, path := range []string{"/", "/app.js", "/style.css"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want %d", path, response.Code, http.StatusOK)
		}
		if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
			t.Errorf("GET %s must disable browser caching; Cache-Control = %q", path, response.Header().Get("Cache-Control"))
		}
		if path == "/" {
			body := response.Body.String()
			if !strings.Contains(body, `<span class="release-number">0.12.12</span>`) {
				t.Errorf("index should display the running app version without the v prefix; body contains no current version")
			}
			if !strings.Contains(body, `/favicon.png?v=v0.12.12`) {
				t.Errorf("favicon URL should be versioned to avoid stale cached icons")
			}
			if strings.Contains(body, "__APP_VERSION") {
				t.Errorf("index contains unresolved app version placeholders")
			}
		}
	}
}

func TestConfigPostMigratesLegacyColumnSchema(t *testing.T) {
	legacy := config.DefaultConfig()
	legacy.Columns = make([]config.Column, 0, len(legacy.Columns)-1)
	for _, column := range config.DefaultConfig().Columns {
		if column.Key == "prop_new" || column.Key == "parentid_name2" {
			continue
		}
		if column.Order > 14 {
			column.Order--
		}
		legacy.Columns = append(legacy.Columns, column)
	}
	legacy.Normalize()
	payload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy config: %v", err)
	}

	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "v0.12.12")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", bytes.NewReader(payload))
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("config POST status = %d, body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Config config.Config `json:"config"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode migrated config response: %v", err)
	}
	columns := result.Config.AllColumnsSorted()
	if len(columns) != 26 {
		t.Fatalf("expected POSTed legacy config to gain 26 columns, got %d", len(columns))
	}
	if columns[1].Key != "parentid_name2" || columns[1].Order != 2 {
		t.Fatalf("expected parentid_name2 immediately after category, got %+v", columns[1])
	}
	if columns[13].Key != "prop_new" || columns[13].Order != 14 {
		t.Fatalf("expected prop_new at position 14, got %+v", columns[13])
	}
	if columns[14].Key != "delivery" || columns[14].Order != 15 {
		t.Fatalf("expected delivery to shift to position 15, got %+v", columns[14])
	}
}

func TestConfigPostPreservesSelectedOutputDirectory(t *testing.T) {
	outputDirectory := filepath.Join(t.TempDir(), "exports")
	cfg := config.DefaultConfig()
	cfg.Settings.OutputDirectory = outputDirectory
	configPath := filepath.Join(t.TempDir(), "config.json")
	srv, err := New(configPath, cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	// Simulate a stale UI that submits settings without the output-directory field.
	payload, err := json.Marshal(config.DefaultConfig())
	if err != nil {
		t.Fatalf("marshal stale config: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", bytes.NewReader(payload))
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("config POST status = %d, body=%s", response.Code, response.Body.String())
	}
	if srv.cfg.Settings.OutputDirectory != outputDirectory {
		t.Fatalf("in-memory output directory = %q, want %q", srv.cfg.Settings.OutputDirectory, outputDirectory)
	}
	saved, exists, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if !exists || saved.Settings.OutputDirectory != outputDirectory {
		t.Fatalf("persisted output directory = %q (exists=%t), want %q", saved.Settings.OutputDirectory, exists, outputDirectory)
	}
}

func TestConfigPostRejectsCrossOriginRequest(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", strings.NewReader(`{}`))
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin config POST status = %d, want %d; body=%s", response.Code, http.StatusForbidden, response.Body.String())
	}
}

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
	}
}

func TestConfigPostMigratesLegacyColumnSchema(t *testing.T) {
	legacy := config.DefaultConfig()
	legacy.Columns = make([]config.Column, 0, len(legacy.Columns)-1)
	for _, column := range config.DefaultConfig().Columns {
		if column.Key == "prop_new" {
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
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(payload)))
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
	if len(columns) != 27 {
		t.Fatalf("expected POSTed legacy config to gain 27 columns, got %d", len(columns))
	}
	if columns[13].Key != "prop_new" || columns[13].Order != 14 {
		t.Fatalf("expected prop_new at position 14, got %+v", columns[13])
	}
	if columns[14].Key != "delivery" || columns[14].Order != 15 {
		t.Fatalf("expected delivery to shift to position 15, got %+v", columns[14])
	}
}

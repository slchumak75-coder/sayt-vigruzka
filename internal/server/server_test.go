package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestRouterReportsVersionAndDisablesStaticCaching(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "v0.12.8")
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
	if health["app"] != "sayt-vigruzka" || health["version"] != "v0.12.8" {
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

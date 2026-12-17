package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestConvertRequiresAnOutputDirectory(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"Test Supplier"}
	cfg.SelectedSupplier = "Test Supplier"
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/convert", strings.NewReader(`{"source_token":"not-needed-for-this-check"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Путь сохранения") {
		t.Fatalf("convert without output directory status = %d, body=%s", response.Code, response.Body.String())
	}
}

func TestConvertRequiresSelectedSupplier(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/convert", strings.NewReader(`{"source_token":"not-needed-for-this-check"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "выберите поставщика") {
		t.Fatalf("convert without supplier status = %d, body=%s", response.Code, response.Body.String())
	}
}

func TestOutputDirectoryActionsRejectCrossOriginRequests(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	for _, path := range []string{"/api/output-directory/select"} {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, nil)
		request.Header.Set("Origin", "https://attacker.example")
		response := httptest.NewRecorder()
		srv.Router().ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("POST %s status = %d, want %d; body=%s", path, response.Code, http.StatusForbidden, response.Body.String())
		}
	}
}

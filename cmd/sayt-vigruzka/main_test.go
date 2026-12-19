package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIdentifyRunningApp(t *testing.T) {
	tests := []struct {
		name           string
		health         healthResponse
		legacyHealth   bool
		page           string
		wantIsApp      bool
		wantVersion    string
	}{
		{
			name:        "current versioned instance",
			health:      healthResponse{OK: true, App: "sayt-vigruzka", Version: "v0.12.12"},
			wantIsApp:   true,
			wantVersion: "v0.12.12",
		},
		{
			name:         "legacy embedded app",
			legacyHealth: true,
			page:         "<html><head><title>Конвертер выгрузки для сайта — ТД Комплект</title></head></html>",
			wantIsApp:    true,
		},
		{
			name:         "unrelated service with generic health response",
			legacyHealth: true,
			page:         "<html><head><title>Other service</title></head></html>",
		},
		{
			name:      "different named app",
			health:    healthResponse{OK: true, App: "other-app", Version: "v0.12.8"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/health":
					w.Header().Set("Content-Type", "application/json")
					if tt.legacyHealth {
						_, _ = fmt.Fprint(w, `{"ok":true}`)
						return
					}
					_ = json.NewEncoder(w).Encode(tt.health)
				default:
					_, _ = fmt.Fprint(w, tt.page)
				}
			})
			server := httptest.NewServer(handler)
			defer server.Close()

			addr := strings.TrimPrefix(server.URL, "http://")
			gotIsApp, gotVersion := identifyRunningApp(addr)
			if gotIsApp != tt.wantIsApp || gotVersion != tt.wantVersion {
				t.Fatalf("identifyRunningApp() = (%v, %q), want (%v, %q)", gotIsApp, gotVersion, tt.wantIsApp, tt.wantVersion)
			}
		})
	}
}

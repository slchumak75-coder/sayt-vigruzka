package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestUpdateEndpointRejectsCrossOriginRequests(t *testing.T) {
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/update", nil)
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin update status = %d, want %d; body=%s", response.Code, http.StatusForbidden, response.Body.String())
	}
}

func TestSameLocalOriginRequiresExactLoopbackHost(t *testing.T) {
	cases := []struct {
		name   string
		host   string
		origin string
		want   bool
	}{
		{name: "matching ipv4 loopback", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080", want: true},
		{name: "matching localhost", host: "localhost:8080", origin: "http://localhost:8080", want: true},
		{name: "scheme is case insensitive", host: "127.0.0.1:8080", origin: "HTTP://127.0.0.1:8080", want: true},
		{name: "mismatched port", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8081", want: false},
		{name: "remote host", host: "192.168.1.10:8080", origin: "http://192.168.1.10:8080", want: false},
		{name: "https origin", host: "127.0.0.1:8080", origin: "https://127.0.0.1:8080", want: false},
		{name: "userinfo rejected", host: "127.0.0.1:8080", origin: "http://user@127.0.0.1:8080", want: false},
		{name: "path rejected", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080/app", want: false},
		{name: "query rejected", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080?x=1", want: false},
		{name: "fragment rejected", host: "127.0.0.1:8080", origin: "http://127.0.0.1:8080#section", want: false},
		{name: "missing origin", host: "127.0.0.1:8080", origin: "", want: false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://"+test.host+"/api/update", nil)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			if got := isSameLocalOrigin(request); got != test.want {
				t.Fatalf("isSameLocalOrigin = %v, want %v", got, test.want)
			}
		})
	}
}

func TestUpdateInstallerNameValidation(t *testing.T) {
	valid := []string{"sayt-vigruzka-v0.13.0-setup.exe", "sayt-vigruzka-dev-setup.exe"}
	for _, name := range valid {
		if !updateInstallerName.MatchString(name) {
			t.Errorf("expected %q to match installer name pattern", name)
		}
	}
	invalid := []string{"sayt-vigruzka.exe", "other-app-setup.exe", "sayt-vigruzka-setup.exe", "sayt-vigruzka-v0.13.0-setup.zip"}
	for _, name := range invalid {
		if updateInstallerName.MatchString(name) {
			t.Errorf("expected %q not to match installer name pattern", name)
		}
	}
}

func TestNormalizeUpdateInstallerNameRemovesBrowserDuplicateSuffix(t *testing.T) {
	got := normalizeUpdateInstallerName(`sayt-vigruzka-v0.12.17-setup (1).exe`)
	want := `sayt-vigruzka-v0.12.17-setup.exe`
	if got != want {
		t.Fatalf("normalized installer name = %q, want %q", got, want)
	}
	if !updateInstallerName.MatchString(got) {
		t.Fatalf("normalized installer name %q should be accepted", got)
	}
}

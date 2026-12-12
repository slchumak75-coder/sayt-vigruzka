package server

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestWithConfigPathArgReplacesRelativeConfigArgument(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "program data", "config.json")
	absolutePath, err := filepath.Abs(configPath)
	if err != nil {
		t.Fatalf("resolve config path: %v", err)
	}
	got := withConfigPathArg([]string{"-addr", "127.0.0.1:8080", "-config=old-config.json", "-no-open"}, configPath)
	want := []string{"-addr", "127.0.0.1:8080", "-no-open", "-config", absolutePath}
	if len(got) != len(want) {
		t.Fatalf("restart args = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("restart args = %#v, want %#v", got, want)
		}
	}
}

func TestUpdateArchiveNameValidation(t *testing.T) {
	valid := []string{"sayt-vigruzka-v0.13.0-update.zip", "sayt-vigruzka-dev-update.zip"}
	for _, name := range valid {
		if !updateArchiveName.MatchString(name) {
			t.Errorf("expected %q to match update archive name pattern", name)
		}
	}
	invalid := []string{
		"sayt-vigruzka.exe",
		"other-app-update.zip",
		"sayt-vigruzka-update.zip",
		"sayt-vigruzka-v0.13.0-setup.exe",
		"sayt-vigruzka-v0.13.0-update.exe",
	}
	for _, name := range invalid {
		if updateArchiveName.MatchString(name) {
			t.Errorf("expected %q not to match update archive name pattern", name)
		}
	}
}

func TestNormalizeUpdateArchiveNameRemovesBrowserDuplicateSuffix(t *testing.T) {
	got := normalizeUpdateArchiveName(`C:\Users\Tester\Downloads\sayt-vigruzka-v0.12.18-update (1).zip`)
	want := `sayt-vigruzka-v0.12.18-update.zip`
	if got != want {
		t.Fatalf("normalized update archive name = %q, want %q", got, want)
	}
	if !updateArchiveName.MatchString(got) {
		t.Fatalf("normalized update archive name %q should be accepted", got)
	}
}

func TestExtractUpdateExecutable(t *testing.T) {
	directory := t.TempDir()
	archivePath := filepath.Join(directory, "update.zip")
	destination := filepath.Join(directory, "staged.exe")
	want := []byte{'M', 'Z', 't', 'e', 's', 't'}
	writeUpdateTestArchive(t, archivePath, map[string][]byte{updateArchiveContentName: want})

	if err := extractUpdateExecutable(archivePath, destination); err != nil {
		t.Fatalf("extract update executable: %v", err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read staged executable: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("staged executable = %q, want %q", got, want)
	}
}

func TestExtractUpdateExecutableRejectsUnexpectedArchiveContents(t *testing.T) {
	cases := []struct {
		name  string
		files map[string][]byte
	}{
		{
			name:  "wrong path",
			files: map[string][]byte{"nested/" + updateArchiveContentName: {'M', 'Z'}},
		},
		{
			name: "extra file",
			files: map[string][]byte{
				updateArchiveContentName: {'M', 'Z'},
				"readme.txt":            []byte("not part of the update"),
			},
		},
		{
			name:  "non executable payload",
			files: map[string][]byte{updateArchiveContentName: []byte("not a Windows executable")},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			archivePath := filepath.Join(directory, "update.zip")
			destination := filepath.Join(directory, "staged.exe")
			writeUpdateTestArchive(t, archivePath, test.files)
			if err := extractUpdateExecutable(archivePath, destination); err == nil {
				t.Fatal("expected the update archive to be rejected")
			}
			if _, err := os.Stat(destination); !os.IsNotExist(err) {
				t.Fatalf("rejected update left staged file behind: stat error = %v", err)
			}
		})
	}
}

func TestQuoteWindowsCommandLineArg(t *testing.T) {
	cases := []struct {
		name string
		arg  string
		want string
	}{
		{name: "plain", arg: "--no-open", want: "--no-open"},
		{name: "empty", arg: "", want: `""`},
		{name: "spaces", arg: `C:\Program Files\sayt-vigruzka`, want: `"C:\Program Files\sayt-vigruzka"`},
		{name: "trailing slash", arg: `C:\Program Files\`, want: `"C:\Program Files\\"`},
		{name: "embedded quote", arg: `say"t`, want: `"say\"t"`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := quoteWindowsCommandLineArg(test.arg); got != test.want {
				t.Fatalf("quoteWindowsCommandLineArg(%q) = %q, want %q", test.arg, got, test.want)
			}
		})
	}
}

func writeUpdateTestArchive(t *testing.T, archivePath string, files map[string][]byte) {
	t.Helper()
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatalf("create update archive: %v", err)
	}
	archive := zip.NewWriter(file)
	for name, contents := range files {
		entry, err := archive.Create(name)
		if err != nil {
			_ = archive.Close()
			_ = file.Close()
			t.Fatalf("create archive entry %q: %v", name, err)
		}
		if _, err := entry.Write(contents); err != nil {
			_ = archive.Close()
			_ = file.Close()
			t.Fatalf("write archive entry %q: %v", name, err)
		}
	}
	if err := archive.Close(); err != nil {
		_ = file.Close()
		t.Fatalf("close update archive: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close archive file: %v", err)
	}
}

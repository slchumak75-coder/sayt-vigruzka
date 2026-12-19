package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

func TestBuildMailMessageIncludesXLSXAttachment(t *testing.T) {
	const attachment = "sample xlsx bytes"
	messageData, err := buildMailMessage(
		"sender@example.com",
		"recipient@example.com",
		"выгрузка.xlsx",
		strings.NewReader(attachment),
	)
	if err != nil {
		t.Fatalf("build mail message: %v", err)
	}
	message, err := mail.ReadMessage(bytes.NewReader(messageData))
	if err != nil {
		t.Fatalf("parse mail message: %v", err)
	}
	toAddress, err := mail.ParseAddress(message.Header.Get("To"))
	if err != nil || toAddress.Address != "recipient@example.com" {
		t.Fatalf("To header = %q, parsed address = %+v, error = %v", message.Header.Get("To"), toAddress, err)
	}
	contentType, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil || contentType != "multipart/mixed" {
		t.Fatalf("Content-Type = %q, error = %v", contentType, err)
	}
	reader := multipart.NewReader(message.Body, params["boundary"])
	if _, err := reader.NextPart(); err != nil {
		t.Fatalf("read text part: %v", err)
	}
	part, err := reader.NextPart()
	if err != nil {
		t.Fatalf("read attachment part: %v", err)
	}
	encoded, err := io.ReadAll(part)
	if err != nil {
		t.Fatalf("read attachment body: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(encoded), "\r\n", ""))
	if err != nil {
		t.Fatalf("decode attachment: %v", err)
	}
	if string(decoded) != attachment {
		t.Fatalf("attachment = %q, want %q", decoded, attachment)
	}
	if !strings.Contains(part.Header.Get("Content-Disposition"), "filename*=UTF-8''") {
		t.Fatalf("missing UTF-8 filename parameter: %q", part.Header.Get("Content-Disposition"))
	}
}

func TestMailSettingsCompleteRequiresSMTPAndDestination(t *testing.T) {
	settings := config.MailSettings{
		Host:      "smtp.example.com",
		Port:      587,
		Security:  "starttls",
		Username:  "sender@example.com",
		From:      "sender@example.com",
		Recipient: "recipient@example.com",
	}
	if mailSettingsComplete(settings, false) {
		t.Fatal("mail settings should be incomplete without the saved password")
	}
	if !mailSettingsComplete(settings, true) {
		t.Fatal("mail settings should be complete with a saved password")
	}
	settings.Username = ""
	if mailSettingsComplete(settings, true) {
		t.Fatal("password without an SMTP username must not be considered complete")
	}
	if !mailSettingsComplete(settings, false) {
		t.Fatal("SMTP without authentication should be allowed when sender and recipient are set")
	}
}

func TestMailSettingsAPIHidesSavedPassword(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Settings.Mail = config.MailSettings{
		Host:      "smtp.example.com",
		Port:      587,
		Security:  "starttls",
		Username:  "sender@example.com",
		Password:  "dpapi:secret-ciphertext",
		From:      "sender@example.com",
		Recipient: "recipient@example.com",
	}
	srv, err := New(filepath.Join(t.TempDir(), "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/mail/settings", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("mail settings status = %d; body=%s", response.Code, response.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode mail settings: %v", err)
	}
	if result["password_configured"] != true {
		t.Fatalf("password_configured = %v", result["password_configured"])
	}
	settings, ok := result["settings"].(map[string]any)
	if !ok {
		t.Fatalf("settings response has unexpected type: %T", result["settings"])
	}
	if _, exists := settings["password"]; exists {
		t.Fatalf("saved password must not be returned to the browser: %v", settings)
	}

	response = httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("config status = %d", response.Code)
	}
	var publicCfg map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &publicCfg); err != nil {
		t.Fatalf("decode public config: %v", err)
	}
	publicSettings := publicCfg["settings"].(map[string]any)
	mailSettings := publicSettings["mail"].(map[string]any)
	if _, exists := mailSettings["password"]; exists {
		t.Fatalf("config endpoint must not return the saved password: %v", mailSettings)
	}
}

func TestConfigPostPreservesEncryptedMailPasswordWhenOmitted(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Settings.Mail = config.MailSettings{
		Host:      "smtp.example.com",
		Port:      587,
		Security:  "starttls",
		Username:  "sender@example.com",
		Password:  "dpapi:secret-ciphertext",
		From:      "sender@example.com",
		Recipient: "recipient@example.com",
	}
	requestConfig := cfg
	requestConfig.Settings.Mail.Password = ""
	payload, err := json.Marshal(requestConfig)
	if err != nil {
		t.Fatalf("marshal public config: %v", err)
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	srv, err := New(configPath, cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/config", bytes.NewReader(payload))
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("save config status = %d; body=%s", response.Code, response.Body.String())
	}
	if srv.cfg.Settings.Mail.Password != "dpapi:secret-ciphertext" {
		t.Fatalf("general config save replaced the protected SMTP password: %q", srv.cfg.Settings.Mail.Password)
	}
}

func TestMailSettingsPostPreservesPasswordWhenPasswordFieldIsBlank(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Settings.Mail = config.MailSettings{
		Host:      "old.example.com",
		Port:      587,
		Security:  "starttls",
		Username:  "sender@example.com",
		Password:  "dpapi:secret-ciphertext",
		From:      "sender@example.com",
		Recipient: "recipient@example.com",
	}
	configPath := filepath.Join(t.TempDir(), "config.json")
	srv, err := New(configPath, cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	requestBody := `{"host":"smtp.example.com","port":465,"security":"ssl","username":"sender@example.com","from":"sender@example.com","recipient":"recipient@example.com","password":""}`
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/mail/settings", strings.NewReader(requestBody))
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("save mail settings status = %d; body=%s", response.Code, response.Body.String())
	}
	if srv.cfg.Settings.Mail.Password != "dpapi:secret-ciphertext" {
		t.Fatalf("blank password unexpectedly replaced saved password: %q", srv.cfg.Settings.Mail.Password)
	}
	if srv.cfg.Settings.Mail.Host != "smtp.example.com" || srv.cfg.Settings.Mail.Port != 465 {
		t.Fatalf("mail settings were not updated: %+v", srv.cfg.Settings.Mail)
	}
}

func TestAttachmentBase64LinesStayWithinMIMEWidth(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 256)
	var encoded bytes.Buffer
	if err := writeBase64Lines(&encoded, bytes.NewReader(data)); err != nil {
		t.Fatalf("write base64: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSuffix(encoded.String(), "\r\n"), "\r\n") {
		if len(line) > 76 {
			t.Fatalf("base64 line has %d chars, want at most 76", len(line))
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(encoded.String(), "\r\n", ""))
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	if !bytes.Equal(decoded, data) {
		t.Fatal("base64 round-trip changed attachment bytes")
	}
}

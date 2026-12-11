package server

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
)

const maxMailAttachmentSize = 100 << 20

type mailSettingsRequest struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Security      string `json:"security"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	From          string `json:"from"`
	Recipient     string `json:"recipient"`
	ClearPassword bool   `json:"clear_password"`
}

func mailSettingsComplete(settings config.MailSettings, passwordConfigured bool) bool {
	if strings.TrimSpace(settings.Host) == "" || strings.TrimSpace(settings.Recipient) == "" {
		return false
	}
	from := strings.TrimSpace(settings.From)
	if from == "" {
		from = strings.TrimSpace(settings.Username)
	}
	if from == "" {
		return false
	}
	if settings.Username == "" && passwordConfigured {
		return false
	}
	if settings.Username != "" && !passwordConfigured {
		return false
	}
	return settings.Port > 0 && (settings.Security == "starttls" || settings.Security == "ssl")
}

func (s *Server) handleMailSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		settings := s.cfg.Settings.Mail
		s.mu.Unlock()
		passwordConfigured := settings.Password != ""
		settings.Password = ""
		writeJSON(w, http.StatusOK, map[string]any{
			"settings":           settings,
			"password_configured": passwordConfigured,
			"configured":          mailSettingsComplete(settings, passwordConfigured),
		})
	case http.MethodPost:
		if !isSameLocalOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Изменять настройки почты можно только из окна приложения"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		var request mailSettingsRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректные настройки почты: " + err.Error()})
			return
		}

		settings := config.MailSettings{
			Host:      strings.TrimSpace(request.Host),
			Port:      request.Port,
			Security:  strings.ToLower(strings.TrimSpace(request.Security)),
			Username:  strings.TrimSpace(request.Username),
			From:      strings.TrimSpace(request.From),
			Recipient: strings.TrimSpace(request.Recipient),
		}
		if settings.Port < 1 || settings.Port > 65535 {
			settings.Port = 587
		}
		if settings.Security != "ssl" && settings.Security != "starttls" {
			settings.Security = "starttls"
		}

		s.mu.Lock()
		if request.ClearPassword {
			settings.Password = ""
		} else if request.Password != "" {
			protectedPassword, err := protectSecret(request.Password)
			if err != nil {
				s.mu.Unlock()
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось безопасно сохранить пароль почты: " + err.Error()})
				return
			}
			settings.Password = protectedPassword
		} else {
			settings.Password = s.cfg.Settings.Mail.Password
		}
		cfg := s.cfg
		cfg.Settings.Mail = settings
		cfg.Normalize()
		saveErr := config.Save(s.cfgPath, cfg)
		s.cfg = cfg
		passwordConfigured := cfg.Settings.Mail.Password != ""
		publicSettings := cfg.Settings.Mail
		publicSettings.Password = ""
		configured := mailSettingsComplete(publicSettings, passwordConfigured)
		s.mu.Unlock()

		response := map[string]any{
			"ok":                  true,
			"settings":            publicSettings,
			"password_configured": passwordConfigured,
			"configured":          configured,
		}
		if saveErr != nil {
			response["warning"] = "Настройки применены, но не сохранены на диск: " + saveErr.Error()
		}
		writeJSON(w, http.StatusOK, response)
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleMailSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Отправлять почту можно только из окна приложения"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var request struct {
		DownloadID string `json:"download_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный запрос отправки"})
		return
	}
	if strings.TrimSpace(request.DownloadID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не указан файл для отправки"})
		return
	}

	s.mu.Lock()
	settings := s.cfg.Settings.Mail
	output, outputExists := s.outputs[request.DownloadID]
	s.mu.Unlock()
	passwordConfigured := settings.Password != ""
	publicSettings := settings
	publicSettings.Password = ""
	if !mailSettingsComplete(publicSettings, passwordConfigured) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Откройте меню «Настройка» → «Настройка почты» и заполните SMTP-параметры"})
		return
	}
	if !outputExists {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Файл выгрузки не найден. Создайте его кнопкой «Выгрузить» заново."})
		return
	}
	file, err := os.Open(output.Path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Файл выгрузки недоступен: " + err.Error()})
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось проверить файл выгрузки: " + err.Error()})
		return
	}
	if stat.Size() > maxMailAttachmentSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "Файл больше 100 МБ и не может быть отправлен как вложение"})
		return
	}
	password, err := unprotectSecret(settings.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось прочитать сохранённый пароль почты: " + err.Error()})
		return
	}
	from := strings.TrimSpace(settings.From)
	if from == "" {
		from = strings.TrimSpace(settings.Username)
	}
	message, err := buildMailMessage(from, settings.Recipient, output.Name, file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось подготовить письмо: " + err.Error()})
		return
	}
	if err := sendSMTP(settings, password, message); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "Не удалось отправить письмо: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Файл отправлен на почту"})
}

func buildMailMessage(from, recipient, filename string, attachment io.Reader) ([]byte, error) {
	fromAddress, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("некорректный адрес отправителя: %w", err)
	}
	toAddress, err := mail.ParseAddress(recipient)
	if err != nil {
		return nil, fmt.Errorf("некорректный адрес получателя: %w", err)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	boundary := writer.Boundary()
	encodedSubject := mime.BEncoding.Encode("UTF-8", "Выгрузка сайта: "+filepath.Base(filename))
	messageHeaders := "From: " + fromAddress.String() + "\r\n" +
		"To: " + toAddress.String() + "\r\n" +
		"Subject: " + encodedSubject + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"" + boundary + "\"\r\n\r\n"

	textHeader := make(textproto.MIMEHeader)
	textHeader.Set("Content-Type", "text/plain; charset=UTF-8")
	textHeader.Set("Content-Transfer-Encoding", "quoted-printable")
	textPart, err := writer.CreatePart(textHeader)
	if err != nil {
		return nil, err
	}
	textWriter := quotedprintable.NewWriter(textPart)
	if _, err := io.WriteString(textWriter, "Файл выгрузки приложен к письму.\r\n"); err != nil {
		return nil, err
	}
	if err := textWriter.Close(); err != nil {
		return nil, err
	}

	attachmentHeader := make(textproto.MIMEHeader)
	attachmentHeader.Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	attachmentHeader.Set("Content-Transfer-Encoding", "base64")
	attachmentHeader.Set("Content-Disposition", attachmentDisposition(filepath.Base(filename)))
	attachmentPart, err := writer.CreatePart(attachmentHeader)
	if err != nil {
		return nil, err
	}
	if err := writeBase64Lines(attachmentPart, attachment); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	return append([]byte(messageHeaders), body.Bytes()...), nil
}

func attachmentDisposition(filename string) string {
	fallback := make([]rune, 0, len(filename))
	for _, r := range filename {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' {
			fallback = append(fallback, r)
		} else {
			fallback = append(fallback, '_')
		}
	}
	return fmt.Sprintf("attachment; filename=\"%s\"; filename*=UTF-8''%s", string(fallback), url.PathEscape(filename))
}

func writeBase64Lines(dst io.Writer, src io.Reader) error {
	encoded := base64.NewEncoder(base64.StdEncoding, &base64LineWriter{writer: dst, lineLength: 76})
	if _, err := io.Copy(encoded, src); err != nil {
		_ = encoded.Close()
		return err
	}
	return encoded.Close()
}

type base64LineWriter struct {
	writer     io.Writer
	lineLength int
	column     int
}

func (w *base64LineWriter) Write(data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		remaining := w.lineLength - w.column
		if remaining == 0 {
			if _, err := io.WriteString(w.writer, "\r\n"); err != nil {
				return written, err
			}
			w.column = 0
			remaining = w.lineLength
		}
		chunkLength := len(data)
		if chunkLength > remaining {
			chunkLength = remaining
		}
		n, err := w.writer.Write(data[:chunkLength])
		written += n
		w.column += n
		data = data[n:]
		if err != nil {
			return written, err
		}
		if n != chunkLength {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

type smtpPlainAuth struct {
	username string
	password string
	host     string
	secure   bool
}

func (a smtpPlainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !strings.EqualFold(server.Name, a.host) {
		return "", nil, errors.New("SMTP server name does not match configured host")
	}
	if !server.TLS && !a.secure && !strings.EqualFold(server.Name, "localhost") {
		return "", nil, errors.New("refusing SMTP password over an unencrypted connection")
	}
	return "PLAIN", []byte("\x00" + a.username + "\x00" + a.password), nil
}

func (a smtpPlainAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected SMTP PLAIN authentication challenge")
	}
	return nil, nil
}

func sendSMTP(settings config.MailSettings, password string, message []byte) error {
	host := strings.TrimSpace(settings.Host)
	if host == "" {
		return fmt.Errorf("укажите SMTP-сервер в меню «Настройка» → «Настройка почты»")
	}
	port := settings.Port
	if port < 1 || port > 65535 {
		return fmt.Errorf("укажите корректный порт SMTP-сервера")
	}
	security := strings.ToLower(strings.TrimSpace(settings.Security))
	if security != "ssl" && security != "starttls" {
		return fmt.Errorf("выберите защиту SMTP-соединения: STARTTLS или TLS/SSL")
	}

	from := strings.TrimSpace(settings.From)
	if from == "" {
		from = strings.TrimSpace(settings.Username)
	}
	fromAddress, err := mail.ParseAddress(from)
	if err != nil {
		return fmt.Errorf("некорректный адрес отправителя: %w", err)
	}
	toAddress, err := mail.ParseAddress(strings.TrimSpace(settings.Recipient))
	if err != nil {
		return fmt.Errorf("некорректный адрес получателя: %w", err)
	}
	if (settings.Username == "") != (password == "") {
		return fmt.Errorf("для SMTP-аутентификации укажите и логин, и пароль; либо оставьте оба поля пустыми")
	}

	address := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}
	var connection net.Conn
	if security == "ssl" {
		connection, err = tls.DialWithDialer(dialer, "tcp", address, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
	} else {
		connection, err = dialer.Dial("tcp", address)
	}
	if err != nil {
		return fmt.Errorf("не удалось подключиться к SMTP-серверу: %w", err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(90 * time.Second))

	client, err := smtp.NewClient(connection, host)
	if err != nil {
		return fmt.Errorf("ошибка SMTP: %w", err)
	}
	defer client.Close()
	if security == "starttls" {
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("SMTP-сервер не поддержал STARTTLS: %w", err)
		}
	}
	if settings.Username != "" {
		auth := smtpPlainAuth{username: settings.Username, password: password, host: host, secure: true}
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("ошибка SMTP-аутентификации: %w", err)
		}
	}
	if err := client.Mail(fromAddress.Address); err != nil {
		return fmt.Errorf("SMTP не принял адрес отправителя: %w", err)
	}
	if err := client.Rcpt(toAddress.Address); err != nil {
		return fmt.Errorf("SMTP не принял адрес получателя: %w", err)
	}
	data, err := client.Data()
	if err != nil {
		return fmt.Errorf("не удалось начать отправку письма: %w", err)
	}
	if _, err := data.Write(message); err != nil {
		_ = data.Close()
		return fmt.Errorf("не удалось передать письмо SMTP-серверу: %w", err)
	}
	if err := data.Close(); err != nil {
		return fmt.Errorf("SMTP-сервер не подтвердил письмо: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("ошибка завершения SMTP-сессии: %w", err)
	}
	return nil
}

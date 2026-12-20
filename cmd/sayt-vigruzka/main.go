package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/server"
)

// Set to the release tag by the build workflow. The health endpoint uses this
// to distinguish an already-running older executable from the current one.
var buildVersion = "dev"

func main() {
	defaultConfigPath, err := config.Path()
	if err != nil {
		// fallback to current directory
		defaultConfigPath = "config.json"
	}

	addr := flag.String("addr", "127.0.0.1:8080", "Адрес HTTP-сервера (host:port)")
	configPath := flag.String("config", defaultConfigPath, "Путь к config.json")
	noOpen := flag.Bool("no-open", false, "Не открывать браузер автоматически")
	flag.Parse()

	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[sayt-vigruzka] ")

	absConfig, err := filepath.Abs(*configPath)
	if err == nil {
		*configPath = absConfig
	}

	// Best-effort log file next to config (useful when console is hidden on Windows).
	logFilePath := filepath.Join(filepath.Dir(*configPath), "sayt-vigruzka.log")
	if lf, err := os.OpenFile(logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(safeWriter{os.Stderr}, lf))
		defer lf.Close()
	}

	cfg, err := config.EnsureExists(*configPath)
	if err != nil {
		log.Printf("Внимание: не удалось загрузить/создать конфиг (%s): %v", *configPath, err)
		log.Printf("Используются настройки по умолчанию (без сохранения на диск).")
		cfg = config.DefaultConfig()
	}

	listenAddr := *addr
	if !isAddrAvailable(listenAddr) {
		isApp, runningVersion := identifyRunningApp(listenAddr)
		if isApp && runningVersion == buildVersion {
			log.Printf("Уже запущена текущая версия %s: http://%s", buildVersion, listenAddr)
			if !*noOpen {
				server.OpenBrowser(versionedAppURL(listenAddr))
			}
			return
		}

		if isApp {
			if runningVersion == "" {
				log.Printf("Обнаружен старый экземпляр приложения без версии; перезапускаем его.")
			} else {
				log.Printf("Обнаружен старый экземпляр %s (нужна версия %s); перезапускаем его.", runningVersion, buildVersion)
			}
			requestInstanceShutdown(listenAddr)
			if waitForAddrAvailable(listenAddr, 4*time.Second) {
				log.Printf("Старый экземпляр остановлен; запускаем текущую версию на %s.", listenAddr)
			} else {
				log.Printf("Старый экземпляр не освободил порт; запускаем текущую версию отдельно.")
			}
		}

		if !isAddrAvailable(listenAddr) {
			host := hostFromAddr(listenAddr)
			freePort, err := findFreePort(host)
			if err != nil {
				log.Fatalf("Не удалось найти свободный порт: %v", err)
			}
			listenAddr = net.JoinHostPort(host, fmt.Sprintf("%d", freePort))
			log.Printf("Порт %s занят, используем %s", *addr, listenAddr)
		}
	}

	srv, err := server.New(*configPath, cfg, buildVersion)
	if err != nil {
		log.Fatalf("Ошибка инициализации сервера: %v", err)
	}

	if *noOpen {
		os.Setenv("SAYT_VIGRUZKA_NO_OPEN", "1")
	}

	fmt.Println("==============================================")
	fmt.Println("  Конвертер выгрузки для сайта — ТД Комплект")
	fmt.Println("==============================================")
	if strings.HasSuffix(listenAddr, ":0") {
		fmt.Println("Адрес:  http://127.0.0.1:<auto>")
	} else {
		fmt.Println("Адрес:  http://" + listenAddr)
	}
	fmt.Println("Конфиг:", *configPath)
	fmt.Println("Для остановки: закройте это окно или нажмите «Выход» в интерфейсе.")
	fmt.Println()

	if err := srv.Run(listenAddr); err != nil {
		log.Fatalf("Сервер остановлен с ошибкой: %v", err)
	}
}

type healthResponse struct {
	OK      bool   `json:"ok"`
	App     string `json:"app"`
	Version string `json:"version"`
}

// identifyRunningApp recognizes both current builds and older builds whose
// health endpoint only returned {"ok":true}. Unknown programs on the port are
// never shut down; the launcher chooses another port instead.
func identifyRunningApp(addr string) (bool, string) {
	client := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/api/health")
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, ""
	}

	var health healthResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&health); err != nil || !health.OK {
		return false, ""
	}
	if health.App != "" {
		if health.App != "sayt-vigruzka" {
			return false, ""
		}
		return true, health.Version
	}

	// Pre-versioned releases did not identify themselves in /api/health.
	// Confirm the embedded page title before attempting their shutdown route.
	pageResp, err := client.Get("http://" + addr + "/")
	if err != nil {
		return false, ""
	}
	defer pageResp.Body.Close()
	if pageResp.StatusCode != http.StatusOK {
		return false, ""
	}
	page, err := io.ReadAll(io.LimitReader(pageResp.Body, 1<<20))
	if err != nil {
		return false, ""
	}
	const legacyTitle = "<title>Конвертер выгрузки для сайта — ТД Комплект</title>"
	if strings.Contains(string(page), legacyTitle) {
		return true, ""
	}
	return false, ""
}

func requestInstanceShutdown(addr string) bool {
	client := &http.Client{Timeout: 700 * time.Millisecond}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/shutdown", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func waitForAddrAvailable(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if isAddrAvailable(addr) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return isAddrAvailable(addr)
}

func versionedAppURL(addr string) string {
	return "http://" + addr + "/?app_version=" + url.QueryEscape(buildVersion)
}

func isAddrAvailable(addr string) bool {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func findFreePort(host string) (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.Port, nil
}

func hostFromAddr(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "127.0.0.1"
	}
	if host == "" {
		return "127.0.0.1"
	}
	return host
}

type safeWriter struct{ w io.Writer }

func (s safeWriter) Write(p []byte) (int, error) {
	_, _ = s.w.Write(p)
	return len(p), nil
}

package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/server"
)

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
		// If our app is already running on this address, just open it and exit.
		if isOurInstance(listenAddr) {
			log.Printf("Уже запущено: http://%s", listenAddr)
			if !*noOpen {
				server.OpenBrowser("http://" + listenAddr)
			}
			return
		}
		host := hostFromAddr(listenAddr)
		freePort, err := findFreePort(host)
		if err != nil {
			log.Fatalf("Не удалось найти свободный порт: %v", err)
		}
		listenAddr = net.JoinHostPort(host, fmt.Sprintf("%d", freePort))
		log.Printf("Порт %s занят, используем %s", *addr, listenAddr)
	}

	srv, err := server.New(*configPath, cfg)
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

func isOurInstance(addr string) bool {
	client := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := client.Get("http://" + addr + "/api/health")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return resp.StatusCode == 200 && strings.Contains(string(b), `"ok"`)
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

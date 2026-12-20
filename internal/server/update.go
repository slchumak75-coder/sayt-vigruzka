package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	maxUpdateArchiveSize     = 250 << 20
	maxUpdateExecutableSize  = 250 << 20
	updateArchiveContentName = "sayt-vigruzka.exe"
)

var updateArchiveName = regexp.MustCompile(`(?i)^sayt-vigruzka-[a-z0-9._-]+-update\.zip$`)
var updateArchiveDuplicateSuffix = regexp.MustCompile(`(?i)\s+\(\d+\)\.zip$`)

func normalizeUpdateArchiveName(name string) string {
	name = strings.ReplaceAll(strings.TrimSpace(name), `\`, "/")
	name = path.Base(name)
	return updateArchiveDuplicateSuffix.ReplaceAllString(name, ".zip")
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !isSameLocalOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "Применять обновление можно только из окна приложения"})
		return
	}
	if runtime.GOOS != "windows" {
		writeJSON(w, http.StatusNotImplemented, map[string]any{"error": "Применение обновления доступно только в Windows"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUpdateArchiveSize)
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать архив обновления: " + err.Error()})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выберите архив обновления .zip"})
		return
	}
	defer file.Close()
	if header.Size <= 0 || header.Size > maxUpdateArchiveSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "Размер архива обновления должен быть не более 250 МБ"})
		return
	}
	filename := normalizeUpdateArchiveName(header.Filename)
	if !updateArchiveName.MatchString(filename) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выберите архив sayt-vigruzka-*-update.zip"})
		return
	}

	archivePath := filepath.Join(s.workDir, "update_"+randomID()+"_"+sanitizeName(filename))
	if err := saveUploadedFile(file, archivePath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить архив обновления: " + err.Error()})
		return
	}
	defer os.Remove(archivePath)

	executablePath, err := currentExecutablePath()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось определить файл запущенной программы: " + err.Error()})
		return
	}
	stagedPath := filepath.Join(filepath.Dir(executablePath), ".sayt-vigruzka-update-"+randomID()+".exe")
	if err := extractUpdateExecutable(archivePath, stagedPath); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Архив обновления повреждён или не подходит: " + err.Error()})
		return
	}

	// The archive is no longer needed: the validated executable has been
	// staged beside the running executable, on the same volume for replacement.
	_ = os.Remove(archivePath)

	workingDirectory, err := os.Getwd()
	if err != nil {
		_ = os.Remove(stagedPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось определить рабочую папку: " + err.Error()})
		return
	}
	restartArgs := withConfigPathArg(os.Args[1:], s.cfgPath)
	argumentJSON, err := json.Marshal(quoteWindowsCommandLineArgs(restartArgs))
	if err != nil {
		_ = os.Remove(stagedPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось подготовить параметры перезапуска: " + err.Error()})
		return
	}
	argumentsPath := filepath.Join(s.workDir, "update_args_"+randomID()+".json")
	if err := os.WriteFile(argumentsPath, argumentJSON, 0o600); err != nil {
		_ = os.Remove(stagedPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить параметры перезапуска: " + err.Error()})
		return
	}
	scriptPath := filepath.Join(s.workDir, "apply_update_"+randomID()+".ps1")
	if err := os.WriteFile(scriptPath, []byte("\uFEFF"+applyUpdatePowerShellScript), 0o600); err != nil {
		_ = os.Remove(stagedPath)
		_ = os.Remove(argumentsPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось подготовить применение обновления: " + err.Error()})
		return
	}

	backupPath := filepath.Join(filepath.Dir(executablePath), ".sayt-vigruzka-backup-"+randomID()+".exe")
	command := exec.Command(
		"powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", scriptPath,
		"-ProcessId", strconv.Itoa(os.Getpid()),
		"-TargetPath", executablePath,
		"-StagedPath", stagedPath,
		"-BackupPath", backupPath,
		"-ArgumentsPath", argumentsPath,
		"-WorkingDirectory", workingDirectory,
	)
	command.Dir = filepath.Dir(executablePath)
	if err := command.Start(); err != nil {
		_ = os.Remove(stagedPath)
		_ = os.Remove(argumentsPath)
		_ = os.Remove(scriptPath)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось запустить помощник обновления Windows: " + err.Error()})
		return
	}
	go func() {
		_ = command.Wait()
	}()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "Обновление подготовлено. Программа закроется, заменит текущий файл и запустится снова.",
	})
	go func() {
		time.Sleep(500 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if s.httpServer != nil {
			_ = s.httpServer.Shutdown(ctx)
		}
	}()
}

func currentExecutablePath() (string, error) {
	executablePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolvedPath, err := filepath.EvalSymlinks(executablePath); err == nil {
		executablePath = resolvedPath
	}
	executablePath, err = filepath.Abs(executablePath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(executablePath)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("путь приложения не указывает на обычный файл")
	}
	return executablePath, nil
}

func extractUpdateExecutable(archivePath, destination string) error {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("не удалось открыть ZIP: %w", err)
	}
	defer archive.Close()
	if len(archive.File) != 1 {
		return fmt.Errorf("в архиве должен находиться только файл %s", updateArchiveContentName)
	}
	entry := archive.File[0]
	if entry.Name != updateArchiveContentName || entry.FileInfo().IsDir() || entry.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("в архиве должен находиться только файл %s", updateArchiveContentName)
	}
	if entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > maxUpdateExecutableSize {
		return errors.New("недопустимый размер файла программы внутри архива")
	}

	source, err := entry.Open()
	if err != nil {
		return fmt.Errorf("не удалось прочитать файл программы: %w", err)
	}
	defer source.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return fmt.Errorf("не удалось подготовить файл обновления рядом с программой: %w", err)
	}
	keepOutput := false
	defer func() {
		_ = output.Close()
		if !keepOutput {
			_ = os.Remove(destination)
		}
	}()

	written, err := io.Copy(output, io.LimitReader(source, maxUpdateExecutableSize+1))
	if err != nil {
		return fmt.Errorf("не удалось извлечь файл программы: %w", err)
	}
	if written == 0 || written > maxUpdateExecutableSize || uint64(written) != entry.UncompressedSize64 {
		return errors.New("размер файла программы в архиве не совпадает")
	}
	if err := output.Close(); err != nil {
		return fmt.Errorf("не удалось записать файл программы: %w", err)
	}
	if err := validateWindowsExecutable(destination); err != nil {
		return fmt.Errorf("в архиве нет корректного Windows-файла: %w", err)
	}
	keepOutput = true
	return nil
}

func withConfigPathArg(args []string, configPath string) []string {
	filtered := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-config" || arg == "--config" {
			if i+1 < len(args) {
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "-config=") || strings.HasPrefix(arg, "--config=") {
			continue
		}
		filtered = append(filtered, arg)
	}
	if absolutePath, err := filepath.Abs(configPath); err == nil {
		configPath = absolutePath
	}
	return append(filtered, "-config", configPath)
}

func quoteWindowsCommandLineArgs(args []string) []string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quoteWindowsCommandLineArg(arg)
	}
	return quoted
}

// quoteWindowsCommandLineArg follows the Windows C runtime quoting rules so
// PowerShell can relaunch the executable with the same arguments and paths.
func quoteWindowsCommandLineArg(arg string) string {
	if arg != "" && !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	var result strings.Builder
	result.WriteByte('"')
	backslashes := 0
	for i := 0; i < len(arg); i++ {
		character := arg[i]
		switch character {
		case '\\':
			backslashes++
		case '"':
			result.WriteString(strings.Repeat(`\`, backslashes*2+1))
			result.WriteByte('"')
			backslashes = 0
		default:
			result.WriteString(strings.Repeat(`\`, backslashes))
			result.WriteByte(character)
			backslashes = 0
		}
	}
	result.WriteString(strings.Repeat(`\`, backslashes*2))
	result.WriteByte('"')
	return result.String()
}

func isSameLocalOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if !strings.EqualFold(parsed.Host, r.Host) {
		return false
	}
	host := strings.Trim(parsed.Hostname(), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateWindowsExecutable(filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer file.Close()
	var signature [2]byte
	if _, err := io.ReadFull(file, signature[:]); err != nil {
		return err
	}
	if signature[0] != 'M' || signature[1] != 'Z' {
		return errors.New("отсутствует заголовок MZ")
	}
	return nil
}

func cleanupStaleUpdateFiles(directory string) {
	patterns := []string{
		"update_*_sayt-vigruzka-*-update.zip",
		"update_args_*.json",
		"apply_update_*.ps1",
	}
	cutoff := time.Now().Add(-48 * time.Hour)
	for _, pattern := range patterns {
		paths, err := filepath.Glob(filepath.Join(directory, pattern))
		if err != nil {
			continue
		}
		for _, filePath := range paths {
			info, err := os.Stat(filePath)
			if err == nil && info.ModTime().Before(cutoff) {
				_ = os.Remove(filePath)
			}
		}
	}
}

const applyUpdatePowerShellScript = `param(
    [Parameter(Mandatory=$true)][int]$ProcessId,
    [Parameter(Mandatory=$true)][string]$TargetPath,
    [Parameter(Mandatory=$true)][string]$StagedPath,
    [Parameter(Mandatory=$true)][string]$BackupPath,
    [Parameter(Mandatory=$true)][string]$ArgumentsPath,
    [Parameter(Mandatory=$true)][string]$WorkingDirectory
)

$ErrorActionPreference = 'Stop'
$processStopped = $false
$targetPath = [System.IO.Path]::GetFullPath($TargetPath)
$stagedPath = [System.IO.Path]::GetFullPath($StagedPath)
$backupPath = [System.IO.Path]::GetFullPath($BackupPath)
$argumentsPath = [System.IO.Path]::GetFullPath($ArgumentsPath)
$workingDirectory = [System.IO.Path]::GetFullPath($WorkingDirectory)

function Get-UpdateArgumentLine {
    if (!(Test-Path -LiteralPath $argumentsPath)) { return '' }
    $argumentParts = @(ConvertFrom-Json -InputObject ([System.IO.File]::ReadAllText($argumentsPath)))
    return [System.String]::Join(' ', [string[]]$argumentParts)
}

function Start-UpdatedApplication([string]$filePath) {
    $argumentLine = Get-UpdateArgumentLine
    if ($argumentLine.Length -gt 0) {
        Start-Process -FilePath $filePath -WorkingDirectory $workingDirectory -ArgumentList $argumentLine | Out-Null
    } else {
        Start-Process -FilePath $filePath -WorkingDirectory $workingDirectory | Out-Null
    }
}

try {
    $deadline = (Get-Date).AddSeconds(60)
    while (Get-Process -Id $ProcessId -ErrorAction SilentlyContinue) {
        if ((Get-Date) -ge $deadline) { throw 'Приложение не завершилось за отведённое время.' }
        Start-Sleep -Milliseconds 250
    }
    $processStopped = $true

    # The staged executable is beside the installed file, so Replace is an
    # atomic same-volume operation and keeps a rollback copy until relaunch.
    $replaceDeadline = (Get-Date).AddSeconds(15)
    while ($true) {
        try {
            [System.IO.File]::Replace($stagedPath, $targetPath, $backupPath)
            break
        } catch {
            if ((Get-Date) -ge $replaceDeadline) { throw }
            Start-Sleep -Milliseconds 250
        }
    }
    Start-UpdatedApplication $targetPath
    Remove-Item -LiteralPath $backupPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $argumentsPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
    exit 0
} catch {
    $failure = $_.Exception.Message
    if (Test-Path -LiteralPath $backupPath) {
        try {
            if (Test-Path -LiteralPath $targetPath) {
                Remove-Item -LiteralPath $targetPath -Force
            }
            Move-Item -LiteralPath $backupPath -Destination $targetPath -Force
        } catch {
            $failure += [System.Environment]::NewLine + "Не удалось восстановить прежний файл: $($_.Exception.Message)"
        }
    }
    if ($processStopped -and (Test-Path -LiteralPath $targetPath)) {
        try { Start-UpdatedApplication $targetPath } catch { $failure += [System.Environment]::NewLine + "Не удалось перезапустить программу: $($_.Exception.Message)" }
    }
    Remove-Item -LiteralPath $stagedPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $argumentsPath -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $PSCommandPath -Force -ErrorAction SilentlyContinue
    try {
        Add-Type -AssemblyName System.Windows.Forms
        [System.Windows.Forms.MessageBox]::Show(
            ("Не удалось применить обновление." + [System.Environment]::NewLine + [System.Environment]::NewLine + $failure),
            'Обновление sayt-vigruzka',
            [System.Windows.Forms.MessageBoxButtons]::OK,
            [System.Windows.Forms.MessageBoxIcon]::Error
        ) | Out-Null
    } catch { }
    exit 1
}
`

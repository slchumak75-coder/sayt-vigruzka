//go:build windows

package server

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const outputDirectoryPickerScript = `$ErrorActionPreference = 'Stop'
$utf8 = New-Object -TypeName System.Text.UTF8Encoding -ArgumentList $false
[Console]::OutputEncoding = $utf8
Add-Type -AssemblyName System.Windows.Forms
$dialog = New-Object System.Windows.Forms.FolderBrowserDialog
$dialog.Description = 'Выберите папку для готовых файлов'
$dialog.ShowNewFolderButton = $true
$initial = [Environment]::GetEnvironmentVariable('SAYT_VIGRUZKA_INITIAL_DIRECTORY')
if ($initial -and (Test-Path -LiteralPath $initial -PathType Container)) {
  $dialog.SelectedPath = $initial
}
try {
  if ($dialog.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) {
    [Console]::Out.WriteLine('SELECTED:' + $dialog.SelectedPath)
  } else {
    [Console]::Out.WriteLine('CANCELED')
  }
} finally {
  $dialog.Dispose()
}`

func pickOutputDirectory(ctx context.Context, currentDirectory string) (string, bool, error) {
	command := exec.CommandContext(
		ctx,
		"powershell.exe",
		"-NoLogo",
		"-NoProfile",
		"-NonInteractive",
		"-STA",
		"-WindowStyle",
		"Hidden",
		"-ExecutionPolicy",
		"Bypass",
		"-Command",
		outputDirectoryPickerScript,
	)
	command.Env = append(os.Environ(), "SAYT_VIGRUZKA_INITIAL_DIRECTORY="+currentDirectory)
	output, err := command.CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			return "", false, fmt.Errorf("PowerShell exited with an error: %w", err)
		}
		return "", false, fmt.Errorf("PowerShell: %s", detail)
	}

	result := strings.TrimRight(string(output), "\r\n")
	if result == "CANCELED" {
		return "", true, nil
	}
	const prefix = "SELECTED:"
	if !strings.HasPrefix(result, prefix) {
		return "", false, fmt.Errorf("unexpected folder picker response")
	}
	return strings.TrimPrefix(result, prefix), false, nil
}

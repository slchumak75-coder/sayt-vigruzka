//go:build windows

package server

import (
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

type dataBlob struct {
	Size uint32
	Data *byte
}

var (
	crypt32DLL               = syscall.NewLazyDLL("crypt32.dll")
	cryptProtectDataProc     = crypt32DLL.NewProc("CryptProtectData")
	cryptUnprotectDataProc   = crypt32DLL.NewProc("CryptUnprotectData")
	kernel32DLL              = syscall.NewLazyDLL("kernel32.dll")
	localFreeProc            = kernel32DLL.NewProc("LocalFree")
)

const cryptProtectUIForbidden = 0x1

func protectSecret(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	inputBytes := []byte(secret)
	input := dataBlob{Size: uint32(len(inputBytes)), Data: &inputBytes[0]}
	var output dataBlob
	ok, _, callErr := cryptProtectDataProc.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(inputBytes)
	if ok == 0 {
		return "", fmt.Errorf("Windows DPAPI encryption failed: %w", callErr)
	}
	if output.Data == nil || output.Size == 0 {
		return "", fmt.Errorf("Windows DPAPI returned an empty encrypted value")
	}
	defer localFreeProc.Call(uintptr(unsafe.Pointer(output.Data)))
	ciphertext := unsafe.Slice(output.Data, int(output.Size))
	return "dpapi:" + base64.StdEncoding.EncodeToString(ciphertext), nil
}

func unprotectSecret(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if !strings.HasPrefix(stored, "dpapi:") {
		return "", fmt.Errorf("stored SMTP password is not protected with Windows DPAPI")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, "dpapi:"))
	if err != nil {
		return "", fmt.Errorf("decode protected SMTP password: %w", err)
	}
	if len(ciphertext) == 0 {
		return "", fmt.Errorf("stored SMTP password is empty")
	}
	input := dataBlob{Size: uint32(len(ciphertext)), Data: &ciphertext[0]}
	var output dataBlob
	ok, _, callErr := cryptUnprotectDataProc.Call(
		uintptr(unsafe.Pointer(&input)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbidden,
		uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(ciphertext)
	if ok == 0 {
		return "", fmt.Errorf("Windows DPAPI decryption failed: %w", callErr)
	}
	if output.Data == nil || output.Size == 0 {
		return "", fmt.Errorf("Windows DPAPI returned an empty decrypted value")
	}
	defer localFreeProc.Call(uintptr(unsafe.Pointer(output.Data)))
	plaintext := unsafe.Slice(output.Data, int(output.Size))
	return string(plaintext), nil
}

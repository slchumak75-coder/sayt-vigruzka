//go:build !windows

package server

import "errors"

func protectSecret(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	return "", errors.New("secure SMTP password storage is available only on Windows")
}

func unprotectSecret(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	return "", errors.New("secure SMTP password storage is available only on Windows")
}

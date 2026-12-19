//go:build !windows

package server

import (
	"context"
	"errors"
)

func pickOutputDirectory(context.Context, string) (string, bool, error) {
	return "", false, errors.New("folder selection is supported only on Windows")
}

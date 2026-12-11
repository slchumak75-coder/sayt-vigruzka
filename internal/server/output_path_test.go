package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReserveAvailableOutputPathAvoidsOverwrite(t *testing.T) {
	directory := t.TempDir()
	original := filepath.Join(directory, "export.xlsx")
	if err := os.WriteFile(original, []byte("existing"), 0o600); err != nil {
		t.Fatalf("create existing output: %v", err)
	}

	path, name, err := reserveAvailableOutputPath(directory, "export.xlsx")
	if err != nil {
		t.Fatalf("reserve output path: %v", err)
	}
	if name != "export (1).xlsx" || path != filepath.Join(directory, name) {
		t.Fatalf("got path %q and name %q; want export (1).xlsx", path, name)
	}
	reserved, err := os.Stat(path)
	if err != nil {
		t.Fatalf("reserved output file was not created: %v", err)
	}
	if reserved.Size() != 0 {
		t.Fatalf("newly reserved output has size %d, want 0", reserved.Size())
	}
	originalContents, err := os.ReadFile(original)
	if err != nil {
		t.Fatalf("read existing output: %v", err)
	}
	if string(originalContents) != "existing" {
		t.Fatalf("existing output was changed: %q", originalContents)
	}

	secondPath, secondName, err := reserveAvailableOutputPath(directory, "export.xlsx")
	if err != nil {
		t.Fatalf("reserve second output path: %v", err)
	}
	if secondName != "export (2).xlsx" || secondPath != filepath.Join(directory, secondName) {
		t.Fatalf("second reservation got path %q and name %q; want export (2).xlsx", secondPath, secondName)
	}
}

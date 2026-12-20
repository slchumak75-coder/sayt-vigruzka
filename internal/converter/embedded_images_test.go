package converter

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestInspectIncludesEmbeddedWebPFromXLSXPackage(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "pixel.png")
	sourcePath := filepath.Join(dir, "source.xlsx")
	webpPath := filepath.Join(dir, "source-webp.xlsx")
	webpBytes := []byte("RIFF\x04\x00\x00\x00WEBP")
	pixel := image.NewRGBA(image.Rect(0, 0, 1, 1))
	pixel.Set(0, 0, color.RGBA{R: 20, G: 120, B: 220, A: 255})
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, pixel); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, pngBytes.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	book := excelize.NewFile()
	sheet := book.GetSheetName(0)
	if err := book.SetCellStr(sheet, "A1", "Наименование"); err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellStr(sheet, "B1", "Ссылка на картинку"); err != nil {
		t.Fatal(err)
	}
	if err := book.SetCellStr(sheet, "A2", "Товар с WebP"); err != nil {
		t.Fatal(err)
	}
	// Excelize only creates the drawing/package structure here. The media bytes
	// and extension are replaced below with WebP to exercise OOXML extraction.
	if err := book.AddPicture(sheet, "B2", pngPath, &excelize.GraphicOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := book.SaveAs(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}

	if err := replacePackagePNGWithWebP(sourcePath, webpPath, webpBytes); err != nil {
		t.Fatal(err)
	}
	result, err := Inspect(webpPath, config.DefaultConfig(), 1, sheet)
	if err != nil {
		t.Fatalf("inspect WebP workbook: %v", err)
	}
	if len(result.Source.PreviewRows) != 1 || len(result.Source.PreviewRows[0]) < 2 {
		t.Fatalf("preview rows = %#v, want one data row with an image column", result.Source.PreviewRows)
	}
	got := result.Source.PreviewRows[0][1]
	prefix := "data:image/webp;base64,"
	if !strings.HasPrefix(got, prefix) {
		t.Fatalf("embedded WebP preview = %q, want a WebP data URL", got)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, prefix))
	if err != nil {
		t.Fatalf("decode embedded data URL: %v", err)
	}
	if !bytes.Equal(decoded, webpBytes) {
		t.Fatalf("embedded WebP bytes = %q, want %q", decoded, webpBytes)
	}
}

func replacePackagePNGWithWebP(source, destination string, webpBytes []byte) error {
	input, err := zip.OpenReader(source)
	if err != nil {
		return err
	}
	defer input.Close()
	outputFile, err := os.Create(destination)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(outputFile)
	mediaReplaced := false
	for _, file := range input.File {
		reader, err := file.Open()
		if err != nil {
			_ = writer.Close()
			_ = outputFile.Close()
			return err
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil {
			_ = writer.Close()
			_ = outputFile.Close()
			if readErr != nil {
				return readErr
			}
			return closeErr
		}

		name := file.Name
		if strings.HasPrefix(name, "xl/media/") && strings.HasSuffix(strings.ToLower(name), ".png") {
			name = strings.TrimSuffix(name, ".png") + ".webp"
			data = webpBytes
			mediaReplaced = true
		}
		if strings.HasSuffix(name, ".rels") && strings.Contains(name, "drawing") {
			data = bytes.ReplaceAll(data, []byte(".png"), []byte(".webp"))
		}
		if name == "[Content_Types].xml" {
			data = bytes.Replace(data, []byte(`Extension="png"`), []byte(`Extension="webp"`), 1)
			data = bytes.Replace(data, []byte(`image/png`), []byte(`image/webp`), 1)
		}
		entry, err := writer.Create(name)
		if err != nil {
			_ = writer.Close()
			_ = outputFile.Close()
			return err
		}
		if _, err := entry.Write(data); err != nil {
			_ = writer.Close()
			_ = outputFile.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		_ = outputFile.Close()
		return err
	}
	if err := outputFile.Close(); err != nil {
		return err
	}
	if !mediaReplaced {
		return os.ErrNotExist
	}
	return nil
}

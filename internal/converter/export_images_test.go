package converter

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestAttachExportedPicturesPreservesWebPBytes(t *testing.T) {
	outputPath := filepath.Join(t.TempDir(), "export.xlsx")
	book := excelize.NewFile()
	if err := book.SaveAs(outputPath); err != nil {
		t.Fatalf("save base workbook: %v", err)
	}
	if err := book.Close(); err != nil {
		t.Fatalf("close base workbook: %v", err)
	}

	original := []byte("RIFF\x0c\x00\x00\x00WEBPtest")
	picture := embeddedPicture{
		Data: original, MIMEType: "image/webp", Extension: ".webp",
		WidthEMU: 900000, HeightEMU: 700000,
	}
	if err := attachExportedPictures(outputPath, []exportedPicture{{picture: picture, row: 3, column: 5}}); err != nil {
		t.Fatalf("attach image: %v", err)
	}

	archive, err := zip.OpenReader(outputPath)
	if err != nil {
		t.Fatalf("open exported workbook: %v", err)
	}
	defer archive.Close()
	entries := make(map[string][]byte, len(archive.File))
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", file.Name, err)
		}
		data, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatalf("read zip entry %s: %v", file.Name, err)
		}
		entries[file.Name] = data
	}
	if string(entries["xl/media/image_export_1.webp"]) != string(original) {
		t.Fatal("export did not preserve the original WebP bytes")
	}
	for name, expected := range map[string]string{
		"xl/worksheets/sheet1.xml":            `r:id="rIdExportImages"`,
		"xl/worksheets/_rels/sheet1.xml.rels": `Target="../drawings/drawing1.xml"`,
		"xl/drawings/drawing1.xml":            `r:embed="rIdImage1"`,
		"xl/drawings/_rels/drawing1.xml.rels": `Target="../media/image_export_1.webp"`,
		"[Content_Types].xml":                 `Extension="webp" ContentType="image/webp"`,
	} {
		if !strings.Contains(string(entries[name]), expected) {
			t.Errorf("%s does not contain %q", name, expected)
		}
	}
	if !strings.Contains(string(entries["xl/worksheets/sheet1.xml"]), `dimension ref="A1:E3"`) {
		t.Errorf("worksheet dimension was not expanded to include the picture and rows")
	}
	drawing := string(entries["xl/drawings/drawing1.xml"])
	if !strings.Contains(drawing, `<xdr:col>4</xdr:col><xdr:colOff>0</xdr:colOff><xdr:row>2</xdr:row>`) {
		t.Errorf("picture anchor does not target output cell E3: %s", drawing)
	}
	if _, err := os.Stat(outputPath); err != nil {
		t.Fatalf("output workbook missing after rewrite: %v", err)
	}
}

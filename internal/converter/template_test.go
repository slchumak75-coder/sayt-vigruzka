package converter

import (
	"path/filepath"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestConvertTemplateFiltersByBarcodeAndOverridesCategory(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.xlsx")
	outPath := filepath.Join(dir, "result.xlsx")

	source := excelize.NewFile()
	sheet := source.GetSheetName(0)
	headers := []string{"Название категории", "Наименование", "Штрихкод", "Артикул"}
	for col, value := range headers {
		cell, _ := excelize.CoordinatesToCellName(col+1, 1)
		if err := source.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set header %s: %v", cell, err)
		}
	}
	data := [][]string{
		{"Категория из источника", "Товар совпал", "00123", "ART-1"},
		{"Другая категория", "Товар не совпал", "99999", "ART-2"},
	}
	for rowIndex, row := range data {
		for col, value := range row {
			cell, _ := excelize.CoordinatesToCellName(col+1, rowIndex+2)
			if err := source.SetCellStr(sheet, cell, value); err != nil {
				t.Fatalf("set data %s: %v", cell, err)
			}
		}
	}
	if err := source.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	if err := source.Close(); err != nil {
		t.Fatalf("close source: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"Поставщик шаблона"}
	cfg.SelectedSupplier = "Поставщик шаблона"
	result, err := Convert(cfg, ConvertRequest{
		SourcePath:   sourcePath,
		OutputPath:   outPath,
		HeaderRow:    1,
		Mapping:      map[string]int{"parentid_name1": -1, "name": 1, "barcode": 2, "vendor_code": 3},
		TemplateMode: true,
		TemplateCategories: map[string]string{
			"00123": "Категория из шаблона",
		},
		IncludeLegend: boolPointer(false),
	})
	if err != nil {
		t.Fatalf("convert with template: %v", err)
	}
	if result.RowsConverted != 1 {
		t.Fatalf("rows converted = %d, want 1", result.RowsConverted)
	}

	output, err := excelize.OpenFile(outPath)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer output.Close()
	outSheet := output.GetSheetName(0)
	if got, _ := output.GetCellValue(outSheet, "A2"); got != "Поставщик шаблона" {
		t.Fatalf("exported supplier = %q, want selected supplier", got)
	}
	if got, _ := output.GetCellValue(outSheet, "B2"); got != "Категория из шаблона" {
		t.Fatalf("exported category = %q, want template category", got)
	}
	if got, _ := output.GetCellValue(outSheet, "C2"); got != "00123" {
		t.Fatalf("exported barcode = %q, want leading-zero barcode", got)
	}
	if got, _ := output.GetCellValue(outSheet, "D2"); got != "ART-1" {
		t.Fatalf("exported article = %q, want ART-1", got)
	}
	if got, _ := output.GetCellValue(outSheet, "F2"); got != "Товар совпал" {
		t.Fatalf("exported name = %q, want matching item", got)
	}
	if got, _ := output.GetCellValue(outSheet, "F3"); got != "" {
		t.Fatalf("nonmatching product was exported: %q", got)
	}
}

func boolPointer(value bool) *bool { return &value }

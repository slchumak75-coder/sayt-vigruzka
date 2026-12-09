package converter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestInspectAndConvert(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "source.xlsx")

	// Build a source file with different headers/order.
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	headers := []string{"Наименование", "Артикул", "Бренд", "Цена", "Лишний столбец"}
	for i, h := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		_ = f.SetCellStr(sheet, cell, h)
	}
	row := []string{"Товар 1", "ABC-001", "BrandX", "100,50", "что-то"}
	for i, v := range row {
		cell, _ := excelize.CoordinatesToCellName(i+1, 2)
		_ = f.SetCellStr(sheet, cell, v)
	}
	if err := f.SaveAs(srcPath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	cfg := config.DefaultConfig()
	res, err := Inspect(srcPath, cfg, 1, "")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if res.Source.TotalRows != 1 {
		t.Fatalf("expected 1 data row, got %d", res.Source.TotalRows)
	}

	// Check that key columns were auto-mapped.
	mapped := map[string]int{}
	for _, m := range res.Mapping {
		mapped[m.TargetKey] = m.SourceIndex
	}
	if mapped["name"] < 0 {
		t.Fatalf("expected name to be mapped, got %d", mapped["name"])
	}
	if mapped["vendor_code"] < 0 {
		t.Fatalf("expected vendor_code to be mapped, got %d", mapped["vendor_code"])
	}
	if mapped["brand"] < 0 {
		t.Fatalf("expected brand to be mapped, got %d", mapped["brand"])
	}
	if mapped["price"] < 0 {
		t.Fatalf("expected price to be mapped, got %d", mapped["price"])
	}

	// Convert.
	outPath := filepath.Join(dir, "out.xlsx")
	conv, err := Convert(cfg, ConvertRequest{
		SourcePath: srcPath,
		HeaderRow:  1,
		OutputPath: outPath,
	})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if conv.RowsConverted != 1 {
		t.Fatalf("expected 1 row converted, got %d", conv.RowsConverted)
	}
	if conv.ColumnsMapped < 4 {
		t.Fatalf("expected at least 4 mapped columns, got %d", conv.ColumnsMapped)
	}

	// Read output and verify.
	out, err := excelize.OpenFile(outPath)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer out.Close()
	outSheet := out.GetSheetName(0)

	// Headers
	gotA1, _ := out.GetCellValue(outSheet, "A1")
	gotB1, _ := out.GetCellValue(outSheet, "B1")
	gotC1, _ := out.GetCellValue(outSheet, "C1")
	gotD1, _ := out.GetCellValue(outSheet, "D1")
	gotE1, _ := out.GetCellValue(outSheet, "E1")
	if gotA1 != "parentid_name1" {
		t.Fatalf("expected A1=parentid_name1, got %q", gotA1)
	}
	if gotB1 != "name" {
		t.Fatalf("expected B1=name, got %q", gotB1)
	}
	if gotC1 != "vendor_code" {
		t.Fatalf("expected C1=vendor_code, got %q", gotC1)
	}
	if gotD1 != "brand" {
		t.Fatalf("expected D1=brand, got %q", gotD1)
	}
	if gotE1 != "price" {
		t.Fatalf("expected E1=price, got %q", gotE1)
	}

	// Data
	gotB2, _ := out.GetCellValue(outSheet, "B2")
	gotC2, _ := out.GetCellValue(outSheet, "C2")
	gotD2, _ := out.GetCellValue(outSheet, "D2")
	gotE2, _ := out.GetCellValue(outSheet, "E2")
	if gotB2 != "Товар 1" {
		t.Fatalf("expected B2=Товар 1, got %q", gotB2)
	}
	if gotC2 != "ABC-001" {
		t.Fatalf("expected C2=ABC-001, got %q", gotC2)
	}
	if gotD2 != "BrandX" {
		t.Fatalf("expected D2=BrandX, got %q", gotD2)
	}
	if gotE2 != "100,50" {
		t.Fatalf("expected E2=100,50, got %q", gotE2)
	}

	// Legend should exist in R and T below data.
	gotR, _ := out.GetCellValue(outSheet, "R6") // row 2 data + gap 3 + 1 = row 6 for first legend entry
	gotT, _ := out.GetCellValue(outSheet, "T6")
	if gotR != "parentid_name1" {
		t.Fatalf("expected legend key in R6=parentid_name1, got %q", gotR)
	}
	if gotT == "" {
		t.Fatalf("expected legend name in T6, got empty")
	}

	// Ensure output file exists and is non-empty.
	st, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if st.Size() == 0 {
		t.Fatalf("output file is empty")
	}
}

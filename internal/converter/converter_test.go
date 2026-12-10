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

	rows, err := out.GetRows(outSheet)
	if err != nil {
		t.Fatalf("get rows: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("expected at least 2 rows, got %d", len(rows))
	}

	header := rows[0]
	data := rows[1]
	colIndex := map[string]int{}
	for i, h := range header {
		colIndex[h] = i
	}

	// Verify required columns exist in header (display names, as in table)
	for _, name := range []string{"Название категории", "Штрихкод", "Артикул", "Ссылка на картинку", "Наименование", "Розничная цена", "Бренд"} {
		if _, ok := colIndex[name]; !ok {
			t.Fatalf("expected header to contain %q, got %v", name, header)
		}
	}

	get := func(name string) string {
		idx, ok := colIndex[name]
		if !ok || idx >= len(data) {
			return ""
		}
		return data[idx]
	}

	if get("Наименование") != "Товар 1" {
		t.Fatalf("expected Наименование=Товар 1, got %q", get("Наименование"))
	}
	if get("Артикул") != "ABC-001" {
		t.Fatalf("expected Артикул=ABC-001, got %q", get("Артикул"))
	}
	if get("Бренд") != "BrandX" {
		t.Fatalf("expected Бренд=BrandX, got %q", get("Бренд"))
	}
	if get("Розничная цена") != "100,50" {
		t.Fatalf("expected Розничная цена=100,50, got %q", get("Розничная цена"))
	}

	// Legend should exist in R and T below data (row 2 data + gap 3 + 1 = row 6 for first legend entry)
	gotR, _ := out.GetCellValue(outSheet, "R6")
	gotT, _ := out.GetCellValue(outSheet, "T6")
	if gotR == "" {
		t.Fatalf("expected legend key in R6, got empty")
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

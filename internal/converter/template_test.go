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
	headers := []string{"Название категории", "parentid_name2", "Наименование", "Штрихкод", "Артикул"}
	for col, value := range headers {
		cell, _ := excelize.CoordinatesToCellName(col+1, 1)
		if err := source.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set header %s: %v", cell, err)
		}
	}
	data := [][]string{
		{"Категория из источника", "Подкатегория из источника", "Товар совпал", "00123", "ART-1"},
		{"Другая категория", "Другая подкатегория", "Товар не совпал", "99999", "ART-2"},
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
		Mapping:      map[string]int{"parentid_name1": -1, "name": 2, "barcode": 3, "vendor_code": 4},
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
	if got, _ := output.GetCellValue(outSheet, "B1"); got != "Срок доставки" {
		t.Fatalf("delivery lead-time header = %q", got)
	}
	if got, _ := output.GetCellValue(outSheet, "C1"); got != "Стоимость доставки" {
		t.Fatalf("delivery cost header = %q", got)
	}
	if got, _ := output.GetCellValue(outSheet, "D2"); got != "Категория из шаблона" {
		t.Fatalf("exported category = %q, want template category", got)
	}
	if got, _ := output.GetCellValue(outSheet, "E1"); got != "Название подкатегории" {
		t.Fatalf("subcategory header = %q, want configured title", got)
	}
	if got, _ := output.GetCellValue(outSheet, "E2"); got != "Подкатегория из источника" {
		t.Fatalf("exported subcategory = %q, want source subcategory", got)
	}
	if got, _ := output.GetCellValue(outSheet, "F2"); got != "00123" {
		t.Fatalf("exported barcode = %q, want leading-zero barcode", got)
	}
	if got, _ := output.GetCellValue(outSheet, "G2"); got != "ART-1" {
		t.Fatalf("exported article = %q, want ART-1", got)
	}
	if got, _ := output.GetCellValue(outSheet, "I2"); got != "Товар совпал" {
		t.Fatalf("exported name = %q, want matching item", got)
	}
	if got, _ := output.GetCellValue(outSheet, "I3"); got != "" {
		t.Fatalf("nonmatching product was exported: %q", got)
	}
}

func TestConvertTemplateItemsMatchesArticleFallbackAndAppliesSubcategory(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.xlsx")
	source := excelize.NewFile()
	sheet := source.GetSheetName(0)
	for column, value := range []string{"Название категории", "Название подкатегории", "Наименование", "Штрихкод", "Артикул"} {
		cell, _ := excelize.CoordinatesToCellName(column+1, 1)
		if err := source.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set header: %v", err)
		}
	}
	for column, value := range []string{"Исходная категория", "Исходная подкатегория", "Товар", "000123", "ART-1"} {
		cell, _ := excelize.CoordinatesToCellName(column+1, 2)
		if err := source.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set row value: %v", err)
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
	mapping := map[string]int{"parentid_name1": 0, "parentid_name2": 1, "name": 2, "barcode": 3, "vendor_code": 4}
	templateItems := []TemplateItem{{Category: "Категория из шаблона", Subcategory: "Подкатегория из шаблона", Article: "ART-1"}}

	for _, test := range []struct {
		name                 string
		subcategoryOverrides map[int]string
		wantSubcategory      string
	}{
		{name: "template value", wantSubcategory: "Подкатегория из шаблона"},
		{name: "manual override", subcategoryOverrides: map[int]string{2: "Ручная подкатегория"}, wantSubcategory: "Ручная подкатегория"},
	} {
		t.Run(test.name, func(t *testing.T) {
			outputPath := filepath.Join(dir, test.name+".xlsx")
			_, err := Convert(cfg, ConvertRequest{
				SourcePath: sourcePath, OutputPath: outputPath, HeaderRow: 1, SheetName: sheet,
				Mapping: mapping, TemplateMode: true, TemplateItems: templateItems,
				SubcategoryOverrides: test.subcategoryOverrides, IncludeLegend: boolPointer(false),
			})
			if err != nil {
				t.Fatalf("convert with template: %v", err)
			}
			output, err := excelize.OpenFile(outputPath)
			if err != nil {
				t.Fatalf("open output: %v", err)
			}
			defer output.Close()
			outSheet := output.GetSheetList()[0]
			if got, _ := output.GetCellValue(outSheet, "D2"); got != "Категория из шаблона" {
				t.Errorf("exported category = %q, want template category", got)
			}
			if got, _ := output.GetCellValue(outSheet, "E2"); got != test.wantSubcategory {
				t.Errorf("exported subcategory = %q, want %q", got, test.wantSubcategory)
			}
		})
	}
}

func boolPointer(value bool) *bool { return &value }

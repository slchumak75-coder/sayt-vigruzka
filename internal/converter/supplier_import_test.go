package converter

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestInspectForSupplierAppliesSavedColumnProfile(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "bomak.xlsx")
	book := excelize.NewFile()
	sheet := book.GetSheetName(0)
	for i, header := range []string{"Артикул", "Размер", "Материал"} {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := book.SetCellStr(sheet, cell, header); err != nil {
			t.Fatal(err)
		}
	}
	if err := book.SetCellStr(sheet, "A2", "BM-001"); err != nil {
		t.Fatal(err)
	}
	if err := book.SaveAs(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"БоМакСтрой"}
	cfg.SupplierImportProfiles = map[string]config.SupplierImportProfile{
		"БоМакСтрой": {
			Columns: map[string][]config.SupplierSourceColumn{
				"description_short": {
					{Index: 2, Header: "Материал"},
					{Index: 1, Header: "Размер"},
				},
			},
		},
	}
	result, err := InspectForSupplier(sourcePath, cfg, 1, "", "бОмакстрой")
	if err != nil {
		t.Fatal(err)
	}
	for _, mapping := range result.Mapping {
		if mapping.TargetKey == "description_short" {
			if mapping.SourceIndex != 2 || !reflect.DeepEqual(mapping.SourceIndices, []int{2, 1}) {
				t.Fatalf("description mapping = index %d, indices %v; want 2 and [2 1]", mapping.SourceIndex, mapping.SourceIndices)
			}
			return
		}
	}
	t.Fatal("description_short mapping not returned")
}

func TestConvertComposesDescriptionFromSelectedColumns(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "source.xlsx")
	outputPath := filepath.Join(dir, "output.xlsx")
	book := excelize.NewFile()
	sheet := book.GetSheetName(0)
	_ = book.SetCellStr(sheet, "A1", "Краткое описание 1")
	_ = book.SetCellStr(sheet, "B1", "Краткое описание 2")
	_ = book.SetCellStr(sheet, "A2", "Размер: 1220")
	_ = book.SetCellStr(sheet, "B2", "Материал: SPC")
	if err := book.SaveAs(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.Columns = []config.Column{{Order: 1, Key: "description_short", Name: "Краткая характеристика", Enabled: true}}
	noLegend := false
	if _, err := Convert(cfg, ConvertRequest{
		SourcePath:       sourcePath,
		HeaderRow:        1,
		Mapping:          map[string]int{"description_short": 0},
		CompositeMapping: map[string][]int{"description_short": {0, 1}},
		OutputPath:       outputPath,
		IncludeLegend:    &noLegend,
	}); err != nil {
		t.Fatal(err)
	}
	output, err := excelize.OpenFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	value, err := output.GetCellValue("Выгрузка", "D2")
	if err != nil {
		t.Fatal(err)
	}
	if value != "Размер: 1220\nМатериал: SPC" {
		t.Fatalf("composed description = %q", value)
	}
	if _, err := os.Stat(outputPath); err != nil {
		t.Fatal(err)
	}
}

package converter

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestTargetMatchesRequiresExactHeader(t *testing.T) {
	target := config.Column{
		Key:  "vendor_code",
		Name: "Артикул",
	}
	if !targetMatches(target, config.NormalizeHeader("Артикул")) {
		t.Fatal("expected exact target name to match")
	}
	for _, header := range []string{"sku", "Код", "Код товара"} {
		if targetMatches(target, config.NormalizeHeader(header)) {
			t.Fatalf("expected non-exact source header %q not to auto-match", header)
		}
	}
	price := config.Column{Key: "price", Name: "Розничная цена"}
	if targetMatches(price, config.NormalizeHeader("Цена")) {
		t.Fatal("expected category-independent price synonym not to auto-match")
	}
}

func TestMatchTemplateItemUsesFirstPopulatedIdentifierInPriorityOrder(t *testing.T) {
	lookup := indexTemplateItems([]TemplateItem{
		{Category: "Barcode match", Barcode: "000123", Article: "ARTICLE-B", Name: "Product B"},
		{Category: "Article match", Article: "ARTICLE-A", Name: "Product A"},
		{Category: "Name match", Name: "Product C"},
	})
	mapping := map[string]int{"barcode": 0, "vendor_code": 1, "name": 2}

	cases := []struct {
		name string
		row  []string
		want string
		ok   bool
	}{
		{name: "barcode wins", row: []string{"000123", "ARTICLE-A", "Product C"}, want: "Barcode match", ok: true},
		{name: "article is fallback after barcode miss", row: []string{"999999", "ARTICLE-A", "Product C"}, want: "Article match", ok: true},
		{name: "article used when barcode absent", row: []string{"", "ARTICLE-A", "Product C"}, want: "Article match", ok: true},
		{name: "name is fallback after article miss", row: []string{"", "UNKNOWN", "Product C"}, want: "Name match", ok: true},
		{name: "name used when stronger identifiers absent", row: []string{"", "", "Product C"}, want: "Name match", ok: true},
		{name: "name matching ignores case and repeated spaces", row: []string{"", "", "  PRODUCT   C "}, want: "Name match", ok: true},
		{name: "no identifier match", row: []string{"999999", "UNKNOWN", "No match"}, ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := matchTemplateItem(tc.row, mapping, lookup)
			if ok != tc.ok || (ok && item.Category != tc.want) {
				t.Fatalf("matchTemplateItem() = (%+v, %v), want category %q and matched=%v", item, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := matchTemplateItem([]string{"000123"}, map[string]int{}, lookup); ok {
		t.Fatal("an unmapped identifier must not read the first source column")
	}
}

func TestMatchTemplateSkipsAmbiguousNamesButUsesUniqueBarcodes(t *testing.T) {
	sharedName := "Крепёжный для расширительного бака"
	lookup := indexTemplateItems([]TemplateItem{
		{Category: "Категория 1", Barcode: "001", Name: sharedName},
		{Category: "Категория 2", Barcode: "002", Name: sharedName},
	})
	if _, exists := lookup[templateLookupKey("name", sharedName)]; exists {
		t.Fatal("a shared name with conflicting categories must not be used as a lookup key")
	}
	mapping := map[string]int{"barcode": 0, "name": 1}
	for _, tc := range []struct {
		row  []string
		want string
		ok   bool
	}{
		{row: []string{"001", sharedName}, want: "Категория 1", ok: true},
		{row: []string{"002", sharedName}, want: "Категория 2", ok: true},
		{row: []string{"", sharedName}, ok: false},
	} {
		item, ok := matchTemplateItem(tc.row, mapping, lookup)
		if ok != tc.ok || (ok && item.Category != tc.want) {
			t.Fatalf("matchTemplateItem(%v) = (%+v, %v), want category %q and matched=%v", tc.row, item, ok, tc.want, tc.ok)
		}
	}
}

func TestTransformWarehouseValueUsesFourConfiguredCases(t *testing.T) {
	rules := config.StockSettings{
		ZeroReplacement:           "нет в наличии",
		NonZeroReplacement:        "в наличии",
		DaysThreshold:              4,
		BelowThresholdReplacement:  "ожидается",
		AtOrAboveReplacement:       "под заказ",
	}
	cases := []struct {
		input string
		want  string
	}{
		{input: "0", want: "нет в наличии"},
		{input: "0 дней", want: "нет в наличии"},
		{input: "12", want: "в наличии"},
		{input: "3 дня", want: "ожидается"},
		{input: "4 дня", want: "под заказ"},
		{input: " 8 дней ", want: "под заказ"},
		{input: "не указано", want: "не указано"},
	}
	for _, tc := range cases {
		if got := transformWarehouseValue(tc.input, rules); got != tc.want {
			t.Errorf("transformWarehouseValue(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	rules.ZeroReplacement = ""
	if got := transformWarehouseValue("0", rules); got != "0" {
		t.Errorf("empty replacement should preserve source; got %q", got)
	}
}

func TestConvertAppliesWarehouseReplacementsToExport(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "warehouse.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	_ = f.SetCellStr(sheet, "A1", "warehouse_all")
	values := []string{"0", "7", "3 дня", "4 дня"}
	for i, value := range values {
		cell, _ := excelize.CoordinatesToCellName(1, i+2)
		if err := f.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set source value: %v", err)
		}
	}
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"Поставщик тест"}
	cfg.SelectedSupplier = "Поставщик тест"
	// Supplier rule: the source text "7" means "Нет в наличии" and becomes "0"; every other value becomes "1".
	cfg.SupplierSettings = map[string]config.SupplierExportSettings{
		"Поставщик тест": {StockSources: []string{"7"}},
	}
	includeLegend := false
	outputPath := filepath.Join(dir, "warehouse-output.xlsx")
	if _, err := Convert(cfg, ConvertRequest{
		SourcePath:                 sourcePath,
		HeaderRow:                  1,
		SheetName:                  sheet,
		OutputPath:                 outputPath,
		IncludeLegend:              &includeLegend,
		MinimumQuantityOverrides: map[int]string{2: "6"},
	}); err != nil {
		t.Fatalf("convert source: %v", err)
	}

	out, err := excelize.OpenFile(outputPath)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer out.Close()
	if got, err := out.GetCellValue(out.GetSheetName(0), "A1"); err != nil || got != "Поставщик" {
		t.Fatalf("first output header = %q, err=%v; want Поставщик", got, err)
	}
	stockColumn := -1
	for index, column := range cfg.ExportColumnsSorted() {
		if column.Key == "warehouse_all" {
			stockColumn = index + 4 // one-based output column plus the three supplier columns
			break
		}
	}
	if stockColumn < 4 {
		t.Fatal("warehouse_all is not enabled for export")
	}
	minimumQuantityColumn := -1
	for index, column := range cfg.ExportColumnsSorted() {
		if column.Key == "prop_quantity_min" {
			minimumQuantityColumn = index + 4
			break
		}
	}
	if minimumQuantityColumn < 4 {
		t.Fatal("prop_quantity_min is not enabled for export")
	}
	quantityCell, _ := excelize.CoordinatesToCellName(minimumQuantityColumn, 2)
	if got, err := out.GetCellValue(out.GetSheetName(0), quantityCell); err != nil || got != "6" {
		t.Fatalf("minimum quantity in %s = %q, err=%v; want 6", quantityCell, got, err)
	}
	want := []string{"1", "0", "1", "1"}
	for rowIndex, expected := range want {
		rowNumber := rowIndex + 2
		if got, err := out.GetCellValue(out.GetSheetName(0), fmt.Sprintf("A%d", rowNumber)); err != nil || got != "Поставщик тест" {
			t.Errorf("supplier in row %d = %q, err=%v; want Поставщик тест", rowNumber, got, err)
		}
		cell, _ := excelize.CoordinatesToCellName(stockColumn, rowNumber)
		got, err := out.GetCellValue(out.GetSheetName(0), cell)
		if err != nil {
			t.Fatalf("read output %s: %v", cell, err)
		}
		if got != expected {
			t.Errorf("exported %s = %q, want %q", cell, got, expected)
		}
	}
}

func TestUniqueColumnValuesReadsAllRows(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "categories.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	_ = f.SetCellStr(sheet, "A1", "Категория")
	_ = f.SetCellStr(sheet, "A2", "Одежда")
	_ = f.SetCellStr(sheet, "A3", "Обувь")
	_ = f.SetCellStr(sheet, "A4", "Одежда")
	_ = f.SetCellStr(sheet, "A5", "  Аксессуары  ")
	for row := 6; row <= 305; row++ {
		cell, _ := excelize.CoordinatesToCellName(1, row)
		_ = f.SetCellStr(sheet, cell, "Одежда")
	}
	_ = f.SetCellStr(sheet, "A306", "Категория после первых 300 строк")
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	values, err := UniqueColumnValues(sourcePath, 1, sheet, 0)
	if err != nil {
		t.Fatalf("read categories: %v", err)
	}
	want := []string{"Одежда", "Обувь", "Аксессуары", "Категория после первых 300 строк"}
	if len(values) != len(want) {
		t.Fatalf("expected %v, got %v", want, values)
	}
	for i := range want {
		if values[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, values)
		}
	}
}

func TestInspectIncludesAllSourceRows(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "all-rows.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	if err := f.SetCellStr(sheet, "A1", "Наименование"); err != nil {
		t.Fatalf("set header: %v", err)
	}
	const dataRows = 50_000
	for rowNumber := 2; rowNumber <= dataRows+1; rowNumber++ {
		cell, _ := excelize.CoordinatesToCellName(1, rowNumber)
		if err := f.SetCellStr(sheet, cell, fmt.Sprintf("Товар %d", rowNumber-1)); err != nil {
			t.Fatalf("set data row %d: %v", rowNumber, err)
		}
	}
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	result, err := Inspect(sourcePath, config.DefaultConfig(), 1, sheet)
	if err != nil {
		t.Fatalf("inspect source: %v", err)
	}
	if result.Source.TotalRows != dataRows {
		t.Fatalf("expected %d source rows, got %d", dataRows, result.Source.TotalRows)
	}
	if len(result.Source.PreviewRows) != dataRows {
		t.Fatalf("expected all %d rows in the table data, got %d", dataRows, len(result.Source.PreviewRows))
	}
	if len(result.Source.PreviewRowNumbers) != dataRows {
		t.Fatalf("expected a source row number for each item, got %d", len(result.Source.PreviewRowNumbers))
	}
	if result.Source.PreviewRowNumbers[0] != 2 || result.Source.PreviewRowNumbers[dataRows-1] != dataRows+1 {
		t.Fatalf("expected source row numbers 2 through %d, got first=%d last=%d", dataRows+1, result.Source.PreviewRowNumbers[0], result.Source.PreviewRowNumbers[dataRows-1])
	}
}

func TestInspectIncludesEmbeddedImageInPreview(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "embedded-image.xlsx")
	imagePath := filepath.Join(dir, "pixel.png")
	var pngBytes bytes.Buffer
	pixel := image.NewRGBA(image.Rect(0, 0, 1, 1))
	pixel.Set(0, 0, color.RGBA{R: 20, G: 120, B: 220, A: 255})
	if err := png.Encode(&pngBytes, pixel); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imagePath, pngBytes.Bytes(), 0o600); err != nil {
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
	if err := book.SetCellStr(sheet, "A2", "Товар с фото"); err != nil {
		t.Fatal(err)
	}
	if err := book.AddPicture(sheet, "B2", imagePath, &excelize.GraphicOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := book.SaveAs(sourcePath); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}

	result, err := Inspect(sourcePath, config.DefaultConfig(), 1, sheet)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Source.PreviewRows) != 1 || len(result.Source.PreviewRows[0]) < 2 {
		t.Fatalf("preview rows = %#v, want one row with image column", result.Source.PreviewRows)
	}
	if got := result.Source.PreviewRows[0][1]; !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Fatalf("embedded image preview = %q, want data:image/png;base64 URL", got)
	}
}

func TestInspectAndConvert(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "source.xlsx")

	// Build a source file with different headers/order.
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	headers := []string{"Наименование", "Артикул", "Бренд", "Розничная цена", "Лишний столбец"}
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
	if len(res.Source.PreviewRowNumbers) != 1 || res.Source.PreviewRowNumbers[0] != 2 {
		t.Fatalf("expected preview row to retain source worksheet row 2, got %v", res.Source.PreviewRowNumbers)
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

func TestConvertAddsNoveltyColumnAndHighlightsNewRows(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "novelty.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	headers := []string{"Наименование", "prop_new", "Дата ближайшей поставки", "prop_length", "prop_width", "prop_height", "prop_weight_gross"}
	for i, header := range headers {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		if err := f.SetCellStr(sheet, cell, header); err != nil {
			t.Fatalf("set source header: %v", err)
		}
	}
	data := [][]string{
		{"Новая номенклатура", "1", "2027-06-01", "0,17", "0,2", "1", "0.5"},
		{"Обычная номенклатура", "0", "2027-06-02", "0,12", "0,1", "2", "3"},
	}
	for rowIndex, row := range data {
		for colIndex, value := range row {
			cell, _ := excelize.CoordinatesToCellName(colIndex+1, rowIndex+2)
			if err := f.SetCellStr(sheet, cell, value); err != nil {
				t.Fatalf("set source data: %v", err)
			}
		}
	}
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"Поставщик тестовый"}
	cfg.SelectedSupplier = "Поставщик тестовый"
	cfg.SupplierSettings = map[string]config.SupplierExportSettings{
		"Поставщик тестовый": {
			LeadTimeMode: config.SupplierLeadTimeDays, LeadTimeDays: "3",
			DeliveryMode: config.SupplierDeliveryFreeFrom, FreeDeliveryFrom: "1000",
			DimensionUnit: config.SupplierDimensionMM, WeightUnit: config.SupplierWeightKilogram,
		},
	}
	inspect, err := Inspect(sourcePath, cfg, 1, sheet)
	if err != nil {
		t.Fatalf("inspect source: %v", err)
	}
	mapping := map[string]int{}
	for _, item := range inspect.Mapping {
		mapping[item.TargetKey] = item.SourceIndex
	}
	if mapping["prop_new"] != 1 {
		t.Fatalf("expected prop_new to auto-map to source column B, got %d", mapping["prop_new"])
	}

	includeLegend := false
	outputPath := filepath.Join(dir, "novelty-output.xlsx")
	_, err = Convert(cfg, ConvertRequest{
		SourcePath:    sourcePath,
		HeaderRow:     1,
		SheetName:     sheet,
		OutputPath:    outputPath,
		IncludeLegend: &includeLegend,
	})
	if err != nil {
		t.Fatalf("convert source: %v", err)
	}

	out, err := excelize.OpenFile(outputPath)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer out.Close()
	outSheet := out.GetSheetName(0)
	rows, err := out.GetRows(outSheet)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected header and two product rows, got %d: %v", len(rows), rows)
	}
	if len(rows[0]) != 29 {
		t.Fatalf("expected 29 output columns including supplier fields, got %d", len(rows[0]))
	}
	if rows[0][0] != "Поставщик" || rows[0][1] != "Срок доставки" || rows[0][2] != "Стоимость доставки" || rows[0][3] != "Название категории" || rows[0][4] != "Название подкатегории" || rows[0][12] != "Наценка" || rows[0][16] != "Новинка" || rows[0][17] != "Дата ближайшей поставки" {
		t.Fatalf("unexpected fixed supplier columns or target order: A:R=%q:%q:%q:%q:%q:%q:%q:%q", rows[0][0], rows[0][1], rows[0][2], rows[0][3], rows[0][4], rows[0][12], rows[0][16], rows[0][17])
	}
	if got, _ := out.GetCellValue(outSheet, "A2"); got != "Поставщик тестовый" {
		t.Fatalf("supplier column = %q", got)
	}
	if got, _ := out.GetCellValue(outSheet, "B2"); got != "3" {
		t.Fatalf("delivery lead time = %q, want 3", got)
	}
	if got, _ := out.GetCellValue(outSheet, "C2"); got != "Бесплатно от 1000 руб." {
		t.Fatalf("delivery cost = %q", got)
	}
	if got, _ := out.GetCellValue(outSheet, "Q2"); got != "1" {
		t.Fatalf("expected new-item flag in Q2, got %q", got)
	}
	if got, _ := out.GetCellValue(outSheet, "R2"); got != "2027-06-01" {
		t.Fatalf("expected delivery date in R2, got %q", got)
	}
	for cell, want := range map[string]string{"Z2": "0,17 мм.", "AA2": "0,2 мм.", "AB2": "1 мм.", "AC2": "0.5 Кг."} {
		if got, _ := out.GetCellValue(outSheet, cell); got != want {
			t.Fatalf("dimension %s = %q, want %q", cell, got, want)
		}
	}

	rowStyle, err := out.GetCellStyle(outSheet, "A2")
	if err != nil {
		t.Fatalf("get highlighted row style: %v", err)
	}
	if rowStyle == 0 {
		t.Fatal("expected the row with Новинка=1 to have a fill style")
	}
	for _, cell := range []string{"Q2", "AC2"} {
		got, err := out.GetCellStyle(outSheet, cell)
		if err != nil {
			t.Fatalf("get style for %s: %v", cell, err)
		}
		if got != rowStyle {
			t.Fatalf("expected %s to share the highlighted row style %d, got %d", cell, rowStyle, got)
		}
	}
	for _, cell := range []string{"A3", "P3", "AB3"} {
		got, err := out.GetCellStyle(outSheet, cell)
		if err != nil {
			t.Fatalf("get style for normal row %s: %v", cell, err)
		}
		if got != 0 {
			t.Fatalf("expected row with Новинка=0 to remain unhighlighted at %s, got style %d", cell, got)
		}
	}
}

func TestConvertCategoryOverrideIsScopedToSourceRow(t *testing.T) {
	dir := t.TempDir()
	sourcePath := filepath.Join(dir, "categories.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	_ = f.SetCellStr(sheet, "A1", "Категория")
	_ = f.SetCellStr(sheet, "B1", "Наименование")
	_ = f.SetCellStr(sheet, "C1", "Название подкатегории")
	_ = f.SetCellStr(sheet, "A2", "Одежда")
	_ = f.SetCellStr(sheet, "B2", "Товар первый")
	_ = f.SetCellStr(sheet, "C2", "Верхняя одежда")
	_ = f.SetCellStr(sheet, "A3", "Одежда")
	_ = f.SetCellStr(sheet, "B3", "Товар второй")
	_ = f.SetCellStr(sheet, "C3", "Верхняя одежда")
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	_ = f.Close()

	cfg := config.DefaultConfig()
	inspect, err := Inspect(sourcePath, cfg, 1, sheet)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if len(inspect.Source.PreviewRowNumbers) != 2 || inspect.Source.PreviewRowNumbers[1] != 3 {
		t.Fatalf("expected second preview row to refer to source row 3, got %v", inspect.Source.PreviewRowNumbers)
	}

	includeLegend := false
	outputPath := filepath.Join(dir, "converted.xlsx")
	_, err = Convert(cfg, ConvertRequest{
		SourcePath: sourcePath,
		HeaderRow:  1,
		SheetName:  sheet,
		Mapping: map[string]int{
			"parentid_name1": 0,
			"name":           1,
			"parentid_name2": 2,
		},
		CategoryOverrides:    map[int]string{3: "Аксессуары"},
		SubcategoryOverrides: map[int]string{3: "Другая подкатегория"},
		IncludeLegend:     &includeLegend,
		OutputPath:        outputPath,
	})
	if err != nil {
		t.Fatalf("convert: %v", err)
	}

	out, err := excelize.OpenFile(outputPath)
	if err != nil {
		t.Fatalf("open output: %v", err)
	}
	defer out.Close()
	outRows, err := out.GetRows(out.GetSheetName(0))
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if len(outRows) != 3 {
		t.Fatalf("expected header and two product rows, got %d rows: %v", len(outRows), outRows)
	}

	categoryColumn := -1
	for i, header := range outRows[0] {
		if header == "Название категории" {
			categoryColumn = i
			break
		}
	}
	if categoryColumn < 0 {
		t.Fatalf("category header not found in %v", outRows[0])
	}
	if got := outRows[1][categoryColumn]; got != "Одежда" {
		t.Fatalf("first product category changed unexpectedly: got %q", got)
	}
	if got := outRows[2][categoryColumn]; got != "Аксессуары" {
		t.Fatalf("override not applied to the selected product: got %q", got)
	}
	subcategoryColumn := -1
	for i, header := range outRows[0] {
		if header == "Название подкатегории" {
			subcategoryColumn = i
			break
		}
	}
	if subcategoryColumn < 0 {
		t.Fatalf("subcategory header not found in %v", outRows[0])
	}
	if got := outRows[1][subcategoryColumn]; got != "Верхняя одежда" {
		t.Fatalf("first product subcategory changed unexpectedly: got %q", got)
	}
	if got := outRows[2][subcategoryColumn]; got != "Другая подкатегория" {
		t.Fatalf("subcategory override not applied to the selected product: got %q", got)
	}
}

func TestOutputNameUsesImporterNameAndDate(t *testing.T) {
	date := time.Date(2026, time.December, 10, 23, 59, 0, 0, time.UTC)
	got := DefaultOutputName(`ООО "ТД Комплект", РБ, г.Минск, ул. Кнорина,д.50,к.302 А`, date)
	want := "ООО_ТД_Комплект_2026-12-10.xlsx"
	if got != want {
		t.Fatalf("output filename = %q, want %q", got, want)
	}
}

func TestOutputNameFallsBackWhenImporterIsMissing(t *testing.T) {
	date := time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC)
	got := DefaultOutputName("", date)
	want := "Выгрузка_2026-12-10.xlsx"
	if got != want {
		t.Fatalf("fallback filename = %q, want %q", got, want)
	}
}

func TestFirstNonEmptyColumnValueSkipsBlankRows(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "importer.xlsx")
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	if err := f.SetCellStr(sheet, "A1", "Товар"); err != nil {
		t.Fatalf("set product header: %v", err)
	}
	if err := f.SetCellStr(sheet, "B1", "Импортер"); err != nil {
		t.Fatalf("set importer header: %v", err)
	}
	if err := f.SetCellStr(sheet, "A2", "Строка без импортёра"); err != nil {
		t.Fatalf("set first product: %v", err)
	}
	if err := f.SetCellStr(sheet, "A3", "Строка с импортёром"); err != nil {
		t.Fatalf("set second product: %v", err)
	}
	if err := f.SetCellStr(sheet, "B3", `ООО "ТД Комплект", РБ, г.Минск`); err != nil {
		t.Fatalf("set importer value: %v", err)
	}
	if err := f.SetCellStr(sheet, "B4", "Другой импортёр, РБ, г.Минск"); err != nil {
		t.Fatalf("set later importer value: %v", err)
	}
	if err := f.SaveAs(sourcePath); err != nil {
		t.Fatalf("save source: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close source: %v", err)
	}

	got, err := FirstNonEmptyColumnValue(sourcePath, 1, sheet, 1)
	if err != nil {
		t.Fatalf("read importer value: %v", err)
	}
	want := `ООО "ТД Комплект", РБ, г.Минск`
	if got != want {
		t.Fatalf("first importer value = %q, want %q", got, want)
	}
}

func TestSupplierLeadTimeValue(t *testing.T) {
	wednesday := time.Date(2026, time.December, 9, 15, 30, 0, 0, time.UTC)
	if got := supplierLeadTimeValue(wednesday, config.SupplierExportSettings{LeadTimeMode: config.SupplierLeadTimeDays, LeadTimeDays: "3"}); got != "3" {
		t.Fatalf("numeric lead time = %q, want 3", got)
	}
	if got := supplierLeadTimeValue(wednesday, config.SupplierExportSettings{LeadTimeMode: config.SupplierLeadTimeDays, LeadTimeDays: "003"}); got != "003" {
		t.Fatalf("numeric lead time should preserve the entered value, got %q", got)
	}
	if got := supplierLeadTimeValue(wednesday, config.SupplierExportSettings{LeadTimeMode: config.SupplierLeadTimeWeekday, LeadTimeWeekday: "thursday"}); got != "10.12.2026" {
		t.Fatalf("next Thursday = %q, want 10.12.2026", got)
	}
	thursday := time.Date(2026, time.December, 10, 9, 0, 0, 0, time.UTC)
	if got := supplierLeadTimeValue(thursday, config.SupplierExportSettings{LeadTimeMode: config.SupplierLeadTimeWeekday, LeadTimeWeekday: "четверг"}); got != "10.12.2026" {
		t.Fatalf("same-day Thursday = %q, want 10.12.2026", got)
	}
	if got := supplierLeadTimeValue(wednesday, config.SupplierExportSettings{LeadTimeMode: config.SupplierLeadTimeWeekday, LeadTimeWeekday: "unknown"}); got != "" {
		t.Fatalf("invalid weekday should be blank, got %q", got)
	}
}

func TestSupplierDeliveryCostValueOptions(t *testing.T) {
	cases := []struct {
		name string
		rules config.SupplierExportSettings
		want string
	}{
		{name: "free", rules: config.SupplierExportSettings{DeliveryMode: config.SupplierDeliveryFree}, want: "Бесплатно"},
		{name: "free above threshold", rules: config.SupplierExportSettings{DeliveryMode: config.SupplierDeliveryFreeFrom, FreeDeliveryFrom: "150,50"}, want: "Бесплатно от 150,50 руб."},
		{name: "paid", rules: config.SupplierExportSettings{DeliveryMode: config.SupplierDeliveryPaid, DeliveryCost: "25"}, want: "Стоимость доставки 25 руб."},
		{name: "manager", rules: config.SupplierExportSettings{DeliveryMode: config.SupplierDeliveryManager}, want: "Стоимость доставки уточняйте у менеджера"},
		{name: "missing amount", rules: config.SupplierExportSettings{DeliveryMode: config.SupplierDeliveryPaid}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := supplierDeliveryCostValue(tc.rules); got != tc.want {
				t.Fatalf("delivery cost = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAppendDimensionUnit(t *testing.T) {
	cases := []struct{ value, unit, want string }{
		{"0,17", config.SupplierDimensionMM, "0,17 мм."},
		{"15 см.", config.SupplierDimensionMeter, "15 метра"},
		{"15 метра", config.SupplierDimensionMeter, "15 метра"},
		{"1.25", config.SupplierDimensionCM, "1.25 см."},
		{"", config.SupplierDimensionMM, ""},
		{"уточнить", config.SupplierDimensionMM, "уточнить"},
		{"item", config.SupplierDimensionMM, "item"},
		{"10", "", "10"},
	}
	for _, tc := range cases {
		if got := appendDimensionUnit(tc.value, tc.unit); got != tc.want {
			t.Errorf("appendDimensionUnit(%q, %q) = %q, want %q", tc.value, tc.unit, got, tc.want)
		}
	}
}

func TestAppendWeightUnit(t *testing.T) {
	cases := []struct{ value, unit, want string }{
		{"500", config.SupplierWeightGram, "500 Гр."},
		{"1,25", config.SupplierWeightKilogram, "1,25 Кг."},
		{"750 г.", config.SupplierWeightKilogram, "750 Кг."},
		{"2 кг.", config.SupplierWeightGram, "2 Гр."},
		{"уточнить", config.SupplierWeightGram, "уточнить"},
		{"500", "", "500"},
	}
	for _, tc := range cases {
		if got := appendWeightUnit(tc.value, tc.unit); got != tc.want {
			t.Errorf("appendWeightUnit(%q, %q) = %q, want %q", tc.value, tc.unit, got, tc.want)
		}
	}
}

func TestSupplierRetailPriceMarkupAndRecommendedFloor(t *testing.T) {
	mapping := map[string]int{"price": 0, "price_wholesale": 1, "price_recommended": 2}
	cases := []struct {
		name  string
		row   []string
		rules config.SupplierExportSettings
		want  string
	}{
		{"wholesale markup replaces file retail", []string{"1500", "1000", "1000"}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, "1200"},
		{"wholesale markup fills empty retail", []string{"", "1000", ""}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, "1200"},
		{"computed retail below recommended takes recommended", []string{"", "1000", "1300"}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, "1300"},
		{"computed retail above recommended is kept", []string{"", "1000", "1000"}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, "1200"},
		{"comma prices keep comma", []string{"", "100,5", ""}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "10"}, "110,55"},
		{"retail mode keeps file retail above recommended", []string{"1500", "1000", "1000"}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupRetail}, "1500"},
		{"retail mode raises retail below recommended", []string{"900", "1000", "1000"}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupRetail}, "1000"},
		{"no wholesale keeps file retail", []string{"900", "", ""}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, "900"},
		{"no source retail and no wholesale stays empty", []string{"", "", ""}, config.SupplierExportSettings{MarkupMode: config.SupplierMarkupWholesale, MarkupPercent: "20"}, ""},
		{"unset mode still checks recommended floor", []string{"800", "", "1000"}, config.SupplierExportSettings{}, "1000"},
		{"unset mode defaults to wholesale markup", []string{"1500", "1000", ""}, config.SupplierExportSettings{MarkupPercent: "20"}, "1200"},
		{"unset mode without percent keeps file retail", []string{"1500", "1000", ""}, config.SupplierExportSettings{}, "1500"},
	}
	for _, tc := range cases {
		if got := supplierRetailPrice(tc.row, mapping, tc.rules); got != tc.want {
			t.Errorf("%s: supplierRetailPrice = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTemplateValuesNormalizeAndApplyToSourceRow(t *testing.T) {
	if got := NormalizeTemplateValues(` {"price_wholesale": " 44,75 ", "name": "", " ": "x"} `); got != `{"price_wholesale":"44,75"}` {
		t.Fatalf("NormalizeTemplateValues = %q", got)
	}
	if got := NormalizeTemplateValues("not json"); got != "" {
		t.Fatalf("invalid JSON should normalize to empty, got %q", got)
	}

	mapping := map[string]int{"price_wholesale": 1, "parentid_name1": 0, "price": 2}
	row := []string{"Обувь", "100", "150"}
	raw := `{"price_wholesale":"120","price":"","parentid_name1":"Другая"}`
	got := applyTemplateValues(row, mapping, raw)
	if got[1] != "120" || got[2] != "150" || got[0] != "Обувь" {
		t.Fatalf("applyTemplateValues = %v; want wholesale replaced, empty and category kept", got)
	}
	if row[1] != "100" {
		t.Fatal("applyTemplateValues must not change the original row")
	}
}

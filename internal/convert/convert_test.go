package convert

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/mapping"
)

// templatePath — путь к эталонному шаблону из корня репозитория.
const templatePath = "../../ТД Комплект выгрузка сайт.xlsx"

// TestConvertTemplateEndToEnd конвертирует сам шаблон (его собственные
// заголовки совпадают с ключами формата) и проверяет, что результат
// структурно идентичен шаблону: шапка, данные, блок пояснений.
func TestConvertTemplateEndToEnd(t *testing.T) {
	if _, err := os.Stat(templatePath); err != nil {
		t.Skipf("шаблон не найден: %v", err)
	}
	f, err := os.Open(templatePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	res, err := Convert(f, mapping.Default())
	if err != nil {
		t.Fatalf("конвертация шаблона: %v", err)
	}
	if res.RowCount != 106 {
		t.Errorf("строк данных %d, ожидалось 106", res.RowCount)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("неожиданные предупреждения: %v", res.Warnings)
	}

	out, err := excelize.OpenReader(bytes.NewReader(res.Buffer.Bytes()))
	if err != nil {
		t.Fatalf("не удалось перечитать результат: %v", err)
	}
	defer out.Close()

	sheets := out.GetSheetList()
	if len(sheets) != 1 || sheets[0] != "data" {
		t.Fatalf("листы результата: %v, ожидался один лист «data»", sheets)
	}
	rows, err := out.GetRows("data")
	if err != nil {
		t.Fatal(err)
	}

	// строка 1 — ключи формата
	wantKeys := []string{
		"parentid_name1", "name", "vendor_code", "brand", "price",
		"price_recommended", "price_wholesale", "warehouse_all", "delivery",
		"barcode", "country", "description_short", "description",
		"prop_warranty", "prop_quantity_min", "prop_length", "prop_width",
		"prop_height", "prop_weight_gross", "prop_unit", "prop_manufacturer",
		"prop_importer", "prop_promo_price", "prop_promo_date_finish",
		"media_img", "media_video",
	}
	if len(rows) == 0 {
		t.Fatal("результат пуст")
	}
	for i, k := range wantKeys {
		if i >= len(rows[0]) || rows[0][i] != k {
			t.Fatalf("ключ %d: %q, ожидалось %q", i+1, cell(rows, 0, i), k)
		}
	}

	// первая строка данных
	if got := cell(rows, 1, 4); got != "213,30" {
		t.Errorf("price первой строки: %q, ожидалось «213,30»", got)
	}
	if got := cell(rows, 1, 2); got != "PRO-094L" {
		t.Errorf("vendor_code первой строки: %q", got)
	}
	// штрихкод должен остаться текстом
	addr, _ := excelize.CoordinatesToCellName(10, 2)
	ct, err := out.GetCellType("data", addr)
	if err != nil {
		t.Fatal(err)
	}
	if ct != excelize.CellTypeSharedString && ct != excelize.CellTypeInlineString {
		t.Errorf("barcode записан как тип %v, ожидался текст", ct)
	}

	// блок пояснений: данные106 строк → пояснения с строки111 (столбцы18 и 20)
	if len(rows) < 111 {
		t.Fatalf("в результате %d строк, блок пояснений не записан", len(rows))
	}
	if got := rows[110][17]; got != "parentid_name1" {
		t.Errorf("пояснения, столбец18, строка111: %q", got)
	}
	if got := rows[110][19]; got != "Название категории" {
		t.Errorf("пояснения, столбец20, строка111: %q", got)
	}
}

// TestConvertSynthetic проверяет правила конвертации на небольшом файле
// с русскими заголовками, числами и пустой строкой-разделителем.
func TestConvertSynthetic(t *testing.T) {
	in := excelize.NewFile()
	mustSet := func(addr string, v any) {
		if err := in.SetCellValue("Sheet1", addr, v); err != nil {
			t.Fatalf("SetCellValue %s: %v", addr, err)
		}
	}
	mustSet("A1", "Категория")
	mustSet("B1", "Наименование")
	mustSet("C1", "Артикул")
	mustSet("D1", "Цена")
	mustSet("E1", "Штрихкод")
	mustSet("F1", "Производитель")
	mustSet("G1", "Дата поставки")

	mustSet("A2", "Инструменты")
	mustSet("B2", "Дрель-шуруповёрт")
	mustSet("C2", "DR-100")
	mustSet("D2", 213.3) // дробное число → «213,3»
	mustSet("E2", 5292578800228)
	mustSet("F2", "Bosch")
	mustSet("G2", "21.03.2027") // текстовая дата → «2027-03-21»

	mustSet("B3", "Молоток")
	mustSet("D3", "99,50") // текст не трогаем
	mustSet("G3", time.Date(2026, time.May, 3, 0, 0, 0, 0, time.UTC)) // ячейка-дата

	// строка4 пустая → стоп; строка5 читаться не должна
	mustSet("B5", "НеДолжноБыть")

	src, err := in.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}

	m := mapping.Default()
	// значение по умолчанию для единицы измерения
	for _, cm := range m.Columns {
		if cm.ID == 20 {
			cm.Default = "шт."
		}
	}

	res, err := Convert(bytes.NewReader(src.Bytes()), m)
	if err != nil {
		t.Fatalf("конвертация: %v", err)
	}
	if res.RowCount != 2 {
		t.Errorf("строк данных %d, ожидалось 2 (строка5 после пустой не читается)", res.RowCount)
	}

	out, err := excelize.OpenReader(bytes.NewReader(res.Buffer.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	rows, err := out.GetRows("data")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) < 3 {
		t.Fatalf("слишком мало строк: %d", len(rows))
	}

	// шапка — ключи
	if cell(rows, 0, 1) != "name" || cell(rows, 0, 4) != "price" {
		t.Errorf("некорректная шапка: %v", rows[0][:6])
	}
	// числа и текст
	if got := cell(rows, 1, 4); got != "213,3" {
		t.Errorf("price: %q, ожидалось «213,3»", got)
	}
	if got := cell(rows, 2, 4); got != "99,50" {
		t.Errorf("price (текст): %q, ожидалось «99,50»", got)
	}
	// штрихкод — текст
	addr, _ := excelize.CoordinatesToCellName(10, 2)
	ct, _ := out.GetCellType("data", addr)
	if ct != excelize.CellTypeSharedString && ct != excelize.CellTypeInlineString {
		t.Errorf("barcode должен быть текстом, тип %v", ct)
	}
	if got := cell(rows, 1, 9); got != "5292578800228" {
		t.Errorf("barcode: %q", got)
	}
	// значение по умолчанию
	if got := cell(rows, 1, 19); got != "шт." {
		t.Errorf("prop_unit (default): %q, ожидалось «шт.»", got)
	}
	if got := cell(rows, 2, 19); got != "шт." {
		t.Errorf("prop_unit (default) во2-й строке: %q", got)
	}
	// даты: текстовая и настоящая ячейка-дата
	if got := cell(rows, 1, 8); got != "2027-03-21" {
		t.Errorf("delivery (текстовая дата): %q, ожидалось «2027-03-21»", got)
	}
	if got := cell(rows, 2, 8); got != "2026-05-03" {
		t.Errorf("delivery (ячейка-дата): %q, ожидалось «2026-05-03»", got)
	}
	// пустая строка4 в результате
	if len(rows) > 3 && len(rows[3]) != 0 {
		t.Errorf("строка4 должна быть пустой, получено: %v", rows[3])
	}
	// блок пояснений: данные2 → строка7
	if len(rows) < 7 {
		t.Fatalf("нет блока пояснений: строк %d", len(rows))
	}
	if got := rows[6][17]; got != "parentid_name1" {
		t.Errorf("пояснения строка7: %q", got)
	}
	// строки5 в результате нет (данные только2) — после пояснений ничего лишнего
	for i, r := range rows {
		for _, v := range r {
			if strings.Contains(v, "НеДолжноБыть") {
				t.Errorf("строка «НеДолжноБыть» попала в результат (строка %d)", i+1)
			}
		}
	}
}

// TestPreview проверяет режим предпросмотра (первые строки в тексте).
func TestPreview(t *testing.T) {
	if _, err := os.Stat(templatePath); err != nil {
		t.Skipf("шаблон не найден: %v", err)
	}
	f, err := os.Open(templatePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	p, err := Preview(f, mapping.Default(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Headers) != 26 {
		t.Errorf("заголовков %d, ожидалось 26", len(p.Headers))
	}
	if len(p.Rows) != 3 {
		t.Errorf("строк предпросмотра %d, ожидалось 3", len(p.Rows))
	}
	if p.RowCount != 106 {
		t.Errorf("RowCount %d, ожидалось 106", p.RowCount)
	}
	if len(p.Warnings) != 0 {
		t.Errorf("неожиданные предупреждения: %v", p.Warnings)
	}
	if p.Rows[0][4] != "213,30" {
		t.Errorf("price в предпросмотре: %q", p.Rows[0][4])
	}
}

// TestParseInfo проверяет разбор шаблона для интерфейса.
func TestParseInfo(t *testing.T) {
	if _, err := os.Stat(templatePath); err != nil {
		t.Skipf("шаблон не найден: %v", err)
	}
	f, err := excelize.OpenFile(templatePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	m := mapping.Default()
	info, err := Parse(f, m)
	if err != nil {
		t.Fatal(err)
	}
	if info.Sheet != "data" {
		t.Errorf("лист %q", info.Sheet)
	}
	if len(info.Headers) != 26 {
		t.Errorf("шапка: %d столбцов", len(info.Headers))
	}
	if info.RowCount != 106 {
		t.Errorf("строк данных %d", info.RowCount)
	}
	if len(info.FirstRows) == 0 || info.FirstRows[0][0] != "parentid_name1" {
		t.Errorf("первые строки разобраны неверно")
	}
	if len(info.Resolution) != 26 {
		t.Errorf("сопоставлений %d", len(info.Resolution))
	}
	for i, r := range info.Resolution {
		if r.SourceIndex != i+1 {
			t.Errorf("сопоставление #%d: %d", r.ID, r.SourceIndex)
		}
	}
}

// TestParseDate проверяет распознавание дат (и отсечение не-дат).
func TestParseDate(t *testing.T) {
	dates := map[string]string{
		"2027-03-21":          "2027-03-21",
		"2027-03-21 00:00:00": "2027-03-21",
		"21.03.2027":          "2027-03-21",
		"3/21/27":             "2027-03-21",
		"5/3/26 0:00":         "2026-05-03",
		"05.03.2026 15:30:00": "2026-03-05 15:30:00", // точечный формат — Д.М.Г
		"2026-05-03T15:30:00": "2026-05-03 15:30:00",
	}
	for in, want := range dates {
		got, ok := parseDate(in)
		if !ok {
			t.Errorf("parseDate(%q): не распознана дата", in)
			continue
		}
		if got != want {
			t.Errorf("parseDate(%q) = %q, ожидалось %q", in, got, want)
		}
	}

	nonDates := []string{
		"213.30", "0,39", "5292578800228", "Набор головок 1/2",
		"10 дней", "1.05", "DR-100", "https://example.com/a.jpg",
		"Назначение: набор ключей. Размеры: 0.39",
	}
	for _, s := range nonDates {
		if got, ok := parseDate(s); ok {
			t.Errorf("parseDate(%q) = %q, но это не дата", s, got)
		}
	}
}

func cell(rows [][]string, r, c int) string {
	if r >= len(rows) || c >= len(rows[r]) {
		return ""
	}
	return rows[r][c]
}

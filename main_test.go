package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestTemplateWorkbookAndRoundTrip(t *testing.T) {
	input, err := os.ReadFile("ТД Комплект выгрузка сайт.xlsx")
	if err != nil { t.Fatal(err) }
	book, err := readXLSX(input)
	if err != nil { t.Fatal(err) }
	if len(book.Rows) < 2 { t.Fatalf("ожидалось не менее двух строк, получено %d", len(book.Rows)) }
	if got := book.Rows[0][0]; got != "parentid_name1" { t.Errorf("A1 = %q", got) }
	if got := book.Rows[0][25]; got != "media_video" { t.Errorf("Z1 = %q", got) }
	if got := len(book.Rows[0]); got != 26 { t.Errorf("число целевых колонок = %d, ожидалось 26", got) }
	if got := book.Rows[1][2]; got != "PRO-094L" { t.Errorf("C2 = %q", got) }
	if got := book.Rows[1][1]; got == "" { t.Error("ожидалось наименование товара в B2") }
	foundNotes := false
	for _, row := range book.Rows { if isSchemaNoteRow(row) { foundNotes = true; break } }
	if !foundNotes { t.Error("не найден справочник-пояснение внизу эталонного листа") }

	want := [][]string{{"name", "barcode", "description"}, {"Ключ", "001234", "Две строки\nв описании & <тест>"}}
	output, err := writeXLSX(want)
	if err != nil { t.Fatal(err) }
	got, err := readXLSX(output)
	if err != nil { t.Fatal(err) }
	if !reflect.DeepEqual(got.Rows, want) { t.Fatalf("round trip: получили %#v, ожидали %#v", got.Rows, want) }
}

func TestConvertMapsFieldsAndSkipsEmptyAndSchemaRows(t *testing.T) {
	app := &App{
		uploads: map[string]Upload{
			"test-token": {
				Book: &Workbook{Rows: [][]string{
					{"Имя товара", "EAN"},
					{"Ключ", "001234"},
					{},
					{"", "vendor_code", "", "Наименование"},
				}},
				Name: "catalog.xlsx",
				Expiry: time.Now().Add(time.Hour),
			},
		},
	}
	mapping := make([]int, len(targetColumns))
	mapping[1] = 1  // name <- source A
	mapping[9] = 2  // barcode <- source B
	requestBody, err := json.Marshal(ConvertRequest{Token: "test-token", HeaderRow: 1, Mapping: mapping})
	if err != nil { t.Fatal(err) }
	req := httptest.NewRequest("POST", "/api/convert", bytes.NewReader(requestBody))
	response := httptest.NewRecorder()
	app.handleConvert(response, req)
	if response.Code != 200 { t.Fatalf("HTTP status = %d: %s", response.Code, response.Body.String()) }
	got, err := readXLSX(response.Body.Bytes())
	if err != nil { t.Fatal(err) }
	if len(got.Rows) != 2 { t.Fatalf("ожидались заголовок и одна товарная строка, получено %d строк", len(got.Rows)) }
	if len(got.Rows[0]) != 26 || got.Rows[0][1] != "name" || got.Rows[0][9] != "barcode" { t.Fatalf("неверные заголовки результата: %#v", got.Rows[0]) }
	if got.Rows[1][1] != "Ключ" || got.Rows[1][9] != "001234" { t.Errorf("неверное сопоставление: %#v", got.Rows[1]) }
}

func TestColumnIndex(t *testing.T) {
	cases := map[string]int{"A1": 1, "Z4": 26, "AA7": 27, "XFD10": 16384}
	for ref, expected := range cases { if got := columnIndex(ref); got != expected { t.Errorf("columnIndex(%q) = %d, ожидалось %d", ref, got, expected) } }
}

func TestValidOrderRejectsDuplicates(t *testing.T) {
	order := make([]int, len(targetColumns))
	for i := range order { order[i] = i+1 }
	if _, err := validOrder(order); err != nil { t.Fatalf("обычный порядок отклонен: %v", err) }
	order[1] = order[0]
	if _, err := validOrder(order); err == nil { t.Error("порядок с дубликатом должен отклоняться") }
}

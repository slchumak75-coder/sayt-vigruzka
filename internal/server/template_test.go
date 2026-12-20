package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

func TestTemplateImportAndSaveEndpoints(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	srv, err := New(cfgPath, config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	handler := srv.Router()

	workbook := excelize.NewFile()
	sheet := workbook.GetSheetName(0)
	for column, value := range []string{"Название категории", "Штрихкод", "Артикул", "Название подкатегории", "Наименование"} {
		cell, _ := excelize.CoordinatesToCellName(column+1, 1)
		if err := workbook.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set header: %v", err)
		}
	}
	for column, value := range []string{"Освещение", "000123", "LAMP-1", "Люстры", "Люстра 1"} {
		cell, _ := excelize.CoordinatesToCellName(column+1, 2)
		if err := workbook.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set data: %v", err)
		}
	}
	workbookPath := filepath.Join(dir, "template.xlsx")
	if err := workbook.SaveAs(workbookPath); err != nil {
		t.Fatalf("save workbook: %v", err)
	}
	if err := workbook.Close(); err != nil {
		t.Fatalf("close workbook: %v", err)
	}
	workbookBytes, err := os.ReadFile(workbookPath)
	if err != nil {
		t.Fatalf("read workbook: %v", err)
	}

	var requestBody bytes.Buffer
	multipartWriter := multipart.NewWriter(&requestBody)
	filePart, err := multipartWriter.CreateFormFile("file", "template.xlsx")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := io.Copy(filePart, bytes.NewReader(workbookBytes)); err != nil {
		t.Fatalf("write upload: %v", err)
	}
	if err := multipartWriter.WriteField("supplier", "Поставщик А"); err != nil {
		t.Fatalf("write supplier field: %v", err)
	}
	if err := multipartWriter.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	importResponse := httptest.NewRecorder()
	importRequest := httptest.NewRequest(http.MethodPost, "/api/template/import", &requestBody)
	importRequest.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	handler.ServeHTTP(importResponse, importRequest)
	if importResponse.Code != http.StatusOK {
		t.Fatalf("template import status = %d, body=%s", importResponse.Code, importResponse.Body.String())
	}
	var imported struct {
		Template supplierTemplate `json:"template"`
	}
	if err := json.Unmarshal(importResponse.Body.Bytes(), &imported); err != nil {
		t.Fatalf("decode import response: %v", err)
	}
	if imported.Template.Supplier != "Поставщик А" || imported.Template.Date != "" || len(imported.Template.Items) != 1 || imported.Template.Items[0] != (templateItem{Category: "Освещение", Subcategory: "Люстры", Barcode: "000123", Article: "LAMP-1", Name: "Люстра 1"}) {
		t.Fatalf("unexpected imported template: %+v", imported.Template)
	}

	savedBytes, err := os.ReadFile(filepath.Join(dir, "supplier-templates.json"))
	if err != nil {
		t.Fatalf("read persisted supplier templates: %v", err)
	}
	var persisted supplierTemplateFile
	if err := json.Unmarshal(savedBytes, &persisted); err != nil {
		t.Fatalf("decode persisted supplier templates: %v", err)
	}
	if len(persisted.Templates) != 1 || persisted.Templates[0].Supplier != "Поставщик А" || persisted.Templates[0].Items[0].Barcode != "000123" || persisted.Templates[0].Items[0].Subcategory != "Люстры" || persisted.Templates[0].Items[0].Name != "Люстра 1" {
		t.Fatalf("unexpected persisted supplier template: %+v", persisted.Templates)
	}

	updated, err := json.Marshal(templateFile{Version: 1, Items: []templateItem{{Category: "Новая категория", Barcode: "000999", Article: "NEW-1"}}})
	if err != nil {
		t.Fatalf("marshal updated template: %v", err)
	}
	updateResponse := httptest.NewRecorder()
	handler.ServeHTTP(updateResponse, httptest.NewRequest(http.MethodPost, "/api/template", bytes.NewReader(updated)))
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("template save status = %d, body=%s", updateResponse.Code, updateResponse.Body.String())
	}

	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, httptest.NewRequest(http.MethodGet, "/api/template", nil))
	if getResponse.Code != http.StatusOK {
		t.Fatalf("template load status = %d, body=%s", getResponse.Code, getResponse.Body.String())
	}
	var loaded struct {
		Items []templateItem `json:"items"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &loaded); err != nil {
		t.Fatalf("decode saved template: %v", err)
	}
	if len(loaded.Items) != 1 || loaded.Items[0] != (templateItem{Category: "Новая категория", Barcode: "000999", Article: "NEW-1"}) {
		t.Fatalf("template endpoint did not return the latest saved items: %+v", loaded.Items)
	}
}

func TestTemplateIsStoredInSelectedOutputDirectory(t *testing.T) {
	dir := t.TempDir()
	outputDirectory := filepath.Join(dir, "Шаблон")
	legacyPath := filepath.Join(dir, "template.json")
	legacyData, err := json.Marshal(templateFile{Version: 1, Items: []templateItem{{Category: "Категория", Barcode: "00123", Article: "ART-1"}}})
	if err != nil {
		t.Fatalf("encode legacy template: %v", err)
	}
	if err := os.WriteFile(legacyPath, legacyData, 0o644); err != nil {
		t.Fatalf("write legacy template: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Settings.OutputDirectory = outputDirectory
	srv, err := New(filepath.Join(dir, "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	items, err := srv.readTemplate()
	if err != nil {
		t.Fatalf("read and migrate template: %v", err)
	}
	if len(items) != 1 || items[0].Barcode != "00123" {
		t.Fatalf("unexpected loaded items: %+v", items)
	}
	selectedPath := filepath.Join(outputDirectory, "template.json")
	if _, err := os.Stat(selectedPath); err != nil {
		t.Fatalf("expected template in selected folder: %v", err)
	}
	selectedWorkbookPath := filepath.Join(outputDirectory, "sayt-vigruzka-template.xlsx")
	workbook, err := excelize.OpenFile(selectedWorkbookPath)
	if err != nil {
		t.Fatalf("open generated Excel template: %v", err)
	}
	sheet := workbook.GetSheetList()[0]
	if value, err := workbook.GetCellValue(sheet, "B2"); err != nil || value != "00123" {
		_ = workbook.Close()
		t.Fatalf("Excel template barcode = %q, err=%v; want 00123", value, err)
	}
	if err := workbook.Close(); err != nil {
		t.Fatalf("close generated Excel template: %v", err)
	}

	beforeSave, err := os.Stat(selectedWorkbookPath)
	if err != nil {
		t.Fatalf("stat Excel template before save: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	updated := []templateItem{{Category: "Обновлено", Barcode: "00999", Article: "ART-2"}}
	if err := srv.saveTemplate(updated); err != nil {
		t.Fatalf("save template to selected folder: %v", err)
	}
	data, err := os.ReadFile(selectedPath)
	if err != nil {
		t.Fatalf("read selected template: %v", err)
	}
	var saved templateFile
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("decode selected template: %v", err)
	}
	if len(saved.Items) != 1 || saved.Items[0] != updated[0] {
		t.Fatalf("unexpected selected template contents: %+v", saved.Items)
	}

	workbook, err = excelize.OpenFile(selectedWorkbookPath)
	if err != nil {
		t.Fatalf("open refreshed Excel template: %v", err)
	}
	sheet = workbook.GetSheetList()[0]
	if value, err := workbook.GetCellValue(sheet, "B2"); err != nil || value != "00999" {
		_ = workbook.Close()
		t.Fatalf("refreshed Excel template barcode = %q, err=%v; want 00999", value, err)
	}
	if err := workbook.Close(); err != nil {
		t.Fatalf("close refreshed Excel template: %v", err)
	}
	afterSave, err := os.Stat(selectedWorkbookPath)
	if err != nil {
		t.Fatalf("stat Excel template after save: %v", err)
	}
	if !afterSave.ModTime().After(beforeSave.ModTime()) {
		t.Fatalf("Excel template modification time = %v, want later than %v", afterSave.ModTime(), beforeSave.ModTime())
	}
}

func TestSavedTemplateWorkbookCanBeImportedAgainWithSharedName(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(filepath.Join(dir, "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	original := supplierTemplate{Supplier: "Поставщик А", Items: []templateItem{
		{Category: "Крепёж", Subcategory: "Бак", Barcode: "001", Article: "ART-1", Name: "Крепёжный для расширительного бака"},
		{Category: "Комплектующие", Subcategory: "Крепление", Barcode: "002", Article: "ART-2", Name: "Крепёжный для расширительного бака"},
	}}
	if err := srv.saveSupplierTemplate(original); err != nil {
		t.Fatalf("save original supplier template: %v", err)
	}
	workbookPath := filepath.Join(dir, supplierTemplateWorkbookName(original.Supplier))
	workbookBytes, err := os.ReadFile(workbookPath)
	if err != nil {
		t.Fatalf("read program-generated template workbook: %v", err)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "supplier-template.xlsx")
	if err != nil {
		t.Fatalf("create template upload: %v", err)
	}
	if _, err := file.Write(workbookBytes); err != nil {
		t.Fatalf("write template upload: %v", err)
	}
	if err := writer.WriteField("supplier", original.Supplier); err != nil {
		t.Fatalf("write supplier field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close template upload: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/template/import", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	srv.Router().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("re-import status = %d, body=%s", response.Code, response.Body.String())
	}
	var imported struct {
		Template supplierTemplate `json:"template"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &imported); err != nil {
		t.Fatalf("decode re-imported template: %v", err)
	}
	if len(imported.Template.Items) != 2 || imported.Template.Items[0].Category != original.Items[0].Category || imported.Template.Items[1].Category != original.Items[1].Category {
		t.Fatalf("re-imported positions = %+v, want both original categories", imported.Template.Items)
	}
}

func TestSupplierTemplatesAPIAcceptsMissingDateAndReturnsSupplierTemplate(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(filepath.Join(dir, "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	handler := srv.Router()

	missingDate, err := json.Marshal(supplierTemplate{Supplier: "Поставщик А", Items: []templateItem{{Barcode: "001"}}})
	if err != nil {
		t.Fatalf("encode invalid template: %v", err)
	}
	invalidResponse := httptest.NewRecorder()
	handler.ServeHTTP(invalidResponse, httptest.NewRequest(http.MethodPost, "/api/templates", bytes.NewReader(missingDate)))
	if invalidResponse.Code != http.StatusOK {
		t.Fatalf("missing date status = %d, body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}

	want := supplierTemplate{Supplier: "Поставщик А", Date: "2026-12-10", Items: []templateItem{{Category: "Категория", Barcode: "001"}}}
	validBody, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("encode valid template: %v", err)
	}
	saveResponse := httptest.NewRecorder()
	handler.ServeHTTP(saveResponse, httptest.NewRequest(http.MethodPost, "/api/templates", bytes.NewReader(validBody)))
	if saveResponse.Code != http.StatusOK {
		t.Fatalf("save template status = %d, body=%s", saveResponse.Code, saveResponse.Body.String())
	}

	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, httptest.NewRequest(http.MethodGet, "/api/templates?supplier=%D0%9F%D0%BE%D1%81%D1%82%D0%B0%D0%B2%D1%89%D0%B8%D0%BA+%D0%90", nil))
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get template status = %d, body=%s", getResponse.Code, getResponse.Body.String())
	}
	var got struct {
		Template supplierTemplate `json:"template"`
	}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode loaded template: %v", err)
	}
	if got.Template.Supplier != want.Supplier || got.Template.Date != want.Date || len(got.Template.Items) != 1 || got.Template.Items[0].Barcode != "001" {
		t.Fatalf("loaded template = %+v, want %+v", got.Template, want)
	}
}

func TestUnconfirmedLegacyAssignmentIsUnassignedAndMustBeReconfirmed(t *testing.T) {
	dir := t.TempDir()
	legacyItems := []templateItem{{Category: "Категория ТД Комплект", Barcode: "001657"}}
	legacyData, err := json.Marshal(templateFile{Version: 1, Items: legacyItems})
	if err != nil {
		t.Fatalf("encode legacy template: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), legacyData, 0o644); err != nil {
		t.Fatalf("write legacy template: %v", err)
	}
	stored := supplierTemplateFile{
		Version:               1,
		Templates:             []supplierTemplate{{Supplier: "БоМакСтрой", Items: legacyItems}},
		LegacyTemplateSupplier: "БоМакСтрой",
	}
	storedData, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("encode old supplier template file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "supplier-templates.json"), storedData, 0o644); err != nil {
		t.Fatalf("write old supplier template file: %v", err)
	}
	srv, err := New(filepath.Join(dir, "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/templates?supplier=%D0%91%D0%BE%D0%9C%D0%B0%D0%BA%D0%A1%D1%82%D1%80%D0%BE%D0%B9", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("template lookup status = %d, body=%s", response.Code, response.Body.String())
	}
	var lookup struct {
		Template                supplierTemplate `json:"template"`
		LegacyTemplateAvailable bool             `json:"legacy_template_available"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &lookup); err != nil {
		t.Fatalf("decode template lookup: %v", err)
	}
	if len(lookup.Template.Items) != 0 || !lookup.LegacyTemplateAvailable {
		t.Fatalf("old unconfirmed template should be unassigned, got %+v", lookup)
	}

	persisted, err := readSupplierTemplateFile(filepath.Join(dir, "supplier-templates.json"))
	if err != nil {
		t.Fatalf("read migrated supplier template file: %v", err)
	}
	if persisted.LegacyTemplateSupplier != "" || len(persisted.Templates) != 0 || persisted.LegacyUnassignedTemplate == nil || len(persisted.LegacyUnassignedTemplate.Items) != 1 {
		t.Fatalf("old assignment was not preserved as unassigned: %+v", persisted)
	}

	requestBody, err := json.Marshal(map[string]string{"supplier": "ТД Комплект"})
	if err != nil {
		t.Fatalf("encode explicit assignment: %v", err)
	}
	response = httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/templates/import-legacy", bytes.NewReader(requestBody)))
	if response.Code != http.StatusOK {
		t.Fatalf("explicit legacy assignment status = %d, body=%s", response.Code, response.Body.String())
	}
	persisted, err = readSupplierTemplateFile(filepath.Join(dir, "supplier-templates.json"))
	if err != nil {
		t.Fatalf("read explicitly assigned template file: %v", err)
	}
	if persisted.LegacyTemplateSupplier != "ТД Комплект" || !persisted.LegacyTemplateConfirmed || persisted.LegacyUnassignedTemplate != nil {
		t.Fatalf("explicit legacy assignment metadata = %+v", persisted)
	}
	bomakTemplate, err := srv.readSupplierTemplate("БоМакСтрой")
	if err != nil {
		t.Fatalf("read БоМакСтрой template after assigning legacy to TD Komplekt: %v", err)
	}
	if len(bomakTemplate.Items) != 0 {
		t.Fatalf("legacy template leaked back to БоМакСтрой: %+v", bomakTemplate)
	}
}

func TestLegacyTemplateCanBeAssignedExplicitlyToSupplier(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"ТД Комплект", "Другой поставщик"}
	srv, err := New(filepath.Join(dir, "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	legacy := templateFile{Version: 1, Items: []templateItem{{Category: "Свет", Barcode: "001", Article: "A-1"}}}
	legacyBytes, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("encode legacy template: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), legacyBytes, 0o644); err != nil {
		t.Fatalf("write legacy template: %v", err)
	}
	handler := srv.Router()

	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, httptest.NewRequest(http.MethodGet, "/api/templates?supplier=%D0%A2%D0%94+%D0%9A%D0%BE%D0%BC%D0%BF%D0%BB%D0%B5%D0%BA%D1%82", nil))
	if getResponse.Code != http.StatusOK || !bytes.Contains(getResponse.Body.Bytes(), []byte(`"legacy_template_available":true`)) {
		t.Fatalf("legacy availability response = %d, %s", getResponse.Code, getResponse.Body.String())
	}

	requestBody, err := json.Marshal(map[string]string{"supplier": "ТД Комплект"})
	if err != nil {
		t.Fatalf("encode migration request: %v", err)
	}
	migrateResponse := httptest.NewRecorder()
	handler.ServeHTTP(migrateResponse, httptest.NewRequest(http.MethodPost, "/api/templates/import-legacy", bytes.NewReader(requestBody)))
	if migrateResponse.Code != http.StatusOK {
		t.Fatalf("legacy import status = %d, body=%s", migrateResponse.Code, migrateResponse.Body.String())
	}
	var migrated struct {
		Template supplierTemplate `json:"template"`
	}
	if err := json.Unmarshal(migrateResponse.Body.Bytes(), &migrated); err != nil {
		t.Fatalf("decode migrated template: %v", err)
	}
	if migrated.Template.Supplier != "ТД Комплект" || len(migrated.Template.Items) != 1 || migrated.Template.Items[0].Barcode != "001" {
		t.Fatalf("unexpected migrated template: %+v", migrated.Template)
	}

	otherResponse := httptest.NewRecorder()
	handler.ServeHTTP(otherResponse, httptest.NewRequest(http.MethodGet, "/api/templates?supplier=%D0%94%D1%80%D1%83%D0%B3%D0%BE%D0%B9+%D0%BF%D0%BE%D1%81%D1%82%D0%B0%D0%B2%D1%89%D0%B8%D0%BA", nil))
	if otherResponse.Code != http.StatusOK || bytes.Contains(otherResponse.Body.Bytes(), []byte(`"legacy_template_available":true`)) {
		t.Fatalf("legacy template was offered again after assignment: %d, %s", otherResponse.Code, otherResponse.Body.String())
	}
}

func TestSupplierTemplateTransferChangesOwnerAndPreservesLegacyMarker(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(filepath.Join(dir, "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	original := supplierTemplate{Supplier: "БоМакСтрой", Date: "2026-12-20", Items: []templateItem{{Category: "Крепёж", Barcode: "001657"}}}
	if err := srv.saveSupplierTemplateWithLegacyMarker(original, true); err != nil {
		t.Fatalf("save source template: %v", err)
	}
	requestBody, err := json.Marshal(map[string]string{"source": "БоМакСтрой", "destination": "ТД Комплект"})
	if err != nil {
		t.Fatalf("encode transfer request: %v", err)
	}
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/templates/transfer", bytes.NewReader(requestBody)))
	if response.Code != http.StatusOK {
		t.Fatalf("transfer status = %d, body=%s", response.Code, response.Body.String())
	}
	from, err := srv.readSupplierTemplate("БоМакСтрой")
	if err != nil {
		t.Fatalf("read source after transfer: %v", err)
	}
	if len(from.Items) != 0 {
		t.Fatalf("source supplier still has template items: %+v", from)
	}
	to, err := srv.readSupplierTemplate("ТД Комплект")
	if err != nil {
		t.Fatalf("read destination after transfer: %v", err)
	}
	if to.Supplier != "ТД Комплект" || to.Date != original.Date || len(to.Items) != 1 || to.Items[0].Barcode != "001657" {
		t.Fatalf("destination template = %+v, want transferred template %+v", to, original)
	}
	persisted, err := readSupplierTemplateFile(filepath.Join(dir, "supplier-templates.json"))
	if err != nil {
		t.Fatalf("read transferred supplier file: %v", err)
	}
	if persisted.LegacyTemplateSupplier != "ТД Комплект" {
		t.Fatalf("legacy template owner = %q, want TD Komplekt", persisted.LegacyTemplateSupplier)
	}
}

func TestLegacyTemplateIsNotAssignedToArbitrarySupplier(t *testing.T) {
	dir := t.TempDir()
	legacyItems := []templateItem{{Category: "Категория ТД Комплект", Barcode: "001657"}}
	legacyData, err := json.Marshal(templateFile{Version: 1, Items: legacyItems})
	if err != nil {
		t.Fatalf("encode legacy template: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), legacyData, 0o644); err != nil {
		t.Fatalf("write legacy template: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"БоМакСтрой", "ТД Комплект"}
	cfg.SelectedSupplier = "БоМакСтрой"
	srv, err := New(filepath.Join(dir, "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	got, err := srv.readSupplierTemplate("БоМакСтрой")
	if err != nil {
		t.Fatalf("read supplier template: %v", err)
	}
	if got.Supplier != "БоМакСтрой" || len(got.Items) != 0 {
		t.Fatalf("legacy template was incorrectly assigned to БоМакСтрой: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "template.json")); err != nil {
		t.Fatalf("legacy template should be preserved for manual import: %v", err)
	}
}

func TestLegacyTemplateRequiresExplicitAssignmentEvenWithOneSupplier(t *testing.T) {
	dir := t.TempDir()
	legacyItems := []templateItem{{Category: "Категория ТД Комплект", Barcode: "001"}}
	legacyData, err := json.Marshal(templateFile{Version: 1, Items: legacyItems})
	if err != nil {
		t.Fatalf("encode legacy template: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "template.json"), legacyData, 0o644); err != nil {
		t.Fatalf("write legacy template: %v", err)
	}
	cfg := config.DefaultConfig()
	cfg.Suppliers = []string{"БоМакСтрой"}
	srv, err := New(filepath.Join(dir, "config.json"), cfg, "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	got, err := srv.readSupplierTemplate("БоМакСтрой")
	if err != nil {
		t.Fatalf("read supplier template: %v", err)
	}
	if got.Supplier != "БоМакСтрой" || len(got.Items) != 0 {
		t.Fatalf("legacy TD Komplekt template was assigned to sole supplier БоМакСтрой: %+v", got)
	}
	response := httptest.NewRecorder()
	srv.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/templates?supplier=%D0%91%D0%BE%D0%9C%D0%B0%D0%BA%D0%A1%D1%82%D1%80%D0%BE%D0%B9", nil))
	if response.Code != http.StatusOK || !bytes.Contains(response.Body.Bytes(), []byte(`"legacy_template_available":true`)) {
		t.Fatalf("legacy template should remain available for explicit assignment: %d, %s", response.Code, response.Body.String())
	}
}

func TestSupplierTemplatesAreIndependent(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(filepath.Join(dir, "config.json"), config.DefaultConfig(), "test")
	if err != nil {
		t.Fatalf("create server: %v", err)
	}

	templates := []supplierTemplate{
		{Supplier: "Поставщик А", Date: "2026-12-01", Items: []templateItem{{Category: "Категория А", Barcode: "001"}}},
		{Supplier: "Поставщик Б", Date: "2026-12-02", Items: []templateItem{{Category: "Категория Б", Barcode: "002"}}},
	}
	for _, template := range templates {
		if err := srv.saveSupplierTemplate(template); err != nil {
			t.Fatalf("save template for %s: %v", template.Supplier, err)
		}
	}
	for _, want := range templates {
		got, err := srv.readSupplierTemplate(want.Supplier)
		if err != nil {
			t.Fatalf("read template for %s: %v", want.Supplier, err)
		}
		if got.Supplier != want.Supplier || got.Date != want.Date || len(got.Items) != 1 || got.Items[0].Category != want.Items[0].Category {
			t.Errorf("readSupplierTemplate(%q) = %+v, want %+v", want.Supplier, got, want)
		}
	}
}

func TestNormalizeTemplateRetainsUniqueIdentifiersWithSharedArticle(t *testing.T) {
	items, err := normalizeTemplateItems([]templateItem{
		{Category: "Категория", Subcategory: "Подкатегория", Barcode: "001", Article: "ART-1"},
		{Category: "Категория", Subcategory: "Подкатегория", Barcode: "002", Article: "ART-1"},
	})
	if err != nil {
		t.Fatalf("normalize repeated article: %v", err)
	}
	if len(items) != 2 || items[0].Barcode != "001" || items[1].Barcode != "002" {
		t.Fatalf("normalized items = %+v, want both unique barcodes", items)
	}
}

func TestNormalizeTemplateAllowsSharedNamesAcrossCategories(t *testing.T) {
	items, err := normalizeTemplateItems([]templateItem{
		{Category: "Категория 1", Barcode: "001", Article: "ART-1", Name: "Крепёжный для расширительного бака"},
		{Category: "Категория 2", Barcode: "002", Article: "ART-2", Name: "Крепёжный для расширительного бака"},
	})
	if err != nil {
		t.Fatalf("normalize shared product names: %v", err)
	}
	if len(items) != 2 || items[0].Barcode != "001" || items[1].Barcode != "002" {
		t.Fatalf("normalized items = %+v, want both uniquely identified positions", items)
	}
}

func TestNormalizeTemplateRejectsConflictingBarcodes(t *testing.T) {
	_, err := normalizeTemplateItems([]templateItem{
		{Category: "Категория 1", Barcode: "123", Article: "A"},
		{Category: "Категория 2", Barcode: "123", Article: "A"},
	})
	if err == nil {
		t.Fatal("expected conflicting duplicate barcode to be rejected")
	}
}

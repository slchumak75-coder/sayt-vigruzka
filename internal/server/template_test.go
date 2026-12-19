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
	for column, value := range []string{"Название категории", "Штрихкод", "Артикул"} {
		cell, _ := excelize.CoordinatesToCellName(column+1, 1)
		if err := workbook.SetCellStr(sheet, cell, value); err != nil {
			t.Fatalf("set header: %v", err)
		}
	}
	for column, value := range []string{"Освещение", "000123", "LAMP-1"} {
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
		Items []templateItem `json:"items"`
	}
	if err := json.Unmarshal(importResponse.Body.Bytes(), &imported); err != nil {
		t.Fatalf("decode import response: %v", err)
	}
	if len(imported.Items) != 1 || imported.Items[0] != (templateItem{Category: "Освещение", Barcode: "000123", Article: "LAMP-1"}) {
		t.Fatalf("unexpected imported template: %+v", imported.Items)
	}

	savedBytes, err := os.ReadFile(filepath.Join(dir, "template.json"))
	if err != nil {
		t.Fatalf("read persisted template: %v", err)
	}
	var persisted templateFile
	if err := json.Unmarshal(savedBytes, &persisted); err != nil {
		t.Fatalf("decode persisted template: %v", err)
	}
	if len(persisted.Items) != 1 || persisted.Items[0].Barcode != "000123" {
		t.Fatalf("unexpected persisted template: %+v", persisted.Items)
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

func TestNormalizeTemplateRejectsConflictingBarcodes(t *testing.T) {
	_, err := normalizeTemplateItems([]templateItem{
		{Category: "Категория 1", Barcode: "123", Article: "A"},
		{Category: "Категория 2", Barcode: "123", Article: "A"},
	})
	if err == nil {
		t.Fatal("expected conflicting duplicate barcode to be rejected")
	}
}

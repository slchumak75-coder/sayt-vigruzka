package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/converter"
	"github.com/xuri/excelize/v2"
)

type templateItem struct {
	Category string `json:"category"`
	Barcode  string `json:"barcode"`
	Article  string `json:"article"`
}

type templateFile struct {
	Version int            `json:"version"`
	Items   []templateItem `json:"items"`
}

func (s *Server) templatePaths() (string, string) {
	legacyPath := filepath.Join(filepath.Dir(s.cfgPath), "template.json")
	s.mu.Lock()
	outputDirectory := strings.TrimSpace(s.cfg.Settings.OutputDirectory)
	s.mu.Unlock()
	if outputDirectory == "" {
		return legacyPath, legacyPath
	}
	cleanDirectory := filepath.Clean(outputDirectory)
	if absoluteDirectory, err := filepath.Abs(cleanDirectory); err == nil {
		cleanDirectory = absoluteDirectory
	}
	return filepath.Join(cleanDirectory, "template.json"), legacyPath
}

func (s *Server) readTemplate() ([]templateItem, error) {
	s.templateMu.Lock()
	defer s.templateMu.Unlock()

	path, legacyPath := s.templatePaths()
	data, err := os.ReadFile(path)
	migrateLegacy := false
	if errors.Is(err, os.ErrNotExist) && path != legacyPath {
		data, err = os.ReadFile(legacyPath)
		migrateLegacy = err == nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return []templateItem{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read template: %w", err)
	}
	var saved templateFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("parse template: %w", err)
	}
	items, err := normalizeTemplateItems(saved.Items)
	if err != nil {
		return nil, err
	}
	if migrateLegacy {
		if err := writeTemplateFile(path, items); err != nil {
			return nil, fmt.Errorf("copy template to selected save folder: %w", err)
		}
	} else {
		workbookPath := templateWorkbookPath(path)
		if _, err := os.Stat(workbookPath); errors.Is(err, os.ErrNotExist) {
			if err := writeTemplateWorkbook(workbookPath, items); err != nil {
				return nil, fmt.Errorf("create Excel copy of template: %w", err)
			}
		} else if err != nil {
			return nil, fmt.Errorf("check Excel copy of template: %w", err)
		}
	}
	return items, nil
}

func (s *Server) saveTemplate(items []templateItem) error {
	s.templateMu.Lock()
	defer s.templateMu.Unlock()

	items, err := normalizeTemplateItems(items)
	if err != nil {
		return err
	}
	path, _ := s.templatePaths()
	return writeTemplateFile(path, items)
}

func writeTemplateFile(path string, items []templateItem) error {
	data, err := json.Marshal(templateFile{Version: 1, Items: items})
	if err != nil {
		return fmt.Errorf("encode template: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}
	tmp := path + "." + randomID() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write template: %w", err)
	}
	if err := replaceTemplateFile(tmp, path); err != nil {
		return fmt.Errorf("replace template: %w", err)
	}
	if err := writeTemplateWorkbook(templateWorkbookPath(path), items); err != nil {
		return fmt.Errorf("write Excel template: %w", err)
	}
	return nil
}

func templateWorkbookPath(jsonPath string) string {
	return filepath.Join(filepath.Dir(jsonPath), "sayt-vigruzka-template.xlsx")
}

func writeTemplateWorkbook(path string, items []templateItem) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}

	workbook := excelize.NewFile()
	sheet := workbook.GetSheetList()[0]
	headers := []string{"Название категории", "Штрихкод", "Артикул"}
	for col, value := range headers {
		cell, err := excelize.CoordinatesToCellName(col+1, 1)
		if err != nil {
			_ = workbook.Close()
			return fmt.Errorf("locate Excel template header cell: %w", err)
		}
		if err := workbook.SetCellStr(sheet, cell, value); err != nil {
			_ = workbook.Close()
			return fmt.Errorf("write Excel template header: %w", err)
		}
	}
	for row, item := range items {
		values := []string{item.Category, item.Barcode, item.Article}
		for col, value := range values {
			cell, err := excelize.CoordinatesToCellName(col+1, row+2)
			if err != nil {
				_ = workbook.Close()
				return fmt.Errorf("locate Excel template cell: %w", err)
			}
			if err := workbook.SetCellStr(sheet, cell, value); err != nil {
				_ = workbook.Close()
				return fmt.Errorf("write Excel template cell: %w", err)
			}
		}
	}

	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + "." + randomID() + ".tmp.xlsx"
	if err := workbook.SaveAs(tmp); err != nil {
		_ = workbook.Close()
		return fmt.Errorf("save Excel template: %w", err)
	}
	if err := workbook.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("close Excel template: %w", err)
	}
	if err := replaceTemplateFile(tmp, path); err != nil {
		return fmt.Errorf("replace Excel template: %w", err)
	}
	return nil
}

func replaceTemplateFile(tmp, path string) error {
	if err := os.Rename(tmp, path); err != nil {
		// Windows does not replace an existing file with Rename.
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			_ = os.Remove(tmp)
			return err
		}
		if retryErr := os.Rename(tmp, path); retryErr != nil {
			_ = os.Remove(tmp)
			return retryErr
		}
	}
	return nil
}

func normalizeTemplateItems(items []templateItem) ([]templateItem, error) {
	out := make([]templateItem, 0, len(items))
	byBarcode := make(map[string]templateItem, len(items))
	for _, item := range items {
		item.Category = strings.TrimSpace(item.Category)
		item.Barcode = strings.TrimSpace(item.Barcode)
		item.Article = strings.TrimSpace(item.Article)
		if item.Barcode == "" {
			continue
		}
		if previous, exists := byBarcode[item.Barcode]; exists {
			if previous.Category != item.Category || previous.Article != item.Article {
				return nil, fmt.Errorf("штрихкод %q встречается в шаблоне с разными значениями", item.Barcode)
			}
			continue
		}
		byBarcode[item.Barcode] = item
		out = append(out, item)
	}
	return out, nil
}

func (s *Server) handleTemplate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := s.readTemplate()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
		var payload templateFile
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный шаблон: " + err.Error()})
			return
		}
		items, err := normalizeTemplateItems(payload.Items)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := s.saveTemplate(items); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить шаблон: " + err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleTemplateImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать файл шаблона: " + err.Error()})
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Файл шаблона не выбран"})
		return
	}
	defer file.Close()

	filename := filepath.Base(header.Filename)
	if !strings.HasSuffix(strings.ToLower(filename), ".xlsx") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Шаблон должен быть в формате .xlsx"})
		return
	}

	path := filepath.Join(s.workDir, "template_import_"+randomID()+"_"+sanitizeName(filename))
	if err := saveUploadedFile(file, path); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить файл шаблона: " + err.Error()})
		return
	}
	defer os.Remove(path)

	result, err := converter.Inspect(path, config.DefaultConfig(), 1, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать шаблон: " + err.Error()})
		return
	}
	mapping := make(map[string]int, len(result.Mapping))
	for _, item := range result.Mapping {
		mapping[item.TargetKey] = item.SourceIndex
	}
	required := []struct {
		key   string
		label string
	}{
		{key: "parentid_name1", label: "Название категории"},
		{key: "barcode", label: "Штрихкод"},
		{key: "vendor_code", label: "Артикул"},
	}
	for _, column := range required {
		index, ok := mapping[column.key]
		if !ok || index < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "В шаблоне не найден столбец «" + column.label + "»"})
			return
		}
	}

	items := make([]templateItem, 0, result.Source.TotalRows)
	for _, row := range result.Source.PreviewRows {
		barcode := cellValue(row, mapping["barcode"])
		if strings.TrimSpace(barcode) == "" {
			continue
		}
		items = append(items, templateItem{
			Category: cellValue(row, mapping["parentid_name1"]),
			Barcode:  barcode,
			Article:  cellValue(row, mapping["vendor_code"]),
		})
	}
	items, err = normalizeTemplateItems(items)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный шаблон: " + err.Error()})
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "В шаблоне нет строк со штрихкодом"})
		return
	}
	if err := s.saveTemplate(items); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить шаблон: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items})
}

func cellValue(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return row[index]
}

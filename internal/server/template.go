package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/slchumak75-coder/sayt-vigruzka/internal/converter"
	"github.com/xuri/excelize/v2"
)

type templateItem struct {
	Category    string `json:"category"`
	Subcategory string `json:"subcategory,omitempty"`
	Barcode     string `json:"barcode,omitempty"`
	Article     string `json:"article,omitempty"`
	Name        string `json:"name,omitempty"`
	// Values holds the remembered template-column values as a JSON object (see converter.NormalizeTemplateValues).
	Values string `json:"values,omitempty"`
}

type supplierTemplate struct {
	Supplier string         `json:"supplier"`
	Date     string         `json:"date"`
	Items    []templateItem `json:"items"`
}

type supplierTemplateFile struct {
	Version                  int                `json:"version"`
	Templates                []supplierTemplate `json:"templates"`
	LegacyTemplateSupplier   string             `json:"legacy_template_supplier,omitempty"`
	LegacyTemplateConfirmed  bool               `json:"legacy_template_confirmed,omitempty"`
	LegacyUnassignedTemplate *supplierTemplate  `json:"legacy_unassigned_template,omitempty"`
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

func (s *Server) supplierTemplatesPath() string {
	path, _ := s.templatePaths()
	return filepath.Join(filepath.Dir(path), "supplier-templates.json")
}

func supplierTemplateWorkbookName(supplier string) string {
	hash := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(supplier))))
	return "supplier-template-" + hex.EncodeToString(hash[:8]) + ".xlsx"
}

func readSupplierTemplateFile(path string) (supplierTemplateFile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return supplierTemplateFile{Version: 1, Templates: []supplierTemplate{}}, nil
	}
	if err != nil {
		return supplierTemplateFile{}, fmt.Errorf("read supplier templates: %w", err)
	}
	var saved supplierTemplateFile
	if err := json.Unmarshal(data, &saved); err != nil {
		return supplierTemplateFile{}, fmt.Errorf("parse supplier templates: %w", err)
	}
	if saved.Templates == nil {
		saved.Templates = []supplierTemplate{}
	}
	for i := range saved.Templates {
		items, err := normalizeTemplateItems(saved.Templates[i].Items)
		if err != nil {
			return supplierTemplateFile{}, err
		}
		saved.Templates[i].Items = items
		saved.Templates[i].Supplier = strings.TrimSpace(saved.Templates[i].Supplier)
		saved.Templates[i].Date = strings.TrimSpace(saved.Templates[i].Date)
	}
	if saved.LegacyUnassignedTemplate != nil {
		items, err := normalizeTemplateItems(saved.LegacyUnassignedTemplate.Items)
		if err != nil {
			return supplierTemplateFile{}, err
		}
		saved.LegacyUnassignedTemplate.Items = items
		saved.LegacyUnassignedTemplate.Date = strings.TrimSpace(saved.LegacyUnassignedTemplate.Date)
	}
	return saved, nil
}

func (s *Server) readSupplierTemplate(supplier string) (supplierTemplate, error) {
	supplier = strings.TrimSpace(supplier)
	if supplier == "" {
		return supplierTemplate{}, nil
	}
	s.templateMu.Lock()
	defer s.templateMu.Unlock()
	path := s.supplierTemplatesPath()
	saved, err := readSupplierTemplateFile(path)
	if err != nil {
		return supplierTemplate{}, err
	}
	if strings.TrimSpace(saved.LegacyTemplateSupplier) != "" && !saved.LegacyTemplateConfirmed {
		owner := strings.TrimSpace(saved.LegacyTemplateSupplier)
		remaining := make([]supplierTemplate, 0, len(saved.Templates))
		for _, item := range saved.Templates {
			if strings.EqualFold(item.Supplier, owner) {
				if saved.LegacyUnassignedTemplate == nil && len(item.Items) > 0 {
					unassigned := item
					unassigned.Supplier = ""
					saved.LegacyUnassignedTemplate = &unassigned
				}
				continue
			}
			remaining = append(remaining, item)
		}
		saved.Templates = remaining
		saved.LegacyTemplateSupplier = ""
		saved.LegacyTemplateConfirmed = false
		if err := writeSupplierTemplateFile(path, saved); err != nil {
			return supplierTemplate{}, fmt.Errorf("unassign unconfirmed legacy template: %w", err)
		}
	}
	for _, item := range saved.Templates {
		if strings.EqualFold(item.Supplier, supplier) {
			return item, nil
		}
	}
	return supplierTemplate{Supplier: supplier, Items: []templateItem{}}, nil
}

func writeSupplierTemplateFile(path string, saved supplierTemplateFile) error {
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return fmt.Errorf("encode supplier templates: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}
	tmp := path + "." + randomID() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write supplier templates: %w", err)
	}
	if err := replaceTemplateFile(tmp, path); err != nil {
		return fmt.Errorf("replace supplier templates: %w", err)
	}
	return nil
}

func (s *Server) readLegacyTemplateItems() ([]templateItem, bool, error) {
	s.templateMu.Lock()
	defer s.templateMu.Unlock()

	saved, err := readSupplierTemplateFile(s.supplierTemplatesPath())
	if err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(saved.LegacyTemplateSupplier) != "" {
		return nil, false, nil
	}
	if saved.LegacyUnassignedTemplate != nil && len(saved.LegacyUnassignedTemplate.Items) > 0 {
		return append([]templateItem(nil), saved.LegacyUnassignedTemplate.Items...), true, nil
	}
	path, legacyPath := s.templatePaths()
	candidates := []string{path}
	if legacyPath != path {
		candidates = append(candidates, legacyPath)
	}
	for _, candidate := range candidates {
		data, readErr := os.ReadFile(candidate)
		if errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return nil, false, fmt.Errorf("read legacy template: %w", readErr)
		}
		var legacy templateFile
		if err := json.Unmarshal(data, &legacy); err != nil {
			return nil, false, fmt.Errorf("parse legacy template: %w", err)
		}
		items, err := normalizeTemplateItems(legacy.Items)
		if err != nil {
			return nil, false, err
		}
		if len(items) > 0 {
			return items, true, nil
		}
	}
	return nil, false, nil
}

func (s *Server) saveSupplierTemplate(template supplierTemplate) error {
	return s.saveSupplierTemplateWithLegacyMarker(template, false)
}

func (s *Server) saveSupplierTemplateWithLegacyMarker(template supplierTemplate, importedLegacy bool) error {
	template.Supplier = strings.TrimSpace(template.Supplier)
	template.Date = strings.TrimSpace(template.Date)
	if template.Supplier == "" {
		return errors.New("не указано название поставщика для шаблона")
	}
	if template.Date != "" {
		if _, err := time.Parse("2006-01-02", template.Date); err != nil {
			return errors.New("дата шаблона должна быть указана в формате ГГГГ-ММ-ДД")
		}
	}
	items, err := normalizeTemplateItems(template.Items)
	if err != nil {
		return err
	}
	template.Items = items

	s.templateMu.Lock()
	defer s.templateMu.Unlock()
	path := s.supplierTemplatesPath()
	saved, err := readSupplierTemplateFile(path)
	if err != nil {
		return err
	}
	replaced := false
	for i := range saved.Templates {
		if strings.EqualFold(saved.Templates[i].Supplier, template.Supplier) {
			saved.Templates[i] = template
			replaced = true
			break
		}
	}
	if !replaced {
		saved.Templates = append(saved.Templates, template)
	}
	if importedLegacy {
		saved.LegacyTemplateSupplier = template.Supplier
		saved.LegacyTemplateConfirmed = true
		saved.LegacyUnassignedTemplate = nil
	} else if strings.EqualFold(saved.LegacyTemplateSupplier, template.Supplier) {
		saved.LegacyTemplateSupplier = ""
		saved.LegacyTemplateConfirmed = false
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return fmt.Errorf("encode supplier templates: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create template directory: %w", err)
	}
	tmp := path + "." + randomID() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write supplier templates: %w", err)
	}
	if err := replaceTemplateFile(tmp, path); err != nil {
		return fmt.Errorf("replace supplier templates: %w", err)
	}
	workbookPath := filepath.Join(filepath.Dir(path), supplierTemplateWorkbookName(template.Supplier))
	if err := writeTemplateWorkbook(workbookPath, template.Items); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return errors.New("шаблон сохранён в программе, но Excel-копия не обновлена: файл открыт в Excel или другой программе. Закройте его и сохраните шаблон ещё раз")
		}
		return fmt.Errorf("write supplier Excel template: %w", err)
	}
	return nil
}

func (s *Server) transferSupplierTemplate(source, destination string) (supplierTemplate, error) {
	source = strings.TrimSpace(source)
	destination = strings.TrimSpace(destination)
	if source == "" || destination == "" || strings.EqualFold(source, destination) {
		return supplierTemplate{}, errors.New("выберите другого поставщика для переноса шаблона")
	}

	s.templateMu.Lock()
	defer s.templateMu.Unlock()
	path := s.supplierTemplatesPath()
	saved, err := readSupplierTemplateFile(path)
	if err != nil {
		return supplierTemplate{}, err
	}
	sourceIndex := -1
	for i := range saved.Templates {
		if strings.EqualFold(saved.Templates[i].Supplier, destination) {
			return supplierTemplate{}, fmt.Errorf("у поставщика «%s» уже есть шаблон", destination)
		}
		if strings.EqualFold(saved.Templates[i].Supplier, source) {
			sourceIndex = i
		}
	}
	if sourceIndex < 0 || len(saved.Templates[sourceIndex].Items) == 0 {
		return supplierTemplate{}, fmt.Errorf("у поставщика «%s» нет шаблона для переноса", source)
	}

	template := saved.Templates[sourceIndex]
	template.Supplier = destination
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return supplierTemplate{}, fmt.Errorf("create template directory: %w", err)
	}
	workbookPath := filepath.Join(filepath.Dir(path), supplierTemplateWorkbookName(destination))
	if err := writeTemplateWorkbook(workbookPath, template.Items); err != nil {
		return supplierTemplate{}, fmt.Errorf("write Excel template for new supplier: %w", err)
	}
	saved.Templates = append(saved.Templates[:sourceIndex], saved.Templates[sourceIndex+1:]...)
	saved.Templates = append(saved.Templates, template)
	if strings.EqualFold(saved.LegacyTemplateSupplier, source) {
		saved.LegacyTemplateSupplier = destination
	}
	data, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return supplierTemplate{}, fmt.Errorf("encode supplier templates: %w", err)
	}
	data = append(data, '\n')
	tmp := path + "." + randomID() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return supplierTemplate{}, fmt.Errorf("write supplier templates: %w", err)
	}
	if err := replaceTemplateFile(tmp, path); err != nil {
		return supplierTemplate{}, fmt.Errorf("replace supplier templates: %w", err)
	}
	return template, nil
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
	headers := []string{"Название категории", "Штрихкод", "Артикул", "Название подкатегории", "Наименование"}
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
		values := []string{item.Category, item.Barcode, item.Article, item.Subcategory, item.Name}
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
	seen := make(map[string]templateItem, len(items)*3)
	for _, item := range items {
		item.Category = strings.TrimSpace(item.Category)
		item.Subcategory = strings.TrimSpace(item.Subcategory)
		item.Barcode = strings.TrimSpace(item.Barcode)
		item.Article = strings.TrimSpace(item.Article)
		item.Name = strings.TrimSpace(item.Name)
		item.Values = converter.NormalizeTemplateValues(item.Values)
		keys := templateItemKeys(item)
		if len(keys) == 0 {
			continue
		}
		duplicate := false
		newIdentifier := false
		conflictingIdentifier := false
		for _, key := range keys {
			if previous, exists := seen[key]; exists {
				duplicate = true
				if previous.Category != item.Category || previous.Subcategory != item.Subcategory {
					if strings.HasPrefix(key, "barcode:") {
						return nil, fmt.Errorf("штрихкод %q встречается в шаблоне с разными категориями", strings.TrimPrefix(key, "barcode:"))
					}
					// Articles and names are not guaranteed to be unique. Keep both
					// rows, but do not use this conflicting identifier for matching.
					conflictingIdentifier = true
				}
			} else {
				newIdentifier = true
			}
		}
		if duplicate && !newIdentifier && !conflictingIdentifier {
			continue
		}
		for _, key := range keys {
			if _, exists := seen[key]; !exists {
				seen[key] = item
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func templateItemKeys(item templateItem) []string {
	keys := make([]string, 0, 3)
	if item.Barcode != "" {
		keys = append(keys, "barcode:"+strings.ToLower(item.Barcode))
	}
	if item.Article != "" {
		keys = append(keys, templateIdentifierKey("article", item.Article))
	}
	if item.Name != "" {
		keys = append(keys, templateIdentifierKey("name", item.Name))
	}
	return keys
}

func templateIdentifierKey(kind, value string) string {
	value = strings.TrimSpace(value)
	if kind != "barcode" {
		value = strings.ReplaceAll(value, "ё", "е")
		value = strings.ReplaceAll(value, "Ё", "Е")
		value = strings.Join(strings.Fields(value), " ")
	}
	return kind + ":" + strings.ToLower(value)
}

func (s *Server) handleSupplierTemplates(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		supplier := strings.TrimSpace(r.URL.Query().Get("supplier"))
		if supplier == "" {
			s.mu.Lock()
			supplier = strings.TrimSpace(s.cfg.SelectedSupplier)
			s.mu.Unlock()
		}
		template, err := s.readSupplierTemplate(supplier)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		legacyAvailable := false
		if len(template.Items) == 0 {
			_, legacyAvailable, err = s.readLegacyTemplateItems()
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"template": template, "legacy_template_available": legacyAvailable})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
		var template supplierTemplate
		if err := json.NewDecoder(r.Body).Decode(&template); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный шаблон: " + err.Error()})
			return
		}
		template.Supplier = strings.TrimSpace(template.Supplier)
		template.Date = strings.TrimSpace(template.Date)
		if template.Date != "" {
			if _, err := time.Parse("2006-01-02", template.Date); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Дата шаблона должна быть указана в формате ГГГГ-ММ-ДД"})
				return
			}
		}
		items, err := normalizeTemplateItems(template.Items)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		template.Items = items
		if err := s.saveSupplierTemplate(template); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": template})
	default:
		methodNotAllowed(w)
	}
}

func (s *Server) handleLegacyTemplateImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request struct {
		Supplier string `json:"supplier"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать поставщика: " + err.Error()})
		return
	}
	request.Supplier = strings.TrimSpace(request.Supplier)
	if request.Supplier == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Выберите поставщика для старого шаблона"})
		return
	}
	items, available, err := s.readLegacyTemplateItems()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if !available {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "Старый шаблон не найден или уже перенесён"})
		return
	}
	template := supplierTemplate{Supplier: request.Supplier, Items: items}
	if err := s.saveSupplierTemplateWithLegacyMarker(template, true); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось перенести старый шаблон: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": template})
}

func (s *Server) handleSupplierTemplateTransfer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request struct {
		Source      string `json:"source"`
		Destination string `json:"destination"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Не удалось прочитать поставщиков: " + err.Error()})
		return
	}
	template, err := s.transferSupplierTemplate(request.Source, request.Destination)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": template})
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
	columnIndex := func(key string) int {
		index, ok := mapping[key]
		if !ok || index < 0 {
			return -1
		}
		return index
	}
	if columnIndex("barcode") < 0 && columnIndex("vendor_code") < 0 && columnIndex("name") < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "В шаблоне должен быть хотя бы один идентификатор: штрихкод, артикул или наименование"})
		return
	}
	supplier := strings.TrimSpace(r.FormValue("supplier"))
	date := strings.TrimSpace(r.FormValue("date"))
	if supplier == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Перед импортом выберите поставщика"})
		return
	}
	if date != "" {
		if _, err := time.Parse("2006-01-02", date); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Дата шаблона указана в неверном формате"})
			return
		}
	}

	items := make([]templateItem, 0, result.Source.TotalRows)
	for _, row := range result.Source.PreviewRows {
		item := templateItem{
			Category:    cellValue(row, columnIndex("parentid_name1")),
			Subcategory: cellValue(row, columnIndex("parentid_name2")),
			Barcode:     cellValue(row, columnIndex("barcode")),
			Article:     cellValue(row, columnIndex("vendor_code")),
			Name:        cellValue(row, columnIndex("name")),
		}
		if strings.TrimSpace(item.Category+item.Subcategory+item.Barcode+item.Article+item.Name) == "" {
			continue
		}
		items = append(items, item)
	}
	items, err = normalizeTemplateItems(items)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Некорректный шаблон: " + err.Error()})
		return
	}
	// An empty template (headers only) is allowed: it clears the supplier's stored template.
	template := supplierTemplate{Supplier: supplier, Date: date, Items: items}
	if err := s.saveSupplierTemplate(template); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Не удалось сохранить шаблон: " + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": template})
}

func cellValue(row []string, index int) string {
	if index < 0 || index >= len(row) {
		return ""
	}
	return row[index]
}

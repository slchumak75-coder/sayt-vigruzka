package converter

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/slchumak75-coder/sayt-vigruzka/internal/config"
	"github.com/xuri/excelize/v2"
)

// SourceColumn describes one column found in the source file.
type SourceColumn struct {
	Index  int    `json:"index"`  // 0-based index in the source sheet
	Letter string `json:"letter"` // Excel column letter (A, B, ...)
	Header string `json:"header"` // Raw header value
}

// SourceInfo is the result of inspecting a source file.
type SourceInfo struct {
	FileName          string         `json:"file_name"`
	SheetName         string         `json:"sheet_name"`
	Sheets            []string       `json:"sheets"`
	HeaderRow         int            `json:"header_row"`
	Columns           []SourceColumn `json:"columns"`
	TotalRows         int            `json:"total_rows"`          // non-empty data rows, excluding the header
	PreviewRows       [][]string     `json:"preview_rows"`        // all non-empty data rows for the main table
	PreviewRowNumbers []int          `json:"preview_row_numbers"` // original 1-based worksheet row numbers
}

// Mapping describes how one target column is mapped.
type Mapping struct {
	TargetKey     string `json:"target_key"`
	TargetName    string `json:"target_name"`
	TargetOrder   int    `json:"target_order"`
	Enabled       bool   `json:"enabled"`
	SourceIndex   int    `json:"source_index"` // -1 if not mapped
	SourceIndices []int  `json:"source_indices,omitempty"`
	SourceHeader  string `json:"source_header"` // empty if not mapped
	SourceLetter  string `json:"source_letter"` // empty if not mapped
	Auto          bool   `json:"auto"`          // true if mapped automatically
}

// InspectResult combines source info with auto-mapping suggestion.
type InspectResult struct {
	Source    SourceInfo     `json:"source"`
	Mapping   []Mapping      `json:"mapping"`
	Unmapped  []SourceColumn `json:"unmapped_source_columns"`
	Conflicts []string       `json:"conflicts"` // human-readable warnings
}

// ConvertRequest is the input for conversion.
type TemplateItem struct {
	Category    string `json:"category"`
	Subcategory string `json:"subcategory,omitempty"`
	Barcode     string `json:"barcode,omitempty"`
	Article     string `json:"article,omitempty"`
	Name        string `json:"name,omitempty"`
	// Values is a JSON object {"column key": "value"} with the remembered values of the
	// supplier's template columns. Kept as a string so that items stay comparable.
	Values string `json:"values,omitempty"`
}

// NormalizeTemplateValues returns the canonical JSON object for remembered column values,
// or "" when there is nothing usable. Empty values and blank keys are dropped.
func NormalizeTemplateValues(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return ""
	}
	clean := make(map[string]string, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" || value == "" {
			continue
		}
		clean[key] = value
	}
	if len(clean) == 0 {
		return ""
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// applyTemplateValues returns a copy of the source row where the remembered values replace the
// cells of their columns. Category and subcategory keep their own template fields.
func applyTemplateValues(row []string, mapping map[string]int, raw string) []string {
	if raw == "" {
		return row
	}
	var values map[string]string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return row
	}
	out := append([]string(nil), row...)
	for key, value := range values {
		if key == "parentid_name1" || key == "parentid_name2" {
			continue
		}
		index, ok := mapping[key]
		if !ok || index < 0 || index >= len(out) || strings.TrimSpace(value) == "" {
			continue
		}
		out[index] = value
	}
	return out
}

type ConvertRequest struct {
	SourcePath               string            `json:"source_path"`
	HeaderRow                int               `json:"header_row"`
	SheetName                string            `json:"sheet_name"`                  // empty = first sheet
	Mapping                  map[string]int    `json:"mapping"`                     // target key -> source column index (-1 = none)
	CompositeMapping         map[string][]int  `json:"composite_mapping,omitempty"` // target key -> ordered source indices
	OutputPath               string            `json:"output_path"`
	IncludeLegend            *bool             `json:"include_legend"`        // nil = use config default
	CategoryReplacements     map[string]string `json:"category_replacements"` // old value -> new value (legacy, applied to parentid_name1)
	CategoryOverrides        map[int]string    `json:"category_overrides"`    // worksheet row number -> category (applied to one product)
	SubcategoryOverrides     map[int]string    `json:"subcategory_overrides,omitempty"`
	MinimumQuantityOverrides map[int]string    `json:"minimum_quantity_overrides"` // worksheet row number -> minimum quantity
	TemplateMode             bool              `json:"template_mode"`
	TemplateCategories       map[string]string `json:"template_categories,omitempty"` // legacy barcode -> category
	TemplateItems            []TemplateItem    `json:"template_items,omitempty"`
}

// ConvertResult is the outcome of conversion.
type ConvertResult struct {
	OutputPath      string   `json:"output_path"`
	RowsConverted   int      `json:"rows_converted"`
	ColumnsMapped   int      `json:"columns_mapped"`
	ColumnsTotal    int      `json:"columns_total"`
	UnmappedSources []string `json:"unmapped_sources"`
	Warnings        []string `json:"warnings"`
}

// Inspect reads a source XLSX file and suggests mapping based on config.
func Inspect(sourcePath string, cfg config.Config, headerRow int, sheetName string) (*InspectResult, error) {
	return InspectForSupplier(sourcePath, cfg, headerRow, sheetName, "")
}

// InspectForSupplier applies the saved source-column profile after auto-mapping.
func InspectForSupplier(sourcePath string, cfg config.Config, headerRow int, sheetName, supplierName string) (*InspectResult, error) {
	profile := cfg.SupplierImportProfileFor(supplierName)
	if headerRow < 1 && profile.HeaderRow > 0 {
		headerRow = profile.HeaderRow
	}
	if strings.TrimSpace(sheetName) == "" && profile.SheetName != "" {
		sheetName = profile.SheetName
	}
	if headerRow < 1 {
		headerRow = cfg.Settings.HeaderRow
	}
	if headerRow < 1 {
		headerRow = 1
	}

	f, err := excelize.OpenFile(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("file has no sheets")
	}
	if sheetName == "" {
		sheetName = sheets[0]
	}
	// verify sheet exists
	found := false
	for _, s := range sheets {
		if s == sheetName {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("sheet %q not found", sheetName)
	}

	rows, err := f.GetRows(sheetName)
	if err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}

	info := SourceInfo{
		FileName:  filepath.Base(sourcePath),
		SheetName: sheetName,
		Sheets:    sheets,
		HeaderRow: headerRow,
	}

	// Extract headers
	var headerCells []string
	if headerRow-1 < len(rows) {
		headerCells = rows[headerRow-1]
	}
	// Determine max column count (consider header row and a few data rows)
	maxCols := len(headerCells)
	scanLimit := headerRow + 20
	if scanLimit > len(rows) {
		scanLimit = len(rows)
	}
	for i := headerRow - 1; i < scanLimit; i++ {
		if i < 0 || i >= len(rows) {
			continue
		}
		if len(rows[i]) > maxCols {
			maxCols = len(rows[i])
		}
	}
	// Also consider the full sheet dimension to not miss trailing columns
	// (GetRows may trim trailing empty cells; iterate by dimension)
	// We'll use the header row length + some buffer. For robustness, also
	// read via cell coordinates for the header row up to a reasonable max.
	// But GetRows is usually enough. We'll also check the dimension.
	dim, _ := f.GetSheetDimension(sheetName)
	if dim != "" {
		_, endCell, err := splitDimension(dim)
		if err == nil {
			endCol, _, err2 := excelize.CellNameToCoordinates(endCell)
			if err2 == nil && endCol > maxCols {
				// don't go crazy; cap at 200
				if endCol > 200 {
					endCol = 200
				}
				maxCols = endCol
			}
		}
	}

	for i := 0; i < maxCols; i++ {
		h := ""
		if i < len(headerCells) {
			h = strings.TrimSpace(headerCells[i])
		}
		letter, _ := excelize.ColumnNumberToName(i + 1)
		info.Columns = append(info.Columns, SourceColumn{
			Index:  i,
			Letter: letter,
			Header: h,
		})
	}

	// Find the source image column so embedded Excel pictures can be shown in
	// the preview table even when the cell itself contains no URL.
	imageColumnIndex := -1
	for _, sourceColumn := range info.Columns {
		normalizedHeader := config.NormalizeHeader(sourceColumn.Header)
		for _, target := range cfg.AllColumnsSorted() {
			if target.Key == "media_img" && targetMatches(target, normalizedHeader) {
				imageColumnIndex = sourceColumn.Index
				break
			}
		}
		if imageColumnIndex >= 0 {
			break
		}
	}

	// Extract embedded pictures directly from the OOXML package. This supports
	// WebP media as well as formats recognized by the spreadsheet image decoder.
	embeddedImages := embeddedImageDataURLs(sourcePath, sheetName)

	// Include every non-empty data row so the main table shows the full source file.
	for i := headerRow; i < len(rows); i++ {
		if !rowHasContent(rows[i]) {
			continue
		}
		row := make([]string, maxCols)
		for j := 0; j < maxCols && j < len(rows[i]); j++ {
			row[j] = rows[i][j]
		}
		if imageColumnIndex >= 0 && strings.TrimSpace(row[imageColumnIndex]) == "" {
			rowNumber := i + 1 // worksheet row numbers are one-based
			cellName, _ := excelize.CoordinatesToCellName(imageColumnIndex+1, rowNumber)
			row[imageColumnIndex] = embeddedImages[cellName]
			if row[imageColumnIndex] == "" {
				row[imageColumnIndex] = embeddedImageDataURL(f, sheetName, rowNumber, imageColumnIndex)
			}
		}
		info.TotalRows++
		info.PreviewRows = append(info.PreviewRows, row)
		info.PreviewRowNumbers = append(info.PreviewRowNumbers, i+1)
	}

	// Auto-mapping
	usedSources := map[int]string{} // source index -> target key
	mappingByKey := map[string]Mapping{}
	conflicts := []string{}

	allTargets := cfg.AllColumnsSorted()
	// Map enabled targets first so they get priority over disabled ones.
	ordered := make([]config.Column, 0, len(allTargets))
	for _, t := range allTargets {
		if t.Enabled {
			ordered = append(ordered, t)
		}
	}
	for _, t := range allTargets {
		if !t.Enabled {
			ordered = append(ordered, t)
		}
	}

	for _, t := range ordered {
		m := Mapping{
			TargetKey:   t.Key,
			TargetName:  t.Name,
			TargetOrder: t.Order,
			Enabled:     t.Enabled,
			SourceIndex: -1,
			Auto:        false,
		}
		// Collect candidates among source columns
		candidates := []int{}
		for _, sc := range info.Columns {
			if strings.TrimSpace(sc.Header) == "" {
				continue
			}
			norm := config.NormalizeHeader(sc.Header)
			if norm == "" {
				continue
			}
			if targetMatches(t, norm) {
				candidates = append(candidates, sc.Index)
			}
		}
		// Prefer unused candidates
		pick := -1
		if len(candidates) == 1 {
			pick = candidates[0]
		} else if len(candidates) > 1 {
			for _, ci := range candidates {
				if _, used := usedSources[ci]; !used {
					pick = ci
					break
				}
			}
			if pick == -1 {
				pick = candidates[0]
			}
			names := []string{}
			for _, ci := range candidates {
				names = append(names, fmt.Sprintf("%s(%q)", info.Columns[ci].Letter, info.Columns[ci].Header))
			}
			conflicts = append(conflicts, fmt.Sprintf("Целевой столбец %q (%s) совпал с несколькими столбцами источника: %s. Выбран %s.", t.Key, t.Name, strings.Join(names, ", "), info.Columns[pick].Letter))
		}
		if pick >= 0 {
			if prev, ok := usedSources[pick]; ok {
				// Don't steal from an enabled target; don't double-assign.
				if t.Enabled {
					conflicts = append(conflicts, fmt.Sprintf("Столбец источника %s(%q) совпал с %q, но уже назначен для %q. Проверьте маппинг вручную.", info.Columns[pick].Letter, info.Columns[pick].Header, t.Key, prev))
				}
				// leave unassigned
			} else {
				usedSources[pick] = t.Key
				m.SourceIndex = pick
				m.SourceHeader = info.Columns[pick].Header
				m.SourceLetter = info.Columns[pick].Letter
				m.Auto = true
			}
		}
		mappingByKey[t.Key] = m
	}

	// Explicit supplier source-column selections override inferred matches.
	for key, refs := range profile.Columns {
		m, ok := mappingByKey[key]
		if !ok {
			continue
		}
		indices := resolveSupplierColumnRefs(refs, info.Columns)
		m.SourceIndices = indices
		m.SourceIndex = -1
		m.SourceHeader = ""
		m.SourceLetter = ""
		m.Auto = false
		if len(indices) > 0 {
			m.SourceIndex = indices[0]
			m.SourceHeader = info.Columns[indices[0]].Header
			m.SourceLetter = info.Columns[indices[0]].Letter
		}
		for _, index := range indices {
			usedSources[index] = key
		}
		mappingByKey[key] = m
	}
	for index := range usedSources {
		delete(usedSources, index)
	}
	for key, mapping := range mappingByKey {
		indices := mapping.SourceIndices
		if indices == nil && mapping.SourceIndex >= 0 {
			indices = []int{mapping.SourceIndex}
		}
		for _, index := range indices {
			usedSources[index] = key
		}
	}

	// Return mapping in display order (all columns sorted by order).
	mapping := make([]Mapping, 0, len(allTargets))
	for _, t := range allTargets {
		mapping = append(mapping, mappingByKey[t.Key])
	}

	// Unmapped source columns
	unmapped := []SourceColumn{}
	for _, sc := range info.Columns {
		if strings.TrimSpace(sc.Header) == "" {
			// skip empty headers silently but keep them available for manual mapping
			continue
		}
		if _, used := usedSources[sc.Index]; !used {
			unmapped = append(unmapped, sc)
		}
	}

	return &InspectResult{
		Source:    info,
		Mapping:   mapping,
		Unmapped:  unmapped,
		Conflicts: conflicts,
	}, nil
}

var warehouseNumberPattern = regexp.MustCompile(`[-+]?[0-9]+(?:[.,][0-9]+)?`)

// transformWarehouseValue applies the four configured replacement cases to the
// incoming warehouse_all value. Empty replacement text leaves the source value
// untouched. Values without a parseable number are preserved as-is.
func transformWarehouseValue(value string, rules config.StockSettings) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return value
	}
	match := warehouseNumberPattern.FindString(trimmed)
	if match == "" {
		return value
	}
	number, err := strconv.ParseFloat(strings.ReplaceAll(match, ",", "."), 64)
	if err != nil {
		return value
	}

	replacement := ""
	switch {
	case number == 0:
		replacement = rules.ZeroReplacement
	case hasDayUnit(trimmed):
		threshold := rules.DaysThreshold
		if threshold < 1 {
			threshold = 4
		}
		if number < float64(threshold) {
			replacement = rules.BelowThresholdReplacement
		} else {
			replacement = rules.AtOrAboveReplacement
		}
	default:
		replacement = rules.NonZeroReplacement
	}
	if replacement == "" {
		return value
	}
	return replacement
}

// applySupplierStockRule exports the supplier's stock column as "1" or "0". Values that match
// one of the supplier's "Нет в наличии" texts (spaces at the ends and letter case ignored) are
// exported as "0"; all other values are exported as "1". With no texts chosen, the source value
// is kept unchanged.
// retailPriceColumnKey is the exported "Розничная цена" column; its value comes from supplierRetailPrice.
const retailPriceColumnKey = "price"

var supplierPriceNumberPattern = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)

// parseSupplierPrice reads a price or percent written with a comma or a dot and optional spaces.
func parseSupplierPrice(value string) (float64, bool) {
	cleaned := strings.NewReplacer(" ", "", "\u00a0", "", ",", ".").Replace(strings.TrimSpace(value))
	if !supplierPriceNumberPattern.MatchString(cleaned) {
		return 0, false
	}
	number, err := strconv.ParseFloat(cleaned, 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

// formatSupplierPrice rounds to kopecks and uses a comma when the source price used one.
func formatSupplierPrice(value float64, sample string) string {
	rounded := math.Round(value*100) / 100
	text := strconv.FormatFloat(rounded, 'f', -1, 64)
	if strings.Contains(sample, ",") {
		text = strings.ReplaceAll(text, ".", ",")
	}
	return text
}

// supplierRetailPrice returns the exported retail price for one source row.
// In wholesale mode the retail price is the wholesale price plus the markup percent and
// replaces the file's retail price (or fills it when empty). In retail mode, or when no
// wholesale price is available, the file's retail price is used. Finally, a retail price
// below the recommended retail price is replaced by the recommended one.
func supplierRetailPrice(srcRow []string, finalMapping map[string]int, rules config.SupplierExportSettings) string {
	cell := func(key string) string {
		idx, ok := finalMapping[key]
		if !ok || idx < 0 || idx >= len(srcRow) {
			return ""
		}
		return strings.TrimSpace(srcRow[idx])
	}
	retail := cell(retailPriceColumnKey)
	wholesale := cell("price_wholesale")
	recommended := cell("price_recommended")

	// Wholesale markup is the default; without a percent the file's retail price stays.
	if rules.MarkupMode != config.SupplierMarkupRetail {
		if base, ok := parseSupplierPrice(wholesale); ok {
			if percent, ok := parseSupplierPrice(rules.MarkupPercent); ok {
				retail = formatSupplierPrice(base*(1+percent/100), wholesale)
			}
		}
	}
	if floor, ok := parseSupplierPrice(recommended); ok {
		if value, ok := parseSupplierPrice(retail); ok && value < floor {
			return recommended
		}
	}
	return retail
}

func applySupplierStockRule(value string, rules config.SupplierExportSettings) string {
	if len(rules.StockSources) == 0 {
		return value
	}
	trimmed := strings.TrimSpace(value)
	for _, source := range rules.StockSources {
		if strings.EqualFold(trimmed, strings.TrimSpace(source)) {
			return "0"
		}
	}
	return "1"
}

func hasDayUnit(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.Contains(value, "дн") || strings.Contains(value, "день") ||
		strings.Contains(value, "дня") || strings.Contains(value, "дней") ||
		strings.Contains(value, "day")
}

func supplierLeadTimeValue(now time.Time, rules config.SupplierExportSettings) string {
	switch strings.ToLower(strings.TrimSpace(rules.LeadTimeMode)) {
	case config.SupplierLeadTimeDays:
		days := strings.TrimSpace(rules.LeadTimeDays)
		parsed, err := strconv.Atoi(days)
		if err != nil || parsed < 0 {
			return ""
		}
		return days
	case config.SupplierLeadTimeWeekday:
		weekday, ok := parseSupplierWeekday(rules.LeadTimeWeekday)
		if !ok {
			return ""
		}
		daysUntil := (int(weekday) - int(now.Weekday()) + 7) % 7
		return now.AddDate(0, 0, daysUntil).Format("02.01.2006")
	default:
		return ""
	}
}

func parseSupplierWeekday(value string) (time.Weekday, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "sunday", "воскресенье", "воскресенья":
		return time.Sunday, true
	case "monday", "понедельник", "понедельника":
		return time.Monday, true
	case "tuesday", "вторник", "вторника":
		return time.Tuesday, true
	case "wednesday", "среда", "среду":
		return time.Wednesday, true
	case "thursday", "четверг", "четверга":
		return time.Thursday, true
	case "friday", "пятница", "пятницу":
		return time.Friday, true
	case "saturday", "суббота", "субботу":
		return time.Saturday, true
	default:
		return time.Sunday, false
	}
}

var supplierAmountPattern = regexp.MustCompile(`^[0-9]+(?:[.,][0-9]+)?$`)

func validSupplierAmount(value string) bool {
	compact := strings.Join(strings.Fields(strings.TrimSpace(value)), "")
	return supplierAmountPattern.MatchString(compact)
}

func supplierDeliveryCostValue(rules config.SupplierExportSettings) string {
	switch strings.ToLower(strings.TrimSpace(rules.DeliveryMode)) {
	case config.SupplierDeliveryFree:
		return "Бесплатно"
	case config.SupplierDeliveryFreeFrom:
		amount := strings.TrimSpace(rules.FreeDeliveryFrom)
		if amount == "" || !validSupplierAmount(amount) {
			return ""
		}
		return "Бесплатно от " + amount + " руб."
	case config.SupplierDeliveryPaid:
		amount := strings.TrimSpace(rules.DeliveryCost)
		if amount == "" || !validSupplierAmount(amount) {
			return ""
		}
		return "Стоимость доставки " + amount + " руб."
	case config.SupplierDeliveryManager:
		return "Стоимость доставки уточняйте у менеджера"
	default:
		return ""
	}
}

var dimensionNumberPattern = regexp.MustCompile(`^[+-]?[0-9]+(?:[.,][0-9]+)?$`)

func appendDimensionUnit(value, unit string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}

	var suffix string
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case config.SupplierDimensionMM, "мм", "мм.":
		suffix = "мм."
	case config.SupplierDimensionCM, "см", "см.":
		suffix = "см."
	case config.SupplierDimensionMeter, "м", "м.", "метр", "метра", "метров":
		suffix = "метра"
	default:
		return value
	}

	// Replace an existing known unit instead of stacking a second suffix.
	original := value
	lower := strings.ToLower(value)
	for _, existing := range []string{"миллиметров", "миллиметра", "миллиметр", "сантиметров", "сантиметра", "сантиметр", "метров", "метра", "метр", "мм.", "см.", "м.", "мм", "см", "м", "millimeters", "millimeter", "centimeters", "centimeter", "meters", "meter", "mm", "cm", "m"} {
		if strings.HasSuffix(lower, existing) {
			candidate := strings.TrimSpace(value[:len(value)-len(existing)])
			if dimensionNumberPattern.MatchString(candidate) {
				value = candidate
			}
			break
		}
	}
	if !dimensionNumberPattern.MatchString(value) {
		return original
	}
	return value + " " + suffix
}

func appendWeightUnit(value, unit string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return value
	}

	var suffix string
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case config.SupplierWeightGram, "г", "г.", "гр", "гр.", "gram", "grams":
		suffix = "Гр."
	case config.SupplierWeightKilogram, "кг", "кг.", "килограмм", "килограмма", "килограммов", "kilogram", "kilograms":
		suffix = "Кг."
	default:
		return value
	}

	original := value
	lower := strings.ToLower(value)
	for _, existing := range []string{"килограммов", "килограмма", "килограмм", "kilograms", "kilogram", "граммов", "грамма", "грамм", "grams", "gram", "кг.", "кг", "гр.", "гр", "г.", "г", "kg.", "kg", "g"} {
		if strings.HasSuffix(lower, existing) {
			candidate := strings.TrimSpace(value[:len(value)-len(existing)])
			if dimensionNumberPattern.MatchString(candidate) {
				value = candidate
			}
			break
		}
	}
	if !dimensionNumberPattern.MatchString(value) {
		return original
	}
	return value + " " + suffix
}

func resolveSupplierColumnRefs(refs []config.SupplierSourceColumn, sourceCols []SourceColumn) []int {
	indices := make([]int, 0, len(refs))
	seen := make(map[int]bool, len(refs))
	for _, ref := range refs {
		index := -1
		if strings.TrimSpace(ref.Header) == "" {
			if ref.Index >= 0 && ref.Index < len(sourceCols) {
				index = ref.Index
			}
		} else {
			want := config.NormalizeHeader(ref.Header)
			if ref.Index >= 0 && ref.Index < len(sourceCols) && config.NormalizeHeader(sourceCols[ref.Index].Header) == want {
				index = ref.Index
			} else {
				for _, source := range sourceCols {
					if config.NormalizeHeader(source.Header) == want {
						index = source.Index
						break
					}
				}
			}
		}
		if index >= 0 && !seen[index] {
			seen[index] = true
			indices = append(indices, index)
		}
	}
	return indices
}

func targetMatches(t config.Column, normalizedSourceHeader string) bool {
	// Import mapping is deliberately exact: only the target key or displayed
	// field name can auto-match a source header. Synonyms remain available only
	// for category-value normalization, not for choosing source columns.
	return config.NormalizeHeader(t.Key) == normalizedSourceHeader || config.NormalizeHeader(t.Name) == normalizedSourceHeader
}

func templateLookupKey(kind, value string) string {
	value = strings.TrimSpace(value)
	if kind != "barcode" {
		value = strings.ReplaceAll(value, "ё", "е")
		value = strings.ReplaceAll(value, "Ё", "Е")
		value = strings.Join(strings.Fields(value), " ")
	}
	return kind + ":" + strings.ToLower(value)
}

func indexTemplateItems(items []TemplateItem) map[string]TemplateItem {
	lookup := make(map[string]TemplateItem, len(items)*3)
	ambiguous := make(map[string]struct{})
	add := func(kind, value string, item TemplateItem) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		key := templateLookupKey(kind, value)
		if _, isAmbiguous := ambiguous[key]; isAmbiguous {
			return
		}
		if previous, exists := lookup[key]; exists {
			if previous.Category != item.Category || previous.Subcategory != item.Subcategory {
				delete(lookup, key)
				ambiguous[key] = struct{}{}
			}
			return
		}
		lookup[key] = item
	}
	for _, item := range items {
		add("barcode", item.Barcode, item)
		add("article", item.Article, item)
		add("name", item.Name, item)
	}
	return lookup
}

func matchTemplateItem(row []string, mapping map[string]int, lookup map[string]TemplateItem) (TemplateItem, bool) {
	for _, candidate := range []struct {
		column string
		kind   string
	}{{"barcode", "barcode"}, {"vendor_code", "article"}, {"name", "name"}} {
		index, mapped := mapping[candidate.column]
		if !mapped || index < 0 || index >= len(row) {
			continue
		}
		value := strings.TrimSpace(row[index])
		if value == "" {
			continue
		}
		if item, ok := lookup[templateLookupKey(candidate.kind, value)]; ok {
			return item, true
		}
	}
	return TemplateItem{}, false
}

const (
	noveltyColumnKey          = "prop_new"
	minimumQuantityColumnKey  = "prop_quantity_min"
	supplierColumnKey         = "supplier"
	supplierLeadTimeColumnKey = "supplier_delivery_time"
	supplierDeliveryCostKey   = "supplier_delivery_cost"
)

func sourceColumnForTarget(key string, cfg config.Config, sourceCols []SourceColumn, mapping map[string]int) int {
	if mapping != nil {
		if index, ok := mapping[key]; ok {
			return index
		}
	}
	for _, target := range cfg.Columns {
		if !strings.EqualFold(strings.TrimSpace(target.Key), key) {
			continue
		}
		for _, source := range sourceCols {
			if strings.TrimSpace(source.Header) == "" {
				continue
			}
			if targetMatches(target, config.NormalizeHeader(source.Header)) {
				return source.Index
			}
		}
	}
	return -1
}

func isNoveltyRow(row []string, sourceIndex int) bool {
	return sourceIndex >= 0 && sourceIndex < len(row) && strings.TrimSpace(row[sourceIndex]) == "1"
}

func rowHasContent(row []string) bool {
	for _, c := range row {
		if strings.TrimSpace(c) != "" {
			return true
		}
	}
	return false
}

func composeSourceValue(row []string, indices []int) string {
	parts := make([]string, 0, len(indices))
	for _, index := range indices {
		if index < 0 || index >= len(row) {
			continue
		}
		value := strings.TrimSpace(row[index])
		if value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, "\n")
}

// UniqueColumnValues returns distinct non-empty values from a source worksheet column,
// excluding the header row. ColumnIndex is zero-based.
func UniqueColumnValues(sourcePath string, headerRow int, sheetName string, columnIndex int) ([]string, error) {
	if columnIndex < 0 {
		return nil, fmt.Errorf("column index must be non-negative")
	}
	if headerRow < 1 {
		headerRow = 1
	}

	f, err := excelize.OpenFile(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("file has no sheets")
	}
	if sheetName == "" {
		sheetName = sheets[0]
	}
	found := false
	for _, name := range sheets {
		if name == sheetName {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("sheet %q not found", sheetName)
	}

	rows, err := f.GetRows(sheetName)
	if err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	seen := make(map[string]struct{})
	values := make([]string, 0)
	for i := headerRow; i < len(rows); i++ {
		if columnIndex >= len(rows[i]) {
			continue
		}
		value := strings.TrimSpace(rows[i][columnIndex])
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	return values, nil
}

const maxEmbeddedPreviewImageBytes = 2 << 20

func embeddedImageDataURL(workbook *excelize.File, sheet string, rowNumber, columnIndex int) string {
	cell, err := excelize.CoordinatesToCellName(columnIndex+1, rowNumber)
	if err != nil {
		return ""
	}
	pictures, err := workbook.GetPictures(sheet, cell)
	if err != nil {
		return ""
	}
	for _, picture := range pictures {
		if len(picture.File) == 0 || len(picture.File) > maxEmbeddedPreviewImageBytes {
			continue
		}
		extension := strings.TrimPrefix(strings.ToLower(picture.Extension), ".")
		mimeType := ""
		switch extension {
		case "png":
			mimeType = "image/png"
		case "jpg", "jpeg":
			mimeType = "image/jpeg"
		case "gif":
			mimeType = "image/gif"
		case "webp":
			mimeType = "image/webp"
		case "bmp":
			mimeType = "image/bmp"
		}
		if mimeType == "" {
			continue
		}
		return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(picture.File)
	}
	return ""
}

// splitDimension splits "A1:Z100" into "A1", "Z100"
func splitDimension(dim string) (string, string, error) {
	parts := strings.Split(dim, ":")
	if len(parts) == 1 {
		return parts[0], parts[0], nil
	}
	if len(parts) == 2 {
		return parts[0], parts[1], nil
	}
	return "", "", fmt.Errorf("invalid dimension: %s", dim)
}

// subcategoryFromRow resolves the source subcategory of a row through the
// supplier's subcategory table; the category comes from the category tree.
func subcategoryFromRow(cfg config.Config, finalMapping map[string]int, srcRow []string) (string, string, bool) {
	idx, exists := finalMapping["parentid_name2"]
	if !exists || idx < 0 || idx >= len(srcRow) {
		return "", "", false
	}
	return cfg.ResolveSubcategory(cfg.SelectedSupplier, srcRow[idx])
}

// Convert performs the conversion according to cfg and request.
func Convert(cfg config.Config, req ConvertRequest) (*ConvertResult, error) {
	headerRow := req.HeaderRow
	if headerRow < 1 {
		headerRow = cfg.Settings.HeaderRow
	}
	if headerRow < 1 {
		headerRow = 1
	}
	if req.SourcePath == "" {
		return nil, fmt.Errorf("source path is empty")
	}
	if req.OutputPath == "" {
		return nil, fmt.Errorf("output path is empty")
	}

	f, err := excelize.OpenFile(req.SourcePath)
	if err != nil {
		return nil, fmt.Errorf("open source xlsx: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("source file has no sheets")
	}
	sheetName := req.SheetName
	if sheetName == "" {
		sheetName = sheets[0]
	}
	found := false
	for _, s := range sheets {
		if s == sheetName {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("sheet %q not found", sheetName)
	}

	rows, err := f.GetRows(sheetName)
	if err != nil {
		return nil, fmt.Errorf("read source rows: %w", err)
	}

	// Build header index
	var headerCells []string
	if headerRow-1 < len(rows) {
		headerCells = rows[headerRow-1]
	}
	maxCols := len(headerCells)
	for i := headerRow - 1; i < len(rows) && i < headerRow+50; i++ {
		if len(rows[i]) > maxCols {
			maxCols = len(rows[i])
		}
	}
	dim, _ := f.GetSheetDimension(sheetName)
	if dim != "" {
		_, endCell, err := splitDimension(dim)
		if err == nil {
			endCol, _, err2 := excelize.CellNameToCoordinates(endCell)
			if err2 == nil && endCol > maxCols && endCol <= 500 {
				maxCols = endCol
			}
		}
	}

	sourceCols := make([]SourceColumn, 0, maxCols)
	for i := 0; i < maxCols; i++ {
		h := ""
		if i < len(headerCells) {
			h = strings.TrimSpace(headerCells[i])
		}
		letter, _ := excelize.ColumnNumberToName(i + 1)
		sourceCols = append(sourceCols, SourceColumn{Index: i, Letter: letter, Header: h})
	}

	// Determine mapping: use request mapping if provided, else auto.
	targets := cfg.ExportColumnsSorted()
	// The supplier column is populated from the currently selected supplier,
	// never from an incoming source column or a user field mapping.
	configuredTargets := make([]config.Column, 0, len(targets))
	for _, target := range targets {
		if strings.EqualFold(strings.TrimSpace(target.Key), supplierColumnKey) {
			continue
		}
		configuredTargets = append(configuredTargets, target)
	}
	targets = configuredTargets
	if len(targets) == 0 {
		return nil, fmt.Errorf("no columns selected for export (check export settings)")
	}

	// Build auto-mapping as fallback
	auto := map[string]int{}
	used := map[int]bool{}
	for _, t := range targets {
		for _, sc := range sourceCols {
			if strings.TrimSpace(sc.Header) == "" {
				continue
			}
			norm := config.NormalizeHeader(sc.Header)
			if norm == "" {
				continue
			}
			if targetMatches(t, norm) {
				if _, already := used[sc.Index]; already {
					continue
				}
				auto[t.Key] = sc.Index
				used[sc.Index] = true
				break
			}
		}
	}

	finalMapping := map[string]int{} // target key -> source index (-1 = none)
	for _, t := range targets {
		if req.Mapping != nil {
			if v, ok := req.Mapping[t.Key]; ok {
				finalMapping[t.Key] = v
				continue
			}
		}
		if v, ok := auto[t.Key]; ok {
			finalMapping[t.Key] = v
		} else {
			finalMapping[t.Key] = -1
		}
	}
	noveltySourceIndex, noveltyMapped := finalMapping[noveltyColumnKey]
	if !noveltyMapped {
		noveltySourceIndex = sourceColumnForTarget(noveltyColumnKey, cfg, sourceCols, req.Mapping)
	}

	if req.TemplateMode {
		if len(req.TemplateItems) == 0 && len(req.TemplateCategories) == 0 {
			return nil, fmt.Errorf("template mode is enabled but the template is empty")
		}
		isMapped := func(key string) bool {
			index, exists := finalMapping[key]
			return exists && index >= 0
		}
		if !isMapped("barcode") && !isMapped("vendor_code") && !isMapped("name") {
			return nil, fmt.Errorf("template matching requires at least one mapped identifier: barcode, article, or name")
		}
	}

	// These supplier values occupy the first three output columns in every export.
	supplierRules := cfg.SupplierSettingsFor(cfg.SelectedSupplier)
	supplierColumns := []config.Column{
		{Order: 1, Key: supplierColumnKey, Name: "Поставщик", Enabled: true},
		{Order: 2, Key: supplierLeadTimeColumnKey, Name: "Срок доставки", Enabled: true},
		{Order: 3, Key: supplierDeliveryCostKey, Name: "Стоимость доставки", Enabled: true},
	}
	targets = append(supplierColumns, targets...)

	// Build output
	out := excelize.NewFile()
	defer func() { _ = out.Close() }()
	outSheet := out.GetSheetName(0)
	outSheetName := "Выгрузка"
	_ = out.SetSheetName(outSheet, outSheetName)

	// Styles
	headerStyle, _ := out.NewStyle(&excelize.Style{
		Font:      &excelize.Font{Bold: true},
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	descriptionStyle, _ := out.NewStyle(&excelize.Style{
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	descriptionNoveltyStyle, _ := out.NewStyle(&excelize.Style{
		Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"#FFF2CC"}},
		Alignment: &excelize.Alignment{Vertical: "top", WrapText: true},
	})
	legendKeyStyle, _ := out.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: false},
	})
	legendNameStyle, _ := out.NewStyle(&excelize.Style{
		Font: &excelize.Font{Italic: true, Color: "#444444"},
	})
	noveltyRowStyle, err := out.NewStyle(&excelize.Style{
		Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"#FFF2CC"}},
	})
	if err != nil {
		return nil, fmt.Errorf("create novelty row style: %w", err)
	}

	// Header row
	for i, t := range targets {
		cell, _ := excelize.CoordinatesToCellName(i+1, 1)
		headerName := strings.TrimSpace(t.Name)
		if headerName == "" {
			headerName = t.Key
		}
		_ = out.SetCellStr(outSheetName, cell, headerName)
		_ = out.SetCellStyle(outSheetName, cell, cell, headerStyle)
		// set column width roughly
		colLetter, _ := excelize.ColumnNumberToName(i + 1)
		width := estimateWidth(headerName, t.Key)
		_ = out.SetColWidth(outSheetName, colLetter, colLetter, width)
	}

	// Data rows
	outRow := 2
	rowsConverted := 0
	warnings := []string{}
	mediaSourceIndex, mediaColumnMapped := finalMapping["media_img"]
	mediaOutputColumn := 0
	if mediaColumnMapped && mediaSourceIndex >= 0 {
		for index, target := range targets {
			if target.Key == "media_img" {
				mediaOutputColumn = index + 1
				break
			}
		}
	}
	var sourcePictures map[string]embeddedPicture
	if mediaOutputColumn > 0 {
		sourcePictures = embeddedPicturesFromXLSX(req.SourcePath, sheetName)
	}
	exportedPictures := make([]exportedPicture, 0)
	exportTime := time.Now()
	templateIndex := indexTemplateItems(req.TemplateItems)
	for i := headerRow; i < len(rows); i++ {
		srcRow := rows[i]
		if !rowHasContent(srcRow) {
			continue
		}
		templateCategory := ""
		templateSubcategory := ""
		rowTemplateValues := ""
		if req.TemplateMode {
			templateItem, matched := matchTemplateItem(srcRow, finalMapping, templateIndex)
			if !matched {
				barcodeIndex := finalMapping["barcode"]
				if barcodeIndex >= 0 && barcodeIndex < len(srcRow) {
					templateCategory, matched = req.TemplateCategories[strings.TrimSpace(srcRow[barcodeIndex])]
				}
			} else {
				templateCategory = templateItem.Category
				templateSubcategory = templateItem.Subcategory
				rowTemplateValues = templateItem.Values
			}
			if !matched {
				continue
			}
		}
		if rowTemplateValues != "" {
			srcRow = applyTemplateValues(srcRow, finalMapping, rowTemplateValues)
		}
		for colIdx, t := range targets {
			srcIdx, ok := finalMapping[t.Key]
			val := ""
			if t.Key == supplierColumnKey {
				val = strings.TrimSpace(cfg.SelectedSupplier)
			} else if t.Key == supplierLeadTimeColumnKey {
				val = supplierLeadTimeValue(exportTime, supplierRules)
			} else if t.Key == supplierDeliveryCostKey {
				val = supplierDeliveryCostValue(supplierRules)
			} else if t.Key == retailPriceColumnKey {
				val = supplierRetailPrice(srcRow, finalMapping, supplierRules)
			} else if sourceIndices, composite := req.CompositeMapping[t.Key]; composite {
				val = composeSourceValue(srcRow, sourceIndices)
			} else if t.Key == minimumQuantityColumnKey {
				if override, exists := req.MinimumQuantityOverrides[i+1]; exists {
					val = override
				} else if ok && srcIdx >= 0 && srcIdx < len(srcRow) {
					val = srcRow[srcIdx]
				} else {
					continue
				}
			} else if ok && srcIdx >= 0 && srcIdx < len(srcRow) {
				val = srcRow[srcIdx]
			} else if (t.Key != "parentid_name1" || !req.TemplateMode || templateCategory == "") &&
				(t.Key != "parentid_name2" || !req.TemplateMode || templateSubcategory == "") {
				continue
			}
			// A manual per-row edit is explicit; otherwise the template category
			// takes precedence over the category in the source workbook.
			if t.Key == "parentid_name1" {
				if replacement, ok := req.CategoryOverrides[i+1]; ok {
					val = replacement
				} else if req.TemplateMode && templateCategory != "" {
					val = templateCategory
				} else {
					if len(req.CategoryReplacements) > 0 {
						if repl, ok := req.CategoryReplacements[val]; ok {
							val = repl
						} else if repl, ok := req.CategoryReplacements[strings.TrimSpace(val)]; ok {
							val = repl
						}
					}
					if _, category, ok := subcategoryFromRow(cfg, finalMapping, srcRow); ok && category != "" {
						val = category
					}
				}
			}
			if t.Key == "parentid_name2" {
				if replacement, ok := req.SubcategoryOverrides[i+1]; ok {
					val = replacement
				} else if req.TemplateMode && templateSubcategory != "" {
					val = templateSubcategory
				} else {
					if subcategory, _, ok := subcategoryFromRow(cfg, finalMapping, srcRow); ok {
						val = subcategory
					}
				}
			}
			if t.Key == "warehouse_all" {
				val = applySupplierStockRule(val, supplierRules)
			}
			if t.Key == "prop_length" || t.Key == "prop_width" || t.Key == "prop_height" {
				val = appendDimensionUnit(val, supplierRules.DimensionUnit)
			}
			if t.Key == "prop_weight_gross" {
				val = appendWeightUnit(val, supplierRules.WeightUnit)
			}
			if val == "" {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(colIdx+1, outRow)
			// Use SetCellStr to preserve values exactly (barcodes, dates, decimals with comma).
			_ = out.SetCellStr(outSheetName, cell, val)
		}
		noveltyRow := isNoveltyRow(srcRow, noveltySourceIndex)
		if noveltyRow {
			startCell, _ := excelize.CoordinatesToCellName(1, outRow)
			endCell, _ := excelize.CoordinatesToCellName(len(targets), outRow)
			if err := out.SetCellStyle(outSheetName, startCell, endCell, noveltyRowStyle); err != nil {
				return nil, fmt.Errorf("highlight novelty row %d: %w", i+1, err)
			}
		}
		if mediaOutputColumn > 0 {
			sourceCell, cellErr := excelize.CoordinatesToCellName(mediaSourceIndex+1, i+1)
			if cellErr == nil {
				if picture, exists := sourcePictures[sourceCell]; exists {
					exportedPictures = append(exportedPictures, exportedPicture{picture: picture, row: outRow, column: mediaOutputColumn})
					if picture.HeightEMU > 0 {
						rowHeight := float64(picture.HeightEMU) / 12700 // EMU to points
						if rowHeight > 409 {
							rowHeight = 409
						}
						if rowHeight > 15 {
							_ = out.SetRowHeight(outSheetName, outRow, rowHeight)
						}
					}
				}
			}
		}
		for colIdx, target := range targets {
			if _, composite := req.CompositeMapping[target.Key]; !composite {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(colIdx+1, outRow)
			style := descriptionStyle
			if noveltyRow {
				style = descriptionNoveltyStyle
			}
			_ = out.SetCellStyle(outSheetName, cell, cell, style)
		}
		outRow++
		rowsConverted++
	}

	// Legend
	includeLegend := cfg.Settings.IncludeLegend
	if req.IncludeLegend != nil {
		includeLegend = *req.IncludeLegend
	}
	if includeLegend {
		gap := cfg.Settings.LegendGapRows
		if gap < 0 {
			gap = 3
		}
		legendStart := outRow + gap
		// Place legend in columns R (18) and T (20) to match the reference template layout.
		// If there are fewer than 20 target columns, still place at R,T for consistency.
		keyCol := 18  // R
		nameCol := 20 // T
		for i, t := range targets {
			r := legendStart + i
			keyCell, _ := excelize.CoordinatesToCellName(keyCol, r)
			nameCell, _ := excelize.CoordinatesToCellName(nameCol, r)
			_ = out.SetCellStr(outSheetName, keyCell, t.Key)
			_ = out.SetCellStr(outSheetName, nameCell, t.Name)
			_ = out.SetCellStyle(outSheetName, keyCell, keyCell, legendKeyStyle)
			_ = out.SetCellStyle(outSheetName, nameCell, nameCell, legendNameStyle)
		}
		// Make sure legend columns have reasonable width
		_ = out.SetColWidth(outSheetName, "R", "R", 24)
		_ = out.SetColWidth(outSheetName, "T", "T", 36)
	}

	// Compute unmapped source columns
	usedSourceIdx := map[int]bool{}
	for _, v := range finalMapping {
		if v >= 0 {
			usedSourceIdx[v] = true
		}
	}
	unmapped := []string{}
	for _, sc := range sourceCols {
		if strings.TrimSpace(sc.Header) == "" {
			continue
		}
		if !usedSourceIdx[sc.Index] {
			unmapped = append(unmapped, fmt.Sprintf("%s: %s", sc.Letter, sc.Header))
		}
	}

	// Count mapped columns
	mappedCount := 0
	for _, t := range targets {
		switch t.Key {
		case supplierColumnKey:
			if strings.TrimSpace(cfg.SelectedSupplier) != "" {
				mappedCount++
			}
			continue
		case supplierLeadTimeColumnKey:
			if supplierLeadTimeValue(exportTime, supplierRules) != "" {
				mappedCount++
			}
			continue
		case supplierDeliveryCostKey:
			if supplierDeliveryCostValue(supplierRules) != "" {
				mappedCount++
			}
			continue
		case minimumQuantityColumnKey:
			if (finalMapping[t.Key] >= 0) || len(req.MinimumQuantityOverrides) > 0 {
				mappedCount++
			}
			continue
		}
		if v, ok := finalMapping[t.Key]; ok && v >= 0 {
			mappedCount++
		}
	}

	// Ensure output dir exists
	if err := os.MkdirAll(filepath.Dir(req.OutputPath), 0o755); err != nil {
		return nil, fmt.Errorf("create output dir: %w", err)
	}

	// Save
	if err := out.SaveAs(req.OutputPath); err != nil {
		return nil, fmt.Errorf("save output xlsx: %w", err)
	}
	if err := out.Close(); err != nil {
		// SaveAs already wrote the file; close error is non-critical but log-worthy.
		_ = err
	}
	if err := attachExportedPictures(req.OutputPath, exportedPictures); err != nil {
		return nil, fmt.Errorf("insert source images into output xlsx: %w", err)
	}

	return &ConvertResult{
		OutputPath:      req.OutputPath,
		RowsConverted:   rowsConverted,
		ColumnsMapped:   mappedCount,
		ColumnsTotal:    len(targets),
		UnmappedSources: unmapped,
		Warnings:        warnings,
	}, nil
}

func estimateWidth(key, name string) float64 {
	n := len([]rune(key))
	if len([]rune(name)) > n {
		n = len([]rune(name))
	}
	w := float64(n) + 2
	if w < 12 {
		w = 12
	}
	if w > 40 {
		w = 40
	}
	return w
}

// DefaultOutputName generates a dated output filename from the importer column.
func DefaultOutputName(importer string, date time.Time) string {
	name := importerNameOnly(importer)
	name = safeFilenameComponent(name)
	if name == "" {
		name = "Выгрузка"
	}
	return fmt.Sprintf("%s_%s.xlsx", name, date.Format("2006-01-02"))
}

// FirstNonEmptyColumnValue reads the first non-empty data value from a mapped
// source column. ColumnIndex is zero-based; HeaderRow is one-based.
func FirstNonEmptyColumnValue(sourcePath string, headerRow int, sheetName string, columnIndex int) (string, error) {
	if columnIndex < 0 {
		return "", fmt.Errorf("column index must be non-negative")
	}
	if headerRow < 1 {
		headerRow = 1
	}

	f, err := excelize.OpenFile(sourcePath)
	if err != nil {
		return "", fmt.Errorf("open xlsx: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return "", fmt.Errorf("file has no sheets")
	}
	if sheetName == "" {
		sheetName = sheets[0]
	}
	found := false
	for _, name := range sheets {
		if name == sheetName {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("sheet %q not found", sheetName)
	}

	rows, err := f.Rows(sheetName)
	if err != nil {
		return "", fmt.Errorf("read source rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	rowNumber := 0
	for rows.Next() {
		rowNumber++
		if rowNumber <= headerRow {
			continue
		}
		cells, err := rows.Columns()
		if err != nil {
			return "", fmt.Errorf("read source row %d: %w", rowNumber, err)
		}
		if columnIndex >= len(cells) {
			continue
		}
		if value := strings.TrimSpace(cells[columnIndex]); value != "" {
			return value, nil
		}
	}
	if err := rows.Error(); err != nil {
		return "", fmt.Errorf("read source rows: %w", err)
	}
	return "", nil
}

func importerNameOnly(value string) string {
	value = strings.ReplaceAll(value, "\u00a0", " ")
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}

	quoteClose := rune(0)
	cutAt := -1
	for index, current := range value {
		if quoteClose != 0 {
			if current == quoteClose {
				quoteClose = 0
			}
			continue
		}
		switch current {
		case '"':
			quoteClose = '"'
		case '«':
			quoteClose = '»'
		case '“', '„':
			quoteClose = '”'
		case ',', ';', '\n', '\r':
			cutAt = index
		}
		if cutAt >= 0 {
			break
		}
	}
	if cutAt >= 0 {
		value = value[:cutAt]
	} else {
		value = trimImporterAddressSuffix(value)
	}

	value = strings.Map(func(r rune) rune {
		switch r {
		case '"', '\'', '«', '»', '“', '”', '„':
			return -1
		default:
			return r
		}
	}, value)
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func trimImporterAddressSuffix(value string) string {
	lower := strings.ToLower(value)
	markers := []string{
		" республика беларусь", " беларусь", " рб", " г.", " город ", " ул.", " улица ",
		" пр-т", " проспект", " д.", " дом ", " корпус ", " оф.", " офис ",
	}
	cutAt := len(value)
	for _, marker := range markers {
		if index := strings.Index(lower, marker); index > 0 && index < cutAt {
			cutAt = index
		}
	}
	return value[:cutAt]
}

func safeFilenameComponent(value string) string {
	var result strings.Builder
	previousSeparator := false
	for _, current := range value {
		if unicode.IsLetter(current) || unicode.IsDigit(current) || current == '-' || current == '_' {
			result.WriteRune(current)
			previousSeparator = false
			continue
		}
		if !previousSeparator {
			result.WriteByte('_')
			previousSeparator = true
		}
	}
	name := strings.Trim(result.String(), "_.-")
	if len([]rune(name)) > 120 {
		name = string([]rune(name)[:120])
	}
	return name
}

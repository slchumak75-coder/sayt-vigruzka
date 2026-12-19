package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Column describes one target column in the output XLSX.
type Column struct {
	Order   int      `json:"order"`   // Порядковый номер (позиция) столбца в таблице/выгрузке
	Key     string   `json:"key"`     // Внутренний ключ (используется для сопоставления)
	Name    string   `json:"name"`    // Человекочитаемое название (заголовок в таблице и в выгрузке)
	Aliases []string `json:"aliases"` // Синонимы/варианты названий в исходных файлах
	Enabled bool     `json:"enabled"` // Включён ли столбец в маппинге/таблице (legacy)
	Export  *bool    `json:"export,omitempty"` // Включён ли столбец в выгрузку; nil = по умолчанию true
}

// IsExportEnabled returns whether the column should be included in export.
func (c Column) IsExportEnabled() bool {
	if c.Export == nil {
		return true
	}
	return *c.Export
}

// Settings holds conversion settings.
type Settings struct {
	// HeaderRow is the 1-based row number in the SOURCE file where column headers are located.
	HeaderRow int `json:"header_row"`
	// IncludeLegend appends the legend (key + name) at the bottom of the output file,
	// like in the reference template.
	IncludeLegend bool `json:"include_legend"`
	// LegendGapRows is how many empty rows to leave between data and legend.
	LegendGapRows int `json:"legend_gap_rows"`
	// ColumnWidths persists the user's table resizing preferences.
	ColumnWidths map[string]int `json:"column_widths,omitempty"`
	// OutputDirectory is an optional local folder for converted XLSX files.
	OutputDirectory string      `json:"output_directory,omitempty"`
	Mail            MailSettings `json:"mail,omitempty"`
	// Extra preserves future settings fields that this version does not know yet.
	Extra map[string]json.RawMessage `json:"-"`
}

// MailSettings stores SMTP connection details. Password is encrypted by the
// server with the current Windows user's DPAPI before it is persisted.
type MailSettings struct {
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Security   string `json:"security,omitempty"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	From       string `json:"from,omitempty"`
	Recipient  string `json:"recipient,omitempty"`
}

// UnmarshalJSON keeps future settings fields when the config is loaded and saved
// by an older executable. This lets newer UI settings survive a round trip.
func (s *Settings) UnmarshalJSON(data []byte) error {
	type settingsAlias Settings
	var known settingsAlias
	if err := json.Unmarshal(data, &known); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	delete(fields, "header_row")
	delete(fields, "include_legend")
	delete(fields, "legend_gap_rows")
	delete(fields, "column_widths")
	delete(fields, "output_directory")
	delete(fields, "mail")
	*s = Settings(known)
	if len(fields) > 0 {
		s.Extra = fields
	}
	return nil
}

// MarshalJSON writes known and future settings together in the settings object.
func (s Settings) MarshalJSON() ([]byte, error) {
	type settingsAlias Settings
	data, err := json.Marshal(settingsAlias(s))
	if err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage)
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for key, value := range s.Extra {
		if _, exists := fields[key]; !exists && len(value) > 0 {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}

// CategoryMapping maps the incoming category label and its aliases to one
// canonical category label chosen by the user.
type CategoryMapping struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

// StockSettings contains the four replacement rules for the incoming
// warehouse_all value. Empty replacement text means "keep the source value".
type StockSettings struct {
	ZeroReplacement             string `json:"zero_replacement,omitempty"`
	NonZeroReplacement          string `json:"nonzero_replacement,omitempty"`
	DaysThreshold               int    `json:"days_threshold"`
	BelowThresholdReplacement   string `json:"below_threshold_replacement,omitempty"`
	AtOrAboveReplacement        string `json:"at_or_above_replacement,omitempty"`
}

// SupplierExportSettings stores delivery, dimension, and weight rules for one supplier.
type SupplierExportSettings struct {
	LeadTimeMode     string `json:"lead_time_mode,omitempty"` // days or weekday
	LeadTimeDays     string `json:"lead_time_days,omitempty"`
	LeadTimeWeekday  string `json:"lead_time_weekday,omitempty"`
	DeliveryMode     string `json:"delivery_mode,omitempty"` // free, free_from, paid, manager
	FreeDeliveryFrom string `json:"free_delivery_from,omitempty"`
	DeliveryCost     string `json:"delivery_cost,omitempty"`
	DimensionUnit    string `json:"dimension_unit,omitempty"` // mm, cm, meter
	WeightUnit      string `json:"weight_unit,omitempty"`    // g, kg
}

const (
	SupplierLeadTimeDays    = "days"
	SupplierLeadTimeWeekday = "weekday"

	SupplierDeliveryFree     = "free"
	SupplierDeliveryFreeFrom = "free_from"
	SupplierDeliveryPaid     = "paid"
	SupplierDeliveryManager  = "manager"

	SupplierDimensionMM    = "mm"
	SupplierDimensionCM    = "cm"
	SupplierDimensionMeter = "meter"

	SupplierWeightGram     = "g"
	SupplierWeightKilogram = "kg"
)

// SupplierImportProfile stores the source columns selected for a supplier's file format.
// References keep both the source index and header so a profile survives column reordering.
type SupplierImportProfile struct {
	HeaderRow int                               `json:"header_row,omitempty"`
	SheetName string                            `json:"sheet_name,omitempty"`
	Columns   map[string][]SupplierSourceColumn `json:"columns,omitempty"`
	Aliases   map[string][]string               `json:"aliases,omitempty"`
}

type SupplierSourceColumn struct {
	Index  int    `json:"index"`
	Header string `json:"header,omitempty"`
}

// Config is the full application configuration.
type Config struct {
	Version          int               `json:"version"`
	Columns          []Column          `json:"columns"`
	CategoryMappings []CategoryMapping `json:"category_mappings,omitempty"`
	StockSettings    StockSettings     `json:"stock_settings,omitempty"`
	Suppliers        []string                          `json:"suppliers,omitempty"`
	SelectedSupplier string                            `json:"selected_supplier,omitempty"`
	SupplierSettings       map[string]SupplierExportSettings `json:"supplier_settings,omitempty"`
	SupplierImportProfiles map[string]SupplierImportProfile  `json:"supplier_import_profiles,omitempty"`
	Settings               Settings                          `json:"settings"`
}

var mu sync.RWMutex

const (
	subcategoryColumnKey   = "parentid_name2"
	subcategoryColumnOrder = 2
	noveltyColumnKey       = "prop_new"
	noveltyColumnOrder     = 13
)

// DefaultConfig returns the built-in config derived from the reference template
// "ТД Комплект выгрузка сайт.xlsx".
func DefaultConfig() Config {
	return Config{
		Version:       1,
		StockSettings: StockSettings{DaysThreshold: 4},
		Settings: Settings{
			HeaderRow:     1,
			IncludeLegend: true,
			LegendGapRows: 3,
			Mail: MailSettings{
				Port:     587,
				Security: "starttls",
			},
		},
		Columns: []Column{
			{Order: 1, Key: "parentid_name1", Name: "Название категории", Enabled: true, Aliases: []string{"parentid_name1", "категория", "название категории", "раздел", "группа", "группа товаров", "category", "parent", "parentid", "parent_name"}},
			{Order: 2, Key: "parentid_name2", Name: "Название подкотегории", Enabled: true, Aliases: []string{"parentid_name2", "название подкотегории", "название подкатегории", "подкотегория", "подкатегория", "подкатегория товара", "subcategory", "sub_category", "parent_name2"}},
			{Order: 6, Key: "name", Name: "Наименование", Enabled: true, Aliases: []string{"name", "наименование", "название", "название товара", "товар", "номенклатура", "номенклотура", "product", "product_name", "title", "имя", "наименование товара"}},
			{Order: 4, Key: "vendor_code", Name: "Артикул", Enabled: true, Aliases: []string{"vendor_code", "артикул", "код", "код товара", "sku", "article", "artikul", "vendor code", "partnumber", "part_number", "артикул производителя"}},
			{Order: 15, Key: "brand", Name: "Бренд", Enabled: true, Aliases: []string{"brand", "бренд", "марка", "торговая марка", "тм", "trademark", "manufacturer_brand"}},
			{Order: 10, Key: "price", Name: "Розничная цена", Enabled: true, Aliases: []string{"price", "цена", "розничная цена", "розница", "retail_price", "price_retail", "цена розничная"}},
			{Order: 11, Key: "price_recommended", Name: "Рекомендованная цена", Enabled: true, Aliases: []string{"price_recommended", "рекомендованная цена", "рекомендованая цена", "ррц", "recommended_price", "msrp", "цена рекомендованная"}},
			{Order: 9, Key: "price_wholesale", Name: "Оптовая цена", Enabled: true, Aliases: []string{"price_wholesale", "оптовая цена", "опт", "wholesale_price", "opt", "цена оптовая"}},
			{Order: 12, Key: "warehouse_all", Name: "Остаток товара в днях", Enabled: true, Aliases: []string{"warehouse_all", "остаток", "остаток товара", "остаток товара в днях", "наличие", "склад", "stock", "qty", "quantity", "количество"}},
			{Order: 13, Key: "prop_new", Name: "Новинка", Enabled: true, Aliases: []string{"prop_new", "новинка", "новый товар", "new", "new_item", "new_product", "is_new"}},
			{Order: 14, Key: "delivery", Name: "Дата ближайшей поставки", Enabled: true, Aliases: []string{"delivery", "дата ближайшей поставки", "поставка", "дата поставки", "срок поставки", "delivery_date", "ближайшая поставка"}},
			{Order: 3, Key: "barcode", Name: "Штрихкод", Enabled: true, Aliases: []string{"barcode", "штрихкод", "штрих код", "штрих-код", "ean", "ean13", "ean-13", "upc", "bar code", "шк"}},
			{Order: 16, Key: "country", Name: "Страна изготовитель", Enabled: true, Aliases: []string{"country", "страна", "страна изготовитель", "страна происхождения", "страна производитель", "country_of_origin", "origin_country", "страна производства"}},
			{Order: 19, Key: "description_short", Name: "Краткая характеристика", Enabled: true, Aliases: []string{"description_short", "краткая характеристика", "краткое описание", "короткое описание", "short_description", "short description", "краткое описание товара"}},
			{Order: 20, Key: "description", Name: "Полная характеристика", Enabled: true, Aliases: []string{"description", "полная характеристика", "описание", "полное описание", "детальное описание", "full_description", "описание товара"}},
			{Order: 21, Key: "prop_warranty", Name: "Срок гарантии в месяцах", Enabled: true, Aliases: []string{"prop_warranty", "гарантия", "срок гарантии", "срок гарантии в месяцах", "warranty", "гарантия мес", "гарантийный срок"}},
			{Order: 8, Key: "prop_quantity_min", Name: "Минимальное количество для продажи", Enabled: true, Aliases: []string{"prop_quantity_min", "минимальное количество", "мин. количество", "минимальное количество для продажи", "min_qty", "moq", "мин количество"}},
			{Order: 22, Key: "prop_length", Name: "Длина товара в метрах", Enabled: true, Aliases: []string{"prop_length", "длина", "длина товара", "длина товара в метрах", "length", "длина, м"}},
			{Order: 23, Key: "prop_width", Name: "Ширина товара в метрах", Enabled: true, Aliases: []string{"prop_width", "ширина", "ширина товара", "ширина товара в метрах", "width", "ширина, м"}},
			{Order: 24, Key: "prop_height", Name: "Высота товара в метрах", Enabled: true, Aliases: []string{"prop_height", "высота", "высота товара", "высота товара в метрах", "height", "высота, м"}},
			{Order: 25, Key: "prop_weight_gross", Name: "Вес брутто в кг", Enabled: true, Aliases: []string{"prop_weight_gross", "вес", "вес брутто", "вес брутто в кг", "масса", "weight", "gross_weight", "вес, кг"}},
			{Order: 7, Key: "prop_unit", Name: "Единица измерения", Enabled: true, Aliases: []string{"prop_unit", "единица измерения", "ед. изм", "ед изм", "единица", "unit", "ед.изм."}},
			{Order: 17, Key: "prop_manufacturer", Name: "Производитель", Enabled: true, Aliases: []string{"prop_manufacturer", "производитель", "изготовитель", "manufacturer", "завод изготовитель"}},
			{Order: 18, Key: "prop_importer", Name: "Импортер", Enabled: true, Aliases: []string{"prop_importer", "импортер", "импортёр", "importer", "импортер в рб"}},
			{Order: 5, Key: "media_img", Name: "Ссылка на картинку", Enabled: true, Aliases: []string{"media_img", "картинка", "изображение", "фото", "ссылка на картинку", "image", "img", "photo", "picture", "media_image", "url картинки", "ссылка на фото"}},
		},
	}
}

// NormalizeHeader normalizes a column header for matching: lowercased, trimmed,
// ё->е, collapsed whitespace, some punctuation removed.
func NormalizeHeader(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "ё", "е")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	// collapse spaces
	fields := strings.Fields(s)
	s = strings.Join(fields, " ")
	// trim common trailing punctuation
	s = strings.Trim(s, ":;.,")
	s = strings.TrimSpace(s)
	return s
}

// NormalizeAlias prepares an alias for comparison.
func NormalizeAlias(s string) string {
	return NormalizeHeader(s)
}

// SortedColumns returns enabled columns sorted by Order, then by original index for stability.
func (c *Config) SortedColumns() []Column {
	out := make([]Column, 0, len(c.Columns))
	for _, col := range c.Columns {
		if col.Enabled {
			out = append(out, col)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Order < out[j].Order
	})
	return out
}

// ExportColumnsSorted returns columns enabled for export, sorted by Order.
func (c *Config) ExportColumnsSorted() []Column {
	out := make([]Column, 0, len(c.Columns))
	for _, col := range c.Columns {
		if col.IsExportEnabled() {
			out = append(out, col)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Order < out[j].Order
	})
	return out
}

// AllColumnsSorted returns all columns sorted by Order.
func (c *Config) AllColumnsSorted() []Column {
	out := make([]Column, len(c.Columns))
	copy(out, c.Columns)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Order < out[j].Order
	})
	return out
}

// Validate checks the config for obvious problems.
func (c *Config) Validate() error {
	if len(c.Columns) == 0 {
		return errors.New("config has no columns")
	}
	seenOrder := map[int]string{}
	seenKey := map[string]bool{}
	for _, col := range c.Columns {
		key := strings.TrimSpace(col.Key)
		if key == "" {
			return fmt.Errorf("column with order %d has empty key", col.Order)
		}
		nk := strings.ToLower(key)
		if seenKey[nk] {
			return fmt.Errorf("duplicate column key: %s", col.Key)
		}
		seenKey[nk] = true
		if prev, ok := seenOrder[col.Order]; ok {
			return fmt.Errorf("duplicate column order %d: %q and %q", col.Order, prev, col.Key)
		}
		seenOrder[col.Order] = col.Key
	}
	if c.Settings.HeaderRow < 1 {
		return errors.New("header_row must be >= 1")
	}
	if c.Settings.LegendGapRows < 0 {
		return errors.New("legend_gap_rows must be >= 0")
	}
	return nil
}

// Normalize cleans up the config in-place (trims fields, removes empty aliases).
// It also normalizes column order to a stable sequential 1..N sequence so that
// manual "enter a number" reordering cannot produce duplicate/conflicting orders.
func (c *Config) Normalize() {
	c.Settings.OutputDirectory = strings.TrimSpace(c.Settings.OutputDirectory)
	c.Settings.Mail.Host = strings.TrimSpace(c.Settings.Mail.Host)
	c.Settings.Mail.Username = strings.TrimSpace(c.Settings.Mail.Username)
	c.Settings.Mail.From = strings.TrimSpace(c.Settings.Mail.From)
	c.Settings.Mail.Recipient = strings.TrimSpace(c.Settings.Mail.Recipient)
	c.Settings.Mail.Security = strings.ToLower(strings.TrimSpace(c.Settings.Mail.Security))
	if c.Settings.Mail.Port < 1 || c.Settings.Mail.Port > 65535 {
		c.Settings.Mail.Port = 587
	}
	if c.Settings.Mail.Security != "ssl" && c.Settings.Mail.Security != "starttls" {
		c.Settings.Mail.Security = "starttls"
	}
	if c.Settings.HeaderRow < 1 {
		c.Settings.HeaderRow = 1
	}
	if c.Settings.LegendGapRows < 0 {
		c.Settings.LegendGapRows = 3
	}
	if len(c.Settings.ColumnWidths) > 0 {
		normalizedWidths := make(map[string]int, len(c.Settings.ColumnWidths))
		for key, width := range c.Settings.ColumnWidths {
			key = strings.TrimSpace(key)
			switch strings.ToLower(key) {
			case "prop_promo_price", "prop_promo_date_finish", "media_video":
				continue
			}
			if key == "" || width < 60 {
				continue
			}
			if width > 1400 {
				width = 1400
			}
			normalizedWidths[key] = width
		}
		c.Settings.ColumnWidths = normalizedWidths
	}
	keptColumns := make([]Column, 0, len(c.Columns))
	for _, column := range c.Columns {
		switch strings.ToLower(strings.TrimSpace(column.Key)) {
		case "prop_promo_price", "prop_promo_date_finish", "media_video":
			continue
		}
		keptColumns = append(keptColumns, column)
	}
	c.Columns = keptColumns
	for i := range c.Columns {
		c.Columns[i].Key = strings.TrimSpace(c.Columns[i].Key)
		c.Columns[i].Name = strings.TrimSpace(c.Columns[i].Name)
		clean := make([]string, 0, len(c.Columns[i].Aliases))
		seen := map[string]bool{}
		for _, a := range c.Columns[i].Aliases {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			na := NormalizeAlias(a)
			if na == "" || seen[na] {
				continue
			}
			seen[na] = true
			clean = append(clean, a)
		}
		c.Columns[i].Aliases = clean
		if c.Columns[i].Order < 1 {
			c.Columns[i].Order = 1
		}
	}
	cleanCategoryMappings := make([]CategoryMapping, 0, len(c.CategoryMappings))
	for _, mapping := range c.CategoryMappings {
		mapping.Name = strings.TrimSpace(mapping.Name)
		aliases := make([]string, 0, len(mapping.Aliases))
		seen := map[string]bool{}
		if normalizedName := NormalizeAlias(mapping.Name); normalizedName != "" {
			seen[normalizedName] = true
		}
		for _, alias := range mapping.Aliases {
			alias = strings.TrimSpace(alias)
			normalized := NormalizeAlias(alias)
			if normalized == "" || seen[normalized] {
				continue
			}
			seen[normalized] = true
			aliases = append(aliases, alias)
		}
		mapping.Aliases = aliases
		cleanCategoryMappings = append(cleanCategoryMappings, mapping)
	}
	c.CategoryMappings = cleanCategoryMappings

	c.StockSettings.ZeroReplacement = strings.TrimSpace(c.StockSettings.ZeroReplacement)
	c.StockSettings.NonZeroReplacement = strings.TrimSpace(c.StockSettings.NonZeroReplacement)
	c.StockSettings.BelowThresholdReplacement = strings.TrimSpace(c.StockSettings.BelowThresholdReplacement)
	c.StockSettings.AtOrAboveReplacement = strings.TrimSpace(c.StockSettings.AtOrAboveReplacement)
	if c.StockSettings.DaysThreshold < 1 {
		c.StockSettings.DaysThreshold = 4
	}

	cleanSuppliers := make([]string, 0, len(c.Suppliers))
	seenSuppliers := make(map[string]bool, len(c.Suppliers))
	for _, supplier := range c.Suppliers {
		supplier = strings.TrimSpace(supplier)
		key := strings.ToLower(supplier)
		if key == "" || seenSuppliers[key] {
			continue
		}
		seenSuppliers[key] = true
		cleanSuppliers = append(cleanSuppliers, supplier)
	}
	c.Suppliers = cleanSuppliers
	c.SelectedSupplier = strings.TrimSpace(c.SelectedSupplier)
	if c.SelectedSupplier != "" {
		selected := ""
		for _, supplier := range c.Suppliers {
			if strings.EqualFold(supplier, c.SelectedSupplier) {
				selected = supplier
				break
			}
		}
		c.SelectedSupplier = selected
	}

	cleanSupplierSettings := make(map[string]SupplierExportSettings, len(c.SupplierSettings))
	for _, supplier := range c.Suppliers {
		rules, exists := c.SupplierSettings[supplier]
		if !exists {
			for name, candidate := range c.SupplierSettings {
				if strings.EqualFold(strings.TrimSpace(name), supplier) {
					rules = candidate
					exists = true
					break
				}
			}
		}
		if !exists {
			continue
		}
		rules.LeadTimeMode = strings.ToLower(strings.TrimSpace(rules.LeadTimeMode))
		if rules.LeadTimeMode != SupplierLeadTimeDays && rules.LeadTimeMode != SupplierLeadTimeWeekday {
			rules.LeadTimeMode = ""
		}
		rules.LeadTimeDays = strings.TrimSpace(rules.LeadTimeDays)
		rules.LeadTimeWeekday = strings.ToLower(strings.TrimSpace(rules.LeadTimeWeekday))
		rules.DeliveryMode = strings.ToLower(strings.TrimSpace(rules.DeliveryMode))
		switch rules.DeliveryMode {
		case SupplierDeliveryFree, SupplierDeliveryFreeFrom, SupplierDeliveryPaid, SupplierDeliveryManager:
		default:
			rules.DeliveryMode = ""
		}
		rules.FreeDeliveryFrom = strings.TrimSpace(rules.FreeDeliveryFrom)
		rules.DeliveryCost = strings.TrimSpace(rules.DeliveryCost)
		rules.DimensionUnit = normalizeSupplierDimensionUnit(rules.DimensionUnit)
		rules.WeightUnit = normalizeSupplierWeightUnit(rules.WeightUnit)
		cleanSupplierSettings[supplier] = rules
	}
	c.SupplierSettings = cleanSupplierSettings

	cleanImportProfiles := make(map[string]SupplierImportProfile, len(c.SupplierImportProfiles))
	for _, supplier := range c.Suppliers {
		profile, exists := c.SupplierImportProfiles[supplier]
		if !exists {
			for name, candidate := range c.SupplierImportProfiles {
				if strings.EqualFold(strings.TrimSpace(name), supplier) {
					profile = candidate
					exists = true
					break
				}
			}
		}
		if !exists {
			continue
		}
		if profile.HeaderRow < 1 {
			profile.HeaderRow = 0
		}
		profile.SheetName = strings.TrimSpace(profile.SheetName)
		columns := make(map[string][]SupplierSourceColumn, len(profile.Columns))
		for key, refs := range profile.Columns {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			cleanRefs := make([]SupplierSourceColumn, 0, len(refs))
			for _, ref := range refs {
				if ref.Index < 0 {
					continue
				}
				ref.Header = strings.TrimSpace(ref.Header)
				cleanRefs = append(cleanRefs, ref)
			}
			columns[key] = cleanRefs
		}
		profile.Columns = columns
		aliases := make(map[string][]string, len(profile.Aliases))
		for key, values := range profile.Aliases {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			cleanValues := make([]string, 0, len(values))
			seenAliases := make(map[string]bool, len(values))
			for _, value := range values {
				value = strings.TrimSpace(value)
				normalized := NormalizeAlias(value)
				if value == "" || seenAliases[normalized] {
					continue
				}
				seenAliases[normalized] = true
				cleanValues = append(cleanValues, value)
			}
			aliases[key] = cleanValues
		}
		profile.Aliases = aliases
		cleanImportProfiles[supplier] = profile
	}
	c.SupplierImportProfiles = cleanImportProfiles

	// Stable sort by order, then normalize to sequential 1..N.
	sort.SliceStable(c.Columns, func(i, j int) bool {
		if c.Columns[i].Order != c.Columns[j].Order {
			return c.Columns[i].Order < c.Columns[j].Order
		}
		return strings.ToLower(c.Columns[i].Key) < strings.ToLower(c.Columns[j].Key)
	})
	for i := range c.Columns {
		c.Columns[i].Order = i + 1
	}
}

func normalizeSupplierDimensionUnit(unit string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case SupplierDimensionMM, "мм", "мм.":
		return SupplierDimensionMM
	case SupplierDimensionCM, "см", "см.":
		return SupplierDimensionCM
	case SupplierDimensionMeter, "м", "м.", "метр", "метра", "метров":
		return SupplierDimensionMeter
	default:
		return ""
	}
}

func normalizeSupplierWeightUnit(unit string) string {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case SupplierWeightGram, "г", "г.", "гр", "гр.", "gram", "grams":
		return SupplierWeightGram
	case SupplierWeightKilogram, "кг", "кг.", "килограмм", "килограмма", "килограммов", "kilogram", "kilograms":
		return SupplierWeightKilogram
	default:
		return ""
	}
}

// SupplierSettingsFor returns saved rules for a supplier name, case-insensitively.
func (c Config) SupplierSettingsFor(name string) SupplierExportSettings {
	name = strings.TrimSpace(name)
	if rules, ok := c.SupplierSettings[name]; ok {
		return rules
	}
	for supplier, rules := range c.SupplierSettings {
		if strings.EqualFold(strings.TrimSpace(supplier), name) {
			return rules
		}
	}
	return SupplierExportSettings{}
}

// SupplierImportProfileFor returns the upload profile for a supplier, case-insensitively.
func (c Config) SupplierImportProfileFor(name string) SupplierImportProfile {
	name = strings.TrimSpace(name)
	if profile, ok := c.SupplierImportProfiles[name]; ok {
		return profile
	}
	for supplier, profile := range c.SupplierImportProfiles {
		if strings.EqualFold(strings.TrimSpace(supplier), name) {
			return profile
		}
	}
	return SupplierImportProfile{}
}

// Path returns the default config path (next to the executable).
func Path() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		// fall back to raw path
		exe2, err2 := os.Executable()
		if err2 != nil {
			return "", err
		}
		exe = exe2
	}
	dir := filepath.Dir(exe)
	return filepath.Join(dir, "config.json"), nil
}

// Load reads config from path. If the file does not exist, returns DefaultConfig and no error.
func Load(path string) (Config, bool, error) {
	mu.RLock()
	defer mu.RUnlock()
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			cfg.Normalize()
			return cfg, false, nil
		}
		return Config{}, false, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, false, fmt.Errorf("parse config: %w", err)
	}
	cfg.Normalize()
	cfg.Migrate()
	if err := cfg.Validate(); err != nil {
		return Config{}, false, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, true, nil
}

// ApplyDefaultOrder updates column order from DefaultConfig for known keys.
// User aliases/enabled/name are preserved.
func ApplyDefaultOrder(cfg *Config) {
	def := DefaultConfig()
	orderByKey := map[string]int{}
	for _, c := range def.Columns {
		orderByKey[strings.ToLower(strings.TrimSpace(c.Key))] = c.Order
	}
	for i := range cfg.Columns {
		k := strings.ToLower(strings.TrimSpace(cfg.Columns[i].Key))
		if ord, ok := orderByKey[k]; ok {
			cfg.Columns[i].Order = ord
		}
	}
}

// Migrate applies schema updates to a loaded or submitted config while
// preserving the user's current column order and field settings.
func (cfg *Config) Migrate() {
	changed := migrateSubcategoryColumn(cfg)
	if migrateNoveltyColumn(cfg) {
		changed = true
	}
	if changed {
		cfg.Normalize()
	}
}

// migrateSubcategoryColumn inserts the new category field immediately after
// parentid_name1, preserving the user's existing column order and settings.
func migrateSubcategoryColumn(cfg *Config) bool {
	if cfg == nil || len(cfg.Columns) == 0 {
		return false
	}
	for _, col := range cfg.Columns {
		if strings.EqualFold(strings.TrimSpace(col.Key), subcategoryColumnKey) {
			return false
		}
	}

	var subcategory Column
	for _, col := range DefaultConfig().Columns {
		if strings.EqualFold(strings.TrimSpace(col.Key), subcategoryColumnKey) {
			subcategory = col
			break
		}
	}
	if subcategory.Key == "" {
		return false
	}

	columns := append([]Column(nil), cfg.Columns...)
	sort.SliceStable(columns, func(i, j int) bool {
		return columns[i].Order < columns[j].Order
	})
	insertAt := subcategoryColumnOrder - 1
	for i, col := range columns {
		if strings.EqualFold(strings.TrimSpace(col.Key), "parentid_name1") {
			insertAt = i + 1
			break
		}
	}
	if insertAt > len(columns) {
		insertAt = len(columns)
	}
	columns = append(columns, Column{})
	copy(columns[insertAt+1:], columns[insertAt:len(columns)-1])
	subcategory.Order = insertAt + 1
	columns[insertAt] = subcategory
	for i := range columns {
		columns[i].Order = i + 1
	}
	cfg.Columns = columns
	return true
}

// migrateNoveltyColumn inserts the field at its current default position for
// older saved configs without changing the user's existing column settings.
func migrateNoveltyColumn(cfg *Config) bool {
	if cfg == nil || len(cfg.Columns) == 0 {
		return false
	}
	for _, col := range cfg.Columns {
		if strings.EqualFold(strings.TrimSpace(col.Key), noveltyColumnKey) {
			return false
		}
	}

	var novelty Column
	for _, col := range DefaultConfig().Columns {
		if col.Key == noveltyColumnKey {
			novelty = col
			break
		}
	}
	if novelty.Key == "" {
		return false
	}

	columns := append([]Column(nil), cfg.Columns...)
	sort.SliceStable(columns, func(i, j int) bool {
		return columns[i].Order < columns[j].Order
	})
	insertAt := noveltyColumnOrder - 1
	if insertAt > len(columns) {
		insertAt = len(columns)
	}
	columns = append(columns, Column{})
	copy(columns[insertAt+1:], columns[insertAt:len(columns)-1])
	novelty.Order = insertAt + 1
	columns[insertAt] = novelty
	for i := range columns {
		columns[i].Order = i + 1
	}
	cfg.Columns = columns
	return true
}

func hasColumnKey(cfg Config, key string) bool {
	for _, col := range cfg.Columns {
		if strings.EqualFold(strings.TrimSpace(col.Key), key) {
			return true
		}
	}
	return false
}

// Save writes config to path atomically.
func Save(path string, cfg Config) error {
	mu.Lock()
	defer mu.Unlock()
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid config: %w", err)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows rename fails if target exists; try remove+rename
		_ = os.Remove(path)
		if err2 := os.Rename(tmp, path); err2 != nil {
			return fmt.Errorf("rename config: %w", err2)
		}
	}
	return nil
}

// EnsureExists creates the config file with defaults if it doesn't exist.
func EnsureExists(path string) (Config, error) {
	cfg, exists, err := Load(path)
	if err != nil {
		return Config{}, err
	}
	needsSave := !exists
	if exists {
		b, readErr := os.ReadFile(path)
		if readErr != nil {
			return Config{}, fmt.Errorf("read config for migration: %w", readErr)
		}
		var onDisk Config
		if unmarshalErr := json.Unmarshal(b, &onDisk); unmarshalErr != nil {
			return Config{}, fmt.Errorf("parse config for migration: %w", unmarshalErr)
		}
		needsSave = !hasColumnKey(onDisk, noveltyColumnKey) ||
			!hasColumnKey(onDisk, subcategoryColumnKey) ||
			hasColumnKey(onDisk, "prop_promo_price") ||
			hasColumnKey(onDisk, "prop_promo_date_finish") ||
			hasColumnKey(onDisk, "media_video")
	}
	if needsSave {
		message := "save default config"
		if exists {
			message = "save migrated config"
		}
		if err := Save(path, cfg); err != nil {
			if exists {
				// Keep the migrated in-memory config usable even if an existing
				// read-only config file cannot be rewritten.
				return cfg, nil
			}
			return cfg, fmt.Errorf("%s: %w", message, err)
		}
	}
	return cfg, nil
}

// MatchIndex builds a lookup from normalized alias -> column index in cfg.Columns.
func (c *Config) MatchIndex() map[string]int {
	idx := map[string]int{}
	for i, col := range c.Columns {
		// key itself is a match
		k := NormalizeAlias(col.Key)
		if k != "" {
			idx[k] = i
		}
		// display name is a match
		n := NormalizeAlias(col.Name)
		if n != "" {
			idx[n] = i
		}
		for _, a := range col.Aliases {
			na := NormalizeAlias(a)
			if na == "" {
				continue
			}
			// do not overwrite an existing mapping; first column wins
			// (but duplicates should be caught by validation in UI)
			if _, exists := idx[na]; !exists {
				idx[na] = i
			}
		}
	}
	return idx
}

// AliasConflicts returns a map of normalized alias -> list of column keys that claim it.
// Only aliases that map to more than one column are returned.
func (c *Config) AliasConflicts() map[string][]string {
	claims := map[string][]string{}
	for _, col := range c.Columns {
		seen := map[string]bool{}
		add := func(a string) {
			na := NormalizeAlias(a)
			if na == "" || seen[na] {
				return
			}
			seen[na] = true
			claims[na] = append(claims[na], col.Key)
		}
		add(col.Key)
		add(col.Name)
		for _, a := range col.Aliases {
			add(a)
		}
	}
	out := map[string][]string{}
	for k, v := range claims {
		if len(v) > 1 {
			out[k] = v
		}
	}
	return out
}

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeCategoryMappings(t *testing.T) {
	cfg := Config{
		Columns: []Column{{Order: 1, Key: "name", Name: "Наименование"}},
		CategoryMappings: []CategoryMapping{
			{Name: "  Обувь  ", Aliases: []string{" ботинки ", "ботинки", "", "ОБУВЬ"}},
			{Name: " ", Aliases: []string{"игнорировать"}},
		},
	}
	cfg.Normalize()
	if len(cfg.CategoryMappings) != 2 {
		t.Fatalf("category mapping count = %d, want 2 (including the editable empty row)", len(cfg.CategoryMappings))
	}
	mapping := cfg.CategoryMappings[0]
	if mapping.Name != "Обувь" {
		t.Fatalf("category name = %q, want Обувь", mapping.Name)
	}
	if len(mapping.Aliases) != 1 || mapping.Aliases[0] != "ботинки" {
		t.Fatalf("category aliases = %#v, want [ботинки]", mapping.Aliases)
	}
	if len(cfg.CategoryMappings[1].Aliases) != 1 || cfg.CategoryMappings[1].Aliases[0] != "игнорировать" {
		t.Fatalf("editable blank mapping was not preserved: %#v", cfg.CategoryMappings[1])
	}
}

func TestNormalizeCorrectsLegacySubcategoryLabelTypo(t *testing.T) {
	cfg := Config{Columns: []Column{{Order: 2, Key: subcategoryColumnKey, Name: "Название подкотегории"}}}
	cfg.Normalize()
	for _, column := range cfg.Columns {
		if column.Key == subcategoryColumnKey {
			if column.Name != "Название подкатегории" {
				t.Fatalf("subcategory label = %q, want corrected spelling", column.Name)
			}
			return
		}
	}
	t.Fatal("subcategory column was removed during normalization")
}

func TestNormalizeSupplierCategoryMappings(t *testing.T) {
	cfg := Config{
		Suppliers: []string{"Поставщик А"},
		SupplierCategoryMappings: map[string][]SupplierCategoryMapping{
			" поставщик а ": {
				{Category: " Освещение ", Subcategories: []string{" Люстры ", "Люстры", "Бра", ""}},
				{Category: "освещение", Subcategories: []string{"Дубликат категории"}},
				{Category: ""},
			},
			"Удалённый поставщик": {{Category: "Не сохранять"}},
		},
	}
	cfg.Normalize()
	mappings := cfg.SupplierCategoryMappings["Поставщик А"]
	if len(mappings) != 1 || mappings[0].Category != "Освещение" {
		t.Fatalf("normalized supplier categories = %#v, want one canonical category", mappings)
	}
	if len(mappings[0].Subcategories) != 2 || mappings[0].Subcategories[0] != "Люстры" || mappings[0].Subcategories[1] != "Бра" {
		t.Fatalf("normalized supplier subcategories = %#v, want [Люстры Бра]", mappings[0].Subcategories)
	}
	if _, exists := cfg.SupplierCategoryMappings["Удалённый поставщик"]; exists {
		t.Fatal("mapping for a supplier missing from the supplier list was retained")
	}
}

func TestFutureSettingsSurviveConfigRoundTrip(t *testing.T) {
	input := []byte(`{"version":1,"columns":[{"order":1,"key":"name","name":"Наименование","enabled":true}],"settings":{"header_row":1,"include_legend":true,"legend_gap_rows":3,"column_widths":{"name":245},"future_option":{"enabled":true,"mode":"compact"}}}`)

	var cfg Config
	if err := json.Unmarshal(input, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}

	var roundTrip struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatalf("unmarshal round trip: %v", err)
	}
	if _, ok := roundTrip.Settings["future_option"]; !ok {
		t.Fatalf("future settings option was dropped: %s", encoded)
	}
	if _, ok := roundTrip.Settings["column_widths"]; !ok {
		t.Fatalf("column widths were not saved: %s", encoded)
	}
}

func TestSupplierImportProfilesDropLegacyHeaderAliases(t *testing.T) {
	input := []byte(`{"suppliers":["Поставщик"],"columns":[{"order":1,"key":"name","name":"Наименование","aliases":["Имя товара"]}],"supplier_import_profiles":{"Поставщик":{"header_row":1,"aliases":{"name":["Имя товара"]},"columns":{"name":[{"index":0,"header":"Наименование"}]}}}}`)
	var cfg Config
	if err := json.Unmarshal(input, &cfg); err != nil {
		t.Fatalf("decode legacy supplier profile: %v", err)
	}
	cfg.Normalize()
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode normalized supplier profile: %v", err)
	}
	var roundTrip struct {
		Profiles map[string]map[string]json.RawMessage `json:"supplier_import_profiles"`
		Columns  []map[string]json.RawMessage           `json:"columns"`
	}
	if err := json.Unmarshal(encoded, &roundTrip); err != nil {
		t.Fatalf("decode normalized profile: %v", err)
	}
	profile := roundTrip.Profiles["Поставщик"]
	if _, exists := profile["aliases"]; exists {
		t.Fatalf("legacy header aliases were retained: %s", encoded)
	}
	if _, exists := profile["columns"]; !exists {
		t.Fatalf("explicit source-column selection was lost: %s", encoded)
	}
	if len(roundTrip.Columns) != 1 {
		t.Fatalf("column settings were lost: %s", encoded)
	}
	if _, exists := roundTrip.Columns[0]["aliases"]; exists {
		t.Fatalf("legacy column header aliases were retained: %s", encoded)
	}
}

func TestMailAndOutputDirectorySettingsRoundTrip(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Settings.OutputDirectory = `C:\Users\tester\Downloads\site`
	cfg.Settings.Mail = MailSettings{
		Host:      "smtp.example.com",
		Port:      465,
		Security:  "ssl",
		Username:  "user@example.com",
		Password:  "dpapi:encrypted-value",
		From:      "user@example.com",
		Recipient: "site@example.com",
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if loaded.Settings.OutputDirectory != cfg.Settings.OutputDirectory {
		t.Fatalf("output directory = %q, want %q", loaded.Settings.OutputDirectory, cfg.Settings.OutputDirectory)
	}
	if loaded.Settings.Mail.Host != cfg.Settings.Mail.Host || loaded.Settings.Mail.Port != 465 || loaded.Settings.Mail.Security != "ssl" || loaded.Settings.Mail.Password != "dpapi:encrypted-value" {
		t.Fatalf("SMTP settings were not preserved: %+v", loaded.Settings.Mail)
	}
}

func TestStockAndSupplierSettingsRoundTripAndNormalize(t *testing.T) {
	cfg := DefaultConfig()
	cfg.StockSettings = StockSettings{
		ZeroReplacement:           "  нет  ",
		NonZeroReplacement:        "  в наличии  ",
		DaysThreshold:              4,
		BelowThresholdReplacement:  "  скоро  ",
		AtOrAboveReplacement:       "  под заказ  ",
	}
	cfg.Suppliers = []string{" Поставщик А ", "поставщик а", "Поставщик Б"}
	cfg.SelectedSupplier = " поставщик б "
	cfg.SupplierSettings = map[string]SupplierExportSettings{
		"поставщик а": {LeadTimeMode: " WEEKDAY ", LeadTimeWeekday: " Thursday ", DeliveryMode: " FREE_FROM ", FreeDeliveryFrom: " 500 ", DimensionUnit: "мм.", WeightUnit: " КГ. "},
		"Удалённый поставщик": {DeliveryMode: SupplierDeliveryFree},
	}
	cfg.SupplierImportProfiles = map[string]SupplierImportProfile{
		"ПОСТАВЩИК А": {HeaderRow: 2, SheetName: "Товары", Columns: map[string][]SupplierSourceColumn{
			"description_short": {{Index: 3, Header: "Материал"}, {Index: 5, Header: "Размер"}},
		}},
	}
	cfg.Normalize()

	if cfg.StockSettings.ZeroReplacement != "нет" || cfg.StockSettings.NonZeroReplacement != "в наличии" || cfg.StockSettings.DaysThreshold != 4 || cfg.StockSettings.BelowThresholdReplacement != "скоро" || cfg.StockSettings.AtOrAboveReplacement != "под заказ" {
		t.Fatalf("stock settings were not normalized: %+v", cfg.StockSettings)
	}
	if len(cfg.Suppliers) != 2 || cfg.SelectedSupplier != "Поставщик Б" {
		t.Fatalf("supplier settings were not normalized: suppliers=%#v selected=%q", cfg.Suppliers, cfg.SelectedSupplier)
	}
	if len(cfg.SupplierSettings) != 1 {
		t.Fatalf("supplier rules were not matched to existing suppliers: %+v", cfg.SupplierSettings)
	}
	rules := cfg.SupplierSettings["Поставщик А"]
	if rules.LeadTimeMode != SupplierLeadTimeWeekday || rules.LeadTimeWeekday != "thursday" || rules.DeliveryMode != SupplierDeliveryFreeFrom || rules.FreeDeliveryFrom != "500" || rules.DimensionUnit != SupplierDimensionMM || rules.WeightUnit != SupplierWeightKilogram {
		t.Fatalf("supplier rules were not normalized: %+v", rules)
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	var loaded Config
	if err := json.Unmarshal(data, &loaded); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if loaded.StockSettings.DaysThreshold != 4 || loaded.StockSettings.AtOrAboveReplacement != "под заказ" || len(loaded.Suppliers) != 2 || loaded.SelectedSupplier != "Поставщик Б" {
		t.Fatalf("stock or supplier settings did not survive round trip: %+v", loaded)
	}
	if loaded.SupplierSettings["Поставщик А"].DeliveryMode != SupplierDeliveryFreeFrom || loaded.SupplierSettings["Поставщик А"].DimensionUnit != SupplierDimensionMM || loaded.SupplierSettings["Поставщик А"].WeightUnit != SupplierWeightKilogram {
		t.Fatalf("per-supplier export settings did not survive round trip: %+v", loaded.SupplierSettings)
	}
	profile := loaded.SupplierImportProfileFor("поставщик а")
	if profile.HeaderRow != 2 || profile.SheetName != "Товары" || len(profile.Columns["description_short"]) != 2 || profile.Columns["description_short"][1].Index != 5 {
		t.Fatalf("supplier import profile did not survive normalization/round trip: %+v", profile)
	}
}

func TestDefaultConfigIncludesSubcategoryAndPlacesNoveltyAtPosition13(t *testing.T) {
	cfg := DefaultConfig()
	columns := cfg.AllColumnsSorted()
	if len(columns) != 25 {
		t.Fatalf("expected 25 default columns, got %d", len(columns))
	}
	if columns[0].Key != "parentid_name1" || columns[0].Name != "Название категории" || columns[0].Order != 1 {
		t.Fatalf("expected Название категории at position 1, got %+v", columns[0])
	}
	if columns[1].Key != subcategoryColumnKey || columns[1].Name != "Название подкатегории" || columns[1].Order != 2 {
		t.Fatalf("expected Название подкатегории at position 2, got %+v", columns[1])
	}
	if columns[12].Key != noveltyColumnKey || columns[12].Name != "Новинка" || columns[12].Order != 13 {
		t.Fatalf("expected Новинка at position 13, got %+v", columns[12])
	}
	if columns[13].Key != "delivery" || columns[13].Order != 14 {
		t.Fatalf("expected delivery immediately after novelty at position 14, got %+v", columns[13])
	}
	if columns[len(columns)-1].Key != "prop_weight_gross" || columns[len(columns)-1].Order != 25 {
		t.Fatalf("expected prop_weight_gross at position 25, got %+v", columns[len(columns)-1])
	}
	for _, removed := range []string{"prop_promo_price", "prop_promo_date_finish", "media_video"} {
		for _, column := range columns {
			if column.Key == removed {
				t.Fatalf("removed column %q is still in defaults", removed)
			}
		}
	}
}

func TestNormalizeRemovesDeprecatedColumnsAndWidths(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Columns = append(cfg.Columns,
		Column{Order: 25, Key: "prop_promo_price", Name: "Акционная цена", Enabled: true},
		Column{Order: 26, Key: "prop_promo_date_finish", Name: "Дата окончания акции", Enabled: true},
		Column{Order: 27, Key: "media_video", Name: "Ссылка на видео", Enabled: true},
	)
	cfg.Settings.ColumnWidths = map[string]int{
		"name":                 240,
		"prop_promo_price":     110,
		"prop_promo_date_finish": 140,
		"media_video":          180,
	}
	cfg.Normalize()
	if len(cfg.Columns) != 25 {
		t.Fatalf("columns after migration = %d, want 25", len(cfg.Columns))
	}
	for _, removed := range []string{"prop_promo_price", "prop_promo_date_finish", "media_video"} {
		for _, column := range cfg.Columns {
			if column.Key == removed {
				t.Fatalf("deprecated column %q remained after Normalize", removed)
			}
		}
		if _, exists := cfg.Settings.ColumnWidths[removed]; exists {
			t.Fatalf("deprecated column width %q remained after Normalize", removed)
		}
	}
	if cfg.Settings.ColumnWidths["name"] != 240 {
		t.Fatalf("unrelated width preference was lost: %+v", cfg.Settings.ColumnWidths)
	}
}

func TestEnsureExistsMigratesLegacyConfigWithNoveltyAtPosition13(t *testing.T) {
	legacy := DefaultConfig()
	legacy.Columns = make([]Column, 0, len(legacy.Columns)-1)
	for _, col := range DefaultConfig().Columns {
		if col.Key == noveltyColumnKey {
			continue
		}
		if col.Order > noveltyColumnOrder {
			col.Order--
		}
		if col.Key == "delivery" {
			col.Name = "Дата поставки пользователя"
		}
		legacy.Columns = append(legacy.Columns, col)
	}
	legacy.Settings.ColumnWidths = map[string]int{"name": 245}
	legacy.Normalize()

	path := filepath.Join(t.TempDir(), "config.json")
	legacyData, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatalf("marshal legacy config: %v", err)
	}
	if err := os.WriteFile(path, legacyData, 0o644); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	cfg, err := EnsureExists(path)
	if err != nil {
		t.Fatalf("ensure config: %v", err)
	}
	columns := cfg.AllColumnsSorted()
	if len(columns) != 25 {
		t.Fatalf("expected migrated config to have 25 columns, got %d", len(columns))
	}
	if columns[12].Key != noveltyColumnKey || columns[12].Order != 13 {
		t.Fatalf("expected migrated Новинка at position 13, got %+v", columns[12])
	}
	if columns[13].Key != "delivery" || columns[13].Order != 14 || columns[13].Name != "Дата поставки пользователя" {
		t.Fatalf("expected user's delivery column at position 14 without resetting its name, got %+v", columns[13])
	}
	if cfg.Settings.ColumnWidths["name"] != 245 {
		t.Fatalf("column width preference was lost: %+v", cfg.Settings.ColumnWidths)
	}

	storedData, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	var stored Config
	if err := json.Unmarshal(storedData, &stored); err != nil {
		t.Fatalf("unmarshal migrated config: %v", err)
	}
	storedColumns := stored.AllColumnsSorted()
	if len(storedColumns) != 25 {
		t.Fatalf("migrated config was not persisted with 25 columns: got %d", len(storedColumns))
	}
	if storedColumns[12].Key != noveltyColumnKey {
		t.Fatalf("migrated config was not persisted with prop_new at position 13: %+v", storedColumns[12])
	}
}


func TestEnsureExistsMigratesSubcategoryAfterCategoryAndPersists(t *testing.T) {
	legacy := DefaultConfig()
	legacy.Columns = make([]Column, 0, len(legacy.Columns)-1)
	for _, col := range DefaultConfig().Columns {
		if col.Key == subcategoryColumnKey {
			continue
		}
		if col.Order > subcategoryColumnOrder {
			col.Order--
		}
		if col.Key == "delivery" {
			col.Name = "Дата поставки пользователя"
		}
		legacy.Columns = append(legacy.Columns, col)
	}
	legacy.Settings.ColumnWidths = map[string]int{"name": 245}
	legacy.Normalize()

	path := filepath.Join(t.TempDir(), "config.json")
	legacyData, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatalf("marshal legacy config: %v", err)
	}
	if err := os.WriteFile(path, legacyData, 0o644); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	cfg, err := EnsureExists(path)
	if err != nil {
		t.Fatalf("ensure config: %v", err)
	}
	columns := cfg.AllColumnsSorted()
	if len(columns) != 25 {
		t.Fatalf("expected migrated config to have 25 columns, got %d", len(columns))
	}
	if columns[0].Key != "parentid_name1" || columns[1].Key != subcategoryColumnKey || columns[1].Name != "Название подкатегории" || columns[1].Order != 2 {
		t.Fatalf("subcategory was not inserted directly after category: %+v", columns[:2])
	}
	if columns[12].Key != noveltyColumnKey || columns[12].Order != 13 {
		t.Fatalf("novelty field did not retain its position after category migration: %+v", columns[12])
	}
	if columns[13].Key != "delivery" || columns[13].Order != 14 || columns[13].Name != "Дата поставки пользователя" {
		t.Fatalf("delivery setting was not preserved after migration: %+v", columns[13])
	}
	if cfg.Settings.ColumnWidths["name"] != 245 {
		t.Fatalf("column width preference was lost: %+v", cfg.Settings.ColumnWidths)
	}

	storedData, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated config: %v", err)
	}
	var stored Config
	if err := json.Unmarshal(storedData, &stored); err != nil {
		t.Fatalf("unmarshal migrated config: %v", err)
	}
	if len(stored.AllColumnsSorted()) != 25 || stored.AllColumnsSorted()[1].Key != subcategoryColumnKey {
		t.Fatalf("subcategory migration was not persisted: %+v", stored.AllColumnsSorted())
	}
}

func TestNameMappingsForSupplierOverridesSharedLists(t *testing.T) {
	cfg := Config{
		Columns:          []Column{{Order: 1, Key: "name", Name: "Наименование"}},
		CategoryMappings: []CategoryMapping{{Name: "Общая", Aliases: []string{"общ"}}},
		SupplierNameMappings: map[string]SupplierNameMappings{
			"ТД Комплект": {
				Categories: []CategoryMapping{{Name: "Своя", Aliases: []string{"свой"}}},
			},
		},
	}
	cfg.Normalize()

	categories, subcategories := cfg.NameMappingsFor("тд комплект")
	if len(categories) != 1 || categories[0].Name != "Своя" {
		t.Fatalf("supplier categories = %#v, want own list", categories)
	}
	if len(subcategories) != 0 {
		t.Fatalf("supplier subcategories = %#v, want empty own list", subcategories)
	}

	categories, _ = cfg.NameMappingsFor("Другой")
	if len(categories) != 1 || categories[0].Name != "Общая" {
		t.Fatalf("fallback categories = %#v, want shared list", categories)
	}
}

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

func TestDefaultConfigPlacesNoveltyAtPosition14(t *testing.T) {
	cfg := DefaultConfig()
	columns := cfg.AllColumnsSorted()
	if len(columns) != 27 {
		t.Fatalf("expected 27 default columns, got %d", len(columns))
	}
	if columns[13].Key != noveltyColumnKey || columns[13].Name != "Новинка" || columns[13].Order != 14 {
		t.Fatalf("expected Новинка at position 14, got %+v", columns[13])
	}
	if columns[14].Key != "delivery" || columns[14].Order != 15 {
		t.Fatalf("expected delivery immediately after novelty at position 15, got %+v", columns[14])
	}
	if columns[len(columns)-1].Key != "media_video" || columns[len(columns)-1].Order != 27 {
		t.Fatalf("expected media_video shifted to position 27, got %+v", columns[len(columns)-1])
	}
}

func TestEnsureExistsMigratesLegacyConfigWithNoveltyAtPosition14(t *testing.T) {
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
	if len(columns) != 27 {
		t.Fatalf("expected migrated config to have 27 columns, got %d", len(columns))
	}
	if columns[13].Key != noveltyColumnKey || columns[13].Order != 14 {
		t.Fatalf("expected migrated Новинка at position 14, got %+v", columns[13])
	}
	if columns[14].Key != "delivery" || columns[14].Order != 15 || columns[14].Name != "Дата поставки пользователя" {
		t.Fatalf("expected user's delivery column to shift to position 15 without resetting its name, got %+v", columns[14])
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
	if len(storedColumns) != 27 {
		t.Fatalf("migrated config was not persisted with 27 columns: got %d", len(storedColumns))
	}
	if storedColumns[13].Key != noveltyColumnKey {
		t.Fatalf("migrated config was not persisted with prop_new at position 14: %+v", storedColumns[13])
	}
}

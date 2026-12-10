package config

import (
	"encoding/json"
	"testing"
)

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

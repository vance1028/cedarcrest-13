package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestLoadConfigValid(t *testing.T) {
	body := `{
		"operator": "finance-alice",
		"pricing": {
			"labor_per_gram": 15.0,
			"brand_premium_rate": 0.1,
			"tax_rate": 0.13,
			"price_fluctuation_threshold": 0.02,
			"weight_tolerance": 0.1
		},
		"stores": ["store-001", "store-002"],
		"data_dir": "./data",
		"state_dir": "./state",
		"output_dir": "./output",
		"audit_log": "./state/audit.jsonl"
	}`
	cfg, err := Load(writeTemp(t, "config.json", body))
	if err != nil {
		t.Fatalf("expected valid load, got %v", err)
	}
	if cfg.Operator != "finance-alice" {
		t.Fatalf("operator = %q", cfg.Operator)
	}
	if cfg.Pricing.LaborPerGram != 15.0 {
		t.Fatalf("labor = %v", cfg.Pricing.LaborPerGram)
	}
	if len(cfg.Stores) != 2 {
		t.Fatalf("stores = %v", cfg.Stores)
	}
}

func TestLoadConfigInvalidJSON(t *testing.T) {
	path := writeTemp(t, "bad.json", "{not json")
	if _, err := Load(path); err == nil {
		t.Fatal("expected parse error, got nil")
	}
}

func TestConfigValidateRejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		mut  func(c Config) Config
	}{
		{"empty operator", func(c Config) Config { c.Operator = ""; return c }},
		{"tax too high", func(c Config) Config { c.Pricing.TaxRate = 2; return c }},
		{"tax negative", func(c Config) Config { c.Pricing.TaxRate = -0.1; return c }},
		{"negative premium", func(c Config) Config { c.Pricing.BrandPremiumRate = -1; return c }},
		{"zero threshold", func(c Config) Config { c.Pricing.PriceFluctuationThreshold = 0; return c }},
		{"no stores", func(c Config) Config { c.Stores = nil; return c }},
		{"duplicate store", func(c Config) Config { c.Stores = []string{"s1", "s1"}; return c }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.mut(Defaults())
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestDefaultsAndResolve(t *testing.T) {
	c := Defaults()
	c.Stores = []string{"store-001"} // stores are project-specific; supply one to validate.
	if err := c.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	if c.Pricing.TaxRate != 0.13 {
		t.Fatalf("default tax = %v", c.Pricing.TaxRate)
	}
	resolved := c.Resolve("/srv/app")
	if !strings.HasPrefix(resolved.DataDir, "/srv/app") {
		t.Fatalf("expected resolved data dir under base, got %q", resolved.DataDir)
	}
	// absolute paths are left untouched.
	abs := c.Resolve("")
	if abs.DataDir != c.DataDir {
		t.Fatalf("resolve with empty base should be identity, got %q", abs.DataDir)
	}
}

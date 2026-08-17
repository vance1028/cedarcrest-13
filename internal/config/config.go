// Package config loads, validates and defaults the tool configuration.
// Configuration is a plain JSON file so the project stays free of any
// external dependencies.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goldchain/pricer/internal/model"
)

// Config is the top-level configuration object.
type Config struct {
	Operator  string             `json:"operator"`
	Pricing   model.PricingRules `json:"pricing"`
	Stores    []string           `json:"stores"`
	DataDir   string             `json:"data_dir"`
	StateDir  string             `json:"state_dir"`
	OutputDir string             `json:"output_dir"`
	AuditLog  string             `json:"audit_log"`
}

// Defaults returns a configuration populated with sensible defaults.
// Callers may override individual fields from a JSON file on top of it.
func Defaults() Config {
	return Config{
		Operator:  "hq-finance",
		DataDir:   "./data",
		StateDir:  "./state",
		OutputDir: "./output",
		AuditLog:  "./state/audit.jsonl",
		Pricing: model.PricingRules{
			LaborPerGram:              12.0,
			BrandPremiumRate:          0.08,
			TaxRate:                   0.13,
			PriceFluctuationThreshold: 0.03,
			WeightTolerance:           0.05,
		},
	}
}

// Load reads a JSON configuration file from path and merges it on top of
// the defaults. The resulting configuration is validated before return.
func Load(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		return cfg, cfg.Validate()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read config %q: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// Validate checks the configuration for internal consistency.
func (c Config) Validate() error {
	if c.Operator == "" {
		return fmt.Errorf("operator must not be empty")
	}
	if c.Pricing.TaxRate < 0 || c.Pricing.TaxRate > 1 {
		return fmt.Errorf("tax_rate must be in [0,1], got %v", c.Pricing.TaxRate)
	}
	if c.Pricing.BrandPremiumRate < 0 {
		return fmt.Errorf("brand_premium_rate must be >= 0, got %v", c.Pricing.BrandPremiumRate)
	}
	if c.Pricing.LaborPerGram < 0 {
		return fmt.Errorf("labor_per_gram must be >= 0, got %v", c.Pricing.LaborPerGram)
	}
	if c.Pricing.PriceFluctuationThreshold <= 0 {
		return fmt.Errorf("price_fluctuation_threshold must be > 0, got %v", c.Pricing.PriceFluctuationThreshold)
	}
	if c.Pricing.WeightTolerance < 0 {
		return fmt.Errorf("weight_tolerance must be >= 0, got %v", c.Pricing.WeightTolerance)
	}
	if len(c.Stores) == 0 {
		return fmt.Errorf("at least one store must be configured")
	}
	seen := make(map[string]bool, len(c.Stores))
	for _, s := range c.Stores {
		if s == "" {
			return fmt.Errorf("store ids must not be empty")
		}
		if seen[s] {
			return fmt.Errorf("duplicate store id %q", s)
		}
		seen[s] = true
	}
	return nil
}

// Resolve returns a copy of the configuration with relative directory
// fields made absolute against base. It leaves empty fields unchanged.
func (c Config) Resolve(base string) Config {
	out := c
	out.DataDir = resolve(base, c.DataDir)
	out.StateDir = resolve(base, c.StateDir)
	out.OutputDir = resolve(base, c.OutputDir)
	out.AuditLog = resolve(base, c.AuditLog)
	return out
}

func resolve(base, p string) string {
	if p == "" {
		return p
	}
	if filepath.IsAbs(p) {
		return p
	}
	if base == "" {
		return p
	}
	resolved, err := filepath.Abs(filepath.Join(base, p))
	if err != nil {
		return p
	}
	return resolved
}

// Package input reads and validates the three daily input files: the
// benchmark gold price, the per-store sales & trade-in detail and the
// in-store inventory ledger. It also computes a content hash of the
// raw inputs used for idempotent execution.
package input

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goldchain/pricer/internal/model"
)

// Paths locates the three daily input files.
type Paths struct {
	GoldPrice string
	Sales     string
	Inventory string
}

// PathsForDate derives the conventional input file paths for a given
// business date under dataDir: <dataDir>/<date>_gold_price.json etc.
func PathsForDate(dataDir, date string) Paths {
	return Paths{
		GoldPrice: filepath.Join(dataDir, date+"_gold_price.json"),
		Sales:     filepath.Join(dataDir, date+"_sales.json"),
		Inventory: filepath.Join(dataDir, date+"_inventory.json"),
	}
}

// Read loads, parses and cross-validates the three inputs, returning a
// bundle whose SHA fingerprints the raw file bytes.
func Read(paths Paths) (model.InputBundle, error) {
	var bundle model.InputBundle

	goldRaw, err := os.ReadFile(paths.GoldPrice)
	if err != nil {
		return bundle, fmt.Errorf("read gold price %q: %w", paths.GoldPrice, err)
	}
	var gold model.GoldPrice
	if err := json.Unmarshal(goldRaw, &gold); err != nil {
		return bundle, fmt.Errorf("parse gold price %q: %w", paths.GoldPrice, err)
	}

	salesRaw, err := os.ReadFile(paths.Sales)
	if err != nil {
		return bundle, fmt.Errorf("read sales %q: %w", paths.Sales, err)
	}
	var sales []model.SaleRecord
	if err := json.Unmarshal(salesRaw, &sales); err != nil {
		return bundle, fmt.Errorf("parse sales %q: %w", paths.Sales, err)
	}

	invRaw, err := os.ReadFile(paths.Inventory)
	if err != nil {
		return bundle, fmt.Errorf("read inventory %q: %w", paths.Inventory, err)
	}
	var inv []model.Ornament
	if err := json.Unmarshal(invRaw, &inv); err != nil {
		return bundle, fmt.Errorf("parse inventory %q: %w", paths.Inventory, err)
	}

	if err := validate(gold, sales, inv); err != nil {
		return bundle, err
	}

	bundle.Gold = gold
	bundle.Sales = sales
	bundle.Inventory = inv
	bundle.SHA = hashInputs(goldRaw, salesRaw, invRaw)
	return bundle, nil
}

func validate(gold model.GoldPrice, sales []model.SaleRecord, inv []model.Ornament) error {
	if gold.PricePerGram <= 0 {
		return fmt.Errorf("gold price_per_gram must be > 0")
	}
	if gold.Date == "" {
		return fmt.Errorf("gold date must not be empty")
	}
	skus := make(map[string]bool, len(inv))
	for i, o := range inv {
		if o.SKU == "" {
			return fmt.Errorf("inventory[%d]: sku must not be empty", i)
		}
		if o.Weight <= 0 {
			return fmt.Errorf("inventory sku %q: weight must be > 0", o.SKU)
		}
		if o.StoreID == "" {
			return fmt.Errorf("inventory sku %q: store_id must not be empty", o.SKU)
		}
		if skus[o.SKU] {
			return fmt.Errorf("inventory sku %q: duplicate", o.SKU)
		}
		skus[o.SKU] = true
	}
	for i, s := range sales {
		if s.ID == "" {
			return fmt.Errorf("sales[%d]: id must not be empty", i)
		}
		if s.SKU == "" {
			return fmt.Errorf("sales[%d]: sku must not be empty", i)
		}
		if !skus[s.SKU] {
			return fmt.Errorf("sales[%d]: sku %q not found in inventory", i, s.SKU)
		}
		switch s.Type {
		case "sale", "trade_in":
		default:
			return fmt.Errorf("sales[%d]: type must be sale or trade_in, got %q", i, s.Type)
		}
	}
	return nil
}

// hashInputs produces a stable hex SHA-256 over the raw input bytes so
// that two runs over identical inputs share a fingerprint.
func hashInputs(parts ...[]byte) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write(p)
		h.Write([]byte{0x1f})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SHABytes reproduces the fingerprint computation for arbitrary content,
// exposed so tests can assert determinism without re-reading files.
func SHABytes(parts ...[]byte) string {
	return hashInputs(parts...)
}

// EncodeJSON is a small helper that pretty-marshals a value, used by the
// CLI when emitting reports and sheets.
func EncodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

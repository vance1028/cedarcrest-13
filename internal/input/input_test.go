package input

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/goldchain/pricer/internal/model"
)

func writeInput(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

const goldJSON = `{
	"date": "2026-08-17",
	"price_per_gram": 720.5,
	"currency": "CNY",
	"prev_close": 715.0
}`

const salesJSON = `[
	{"id":"S001","store_id":"store-001","sku":"SKU-001","date":"2026-08-17","weight":10.0,"price":9500,"type":"sale"},
	{"id":"T001","store_id":"store-002","sku":"SKU-002","date":"2026-08-17","weight":5.0,"price":4200,"type":"trade_in","trade_in_credit":800,"credit_booked":false}
]`

const invJSON = `[
	{"sku":"SKU-001","store_id":"store-001","brand":"AuStar","category":"necklace","weight":10.0,"purity":"9999","cost_base":7000,"current_list_price":9300,"status":"in_stock"},
	{"sku":"SKU-002","store_id":"store-002","brand":"GoldLeaf","category":"ring","weight":5.0,"purity":"999","cost_base":3500,"current_list_price":4100,"status":"in_stock"}
]`

func sampleBundle(t *testing.T) (Paths, string) {
	t.Helper()
	dir := t.TempDir()
	paths := Paths{
		GoldPrice: writeInput(t, dir, "g.json", goldJSON),
		Sales:     writeInput(t, dir, "s.json", salesJSON),
		Inventory: writeInput(t, dir, "i.json", invJSON),
	}
	return paths, dir
}

func TestReadInputsValid(t *testing.T) {
	paths, _ := sampleBundle(t)
	bundle, err := Read(paths)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if bundle.Gold.PricePerGram != 720.5 {
		t.Fatalf("gold price = %v", bundle.Gold.PricePerGram)
	}
	if len(bundle.Sales) != 2 {
		t.Fatalf("sales = %d", len(bundle.Sales))
	}
	if len(bundle.Inventory) != 2 {
		t.Fatalf("inventory = %d", len(bundle.Inventory))
	}
	if bundle.SHA == "" {
		t.Fatal("expected non-empty SHA")
	}
}

func TestReadInputsMissingFile(t *testing.T) {
	dir := t.TempDir()
	paths := Paths{
		GoldPrice: filepath.Join(dir, "missing.json"),
		Sales:     writeInput(t, dir, "s.json", salesJSON),
		Inventory: writeInput(t, dir, "i.json", invJSON),
	}
	if _, err := Read(paths); err == nil {
		t.Fatal("expected error for missing gold price file")
	}
}

func TestReadInputsValidationErrors(t *testing.T) {
	dir := t.TempDir()
	// sales references a SKU absent from inventory.
	badSales := `[{"id":"S9","store_id":"s1","sku":"NOPE","date":"2026-08-17","weight":1,"price":1,"type":"sale"}]`
	paths := Paths{
		GoldPrice: writeInput(t, dir, "g.json", goldJSON),
		Sales:     writeInput(t, dir, "s.json", badSales),
		Inventory: writeInput(t, dir, "i.json", invJSON),
	}
	if _, err := Read(paths); err == nil {
		t.Fatal("expected validation error for unknown sku")
	}
	// bad sale type
	badType := `[{"id":"S9","store_id":"s1","sku":"SKU-001","date":"2026-08-17","weight":1,"price":1,"type":"return"}]`
	paths.Sales = writeInput(t, dir, "s2.json", badType)
	if _, err := Read(paths); err == nil {
		t.Fatal("expected validation error for bad sale type")
	}
	// zero weight ornament
	badInv := `[{"sku":"SKU-Z","store_id":"s1","brand":"b","category":"c","weight":0,"purity":"999","current_list_price":1}]`
	paths.Inventory = writeInput(t, dir, "i2.json", badInv)
	paths.Sales = writeInput(t, dir, "s3.json", `[]`)
	if _, err := Read(paths); err == nil {
		t.Fatal("expected validation error for zero weight")
	}
}

func TestInputSHADeterministic(t *testing.T) {
	paths, _ := sampleBundle(t)
	b1, err := Read(paths)
	if err != nil {
		t.Fatalf("read1: %v", err)
	}
	b2, err := Read(paths)
	if err != nil {
		t.Fatalf("read2: %v", err)
	}
	if b1.SHA != b2.SHA {
		t.Fatalf("SHA not deterministic: %q vs %q", b1.SHA, b2.SHA)
	}
}

func TestInputSHAChangesOnEdit(t *testing.T) {
	paths, _ := sampleBundle(t)
	b1, _ := Read(paths)
	// rewrite the inventory with an extra gram and re-read.
	edited := `[{"sku":"SKU-001","store_id":"store-001","brand":"AuStar","category":"necklace","weight":10.5,"purity":"9999","cost_base":7000,"current_list_price":9300,"status":"in_stock"},{"sku":"SKU-002","store_id":"store-002","brand":"GoldLeaf","category":"ring","weight":5.0,"purity":"999","cost_base":3500,"current_list_price":4100,"status":"in_stock"}]`
	paths.Inventory = writeInput(t, filepath.Dir(paths.Inventory), "i_edit.json", edited)
	b2, _ := Read(paths)
	if b1.SHA == b2.SHA {
		t.Fatal("expected different SHA after editing inventory")
	}
}

func TestSHABytesStability(t *testing.T) {
	a := SHABytes([]byte("a"), []byte("b"))
	b := SHABytes([]byte("a"), []byte("b"))
	c := SHABytes([]byte("a"), []byte("c"))
	if a != b {
		t.Fatal("SHABytes not stable for equal inputs")
	}
	if a == c {
		t.Fatal("expected different hash for different inputs")
	}
}

func TestEncodeJSONRoundtrip(t *testing.T) {
	in := model.GoldPrice{Date: "2026-08-17", PricePerGram: 720, Currency: "CNY"}
	data, err := EncodeJSON(in)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("empty json")
	}
}

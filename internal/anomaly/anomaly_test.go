package anomaly

import (
	"testing"

	"github.com/goldchain/pricer/internal/model"
)

func rules() model.PricingRules {
	return model.PricingRules{
		LaborPerGram:              10,
		BrandPremiumRate:          0.1,
		TaxRate:                   0.13,
		PriceFluctuationThreshold: 0.03,
		WeightTolerance:           0.05,
	}
}

func inv() []model.Ornament {
	return []model.Ornament{
		{SKU: "A", StoreID: "s1", Weight: 10, CurrentListPrice: 9000},
		{SKU: "B", StoreID: "s2", Weight: 5, CurrentListPrice: 4100},
	}
}

func TestPriceFluctuationCritical(t *testing.T) {
	d := New(rules())
	gold := model.GoldPrice{PricePerGram: 750, PrevClose: 700}
	// delta = 50/700 = 7.1% > 3% threshold -> critical
	out := d.Detect(gold, nil, inv())
	if len(out) == 0 {
		t.Fatal("expected a price-fluctuation anomaly")
	}
	if out[0].Severity != model.SeverityCritical {
		t.Fatalf("severity = %v", out[0].Severity)
	}
	if out[0].Type != model.AnomalyPriceFluctuation {
		t.Fatalf("type = %v", out[0].Type)
	}
	if !Critical(out) {
		t.Fatal("Critical() should be true")
	}
}

func TestPriceFluctuationWithinThreshold(t *testing.T) {
	d := New(rules())
	gold := model.GoldPrice{PricePerGram: 705, PrevClose: 700}
	// delta ~0.7% < 3% -> no anomaly
	if out := d.PriceFluctuation(gold); len(out) != 0 {
		t.Fatalf("expected no fluctuation anomaly, got %v", out)
	}
}

func TestWeightMismatchWarning(t *testing.T) {
	d := New(rules())
	gold := model.GoldPrice{PricePerGram: 700, PrevClose: 700}
	sales := []model.SaleRecord{
		{ID: "S1", StoreID: "s1", SKU: "A", Weight: 11.0, Price: 9000, Type: "sale"},
	}
	out := d.Detect(gold, sales, inv())
	found := false
	for _, a := range out {
		if a.Type == model.AnomalyWeightMismatch {
			found = true
			if a.Severity != model.SeverityWarning {
				t.Fatalf("weight mismatch should be warning, got %v", a.Severity)
			}
		}
	}
	if !found {
		t.Fatal("expected weight mismatch anomaly (diff 1.0 > tolerance 0.05)")
	}
	if Critical(out) {
		t.Fatal("weight mismatch alone must not be critical")
	}
}

func TestTradeInUnrecorded(t *testing.T) {
	d := New(rules())
	gold := model.GoldPrice{PricePerGram: 700, PrevClose: 700}
	sales := []model.SaleRecord{
		{ID: "T1", StoreID: "s2", SKU: "B", Weight: 5.0, Price: 4200, Type: "trade_in", TradeInCredit: 800, CreditBooked: false},
	}
	out := d.Detect(gold, sales, inv())
	found := false
	for _, a := range out {
		if a.Type == model.AnomalyTradeInUnrecorded {
			found = true
		}
	}
	if !found {
		t.Fatal("expected trade-in credit unrecorded anomaly")
	}
	// when booked, the anomaly disappears.
	sales[0].CreditBooked = true
	out2 := d.Detect(gold, sales, inv())
	for _, a := range out2 {
		if a.Type == model.AnomalyTradeInUnrecorded {
			t.Fatal("should not flag a booked trade-in")
		}
	}
}

func TestNoAnomaliesCleanDay(t *testing.T) {
	d := New(rules())
	gold := model.GoldPrice{PricePerGram: 700, PrevClose: 702}
	sales := []model.SaleRecord{
		{ID: "S1", StoreID: "s1", SKU: "A", Weight: 10.0, Price: 9000, Type: "sale"},
		{ID: "T1", StoreID: "s2", SKU: "B", Weight: 5.0, Price: 4200, Type: "trade_in", TradeInCredit: 800, CreditBooked: true},
	}
	out := d.Detect(gold, sales, inv())
	if len(out) != 0 {
		t.Fatalf("expected clean day, got %v", out)
	}
	if Critical(out) || CountCritical(out) != 0 {
		t.Fatal("clean day should have zero criticals")
	}
}

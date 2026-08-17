package pricing

import (
	"math"
	"testing"

	"github.com/goldchain/pricer/internal/model"
)

func rules() model.PricingRules {
	return model.PricingRules{
		LaborPerGram:              10.0,
		BrandPremiumRate:          0.1,
		TaxRate:                   0.13,
		PriceFluctuationThreshold: 0.03,
		WeightTolerance:           0.05,
	}
}

func gold() model.GoldPrice {
	return model.GoldPrice{Date: "2026-08-17", PricePerGram: 700, PrevClose: 700, Currency: "CNY"}
}

func orn() model.Ornament {
	return model.Ornament{
		SKU: "SKU-1", StoreID: "s1", Brand: "Au", Category: "ring",
		Weight: 10, CostBase: 7000, CurrentListPrice: 9000,
	}
}

func TestPriceComputation(t *testing.T) {
	e := New(rules())
	s := e.Price(gold(), orn())
	// costBasis = 700*10 + 10*10 = 7100
	// pretax = 7100*1.1 = 7810
	// suggested = 7810*1.13 = 8825.3
	want := 7810 * 1.13
	if math.Abs(s.SuggestedPrice-want) > 0.01 {
		t.Fatalf("suggested = %v want %v", s.SuggestedPrice, want)
	}
	if s.Components.CostBasis != 7100 {
		t.Fatalf("costBasis = %v", s.Components.CostBasis)
	}
	if s.Components.MaterialCost != 7000 {
		t.Fatalf("material = %v", s.Components.MaterialCost)
	}
	if s.Components.LaborCost != 100 {
		t.Fatalf("labor = %v", s.Components.LaborCost)
	}
}

func TestPriceBreakdownComponents(t *testing.T) {
	e := New(rules())
	bd := e.Breakdown(gold(), orn())
	if bd.PremiumAmount != 710 {
		t.Fatalf("premium = %v want 710", bd.PremiumAmount)
	}
	if bd.TaxAmount != 7810*0.13 {
		t.Fatalf("tax = %v", bd.TaxAmount)
	}
	if bd.PretaxPrice != 7810 {
		t.Fatalf("pretax = %v", bd.PretaxPrice)
	}
}

func TestGrossProfitDelta(t *testing.T) {
	e := New(rules())
	s := e.Price(gold(), orn())
	// grossProfitOld = 9000/1.13 - 7100 = 7964.60 - 7100 = 864.60
	// grossProfitNew = 7810 - 7100 = 710
	// delta = 710 - 864.60 = -154.60
	wantOld := 9000.0/1.13 - 7100.0
	wantNew := 7810.0 - 7100.0
	if math.Abs(s.GrossProfitOld-wantOld) > 0.02 {
		t.Fatalf("grossProfitOld = %v want %v", s.GrossProfitOld, wantOld)
	}
	if math.Abs(s.GrossProfitNew-wantNew) > 0.02 {
		t.Fatalf("grossProfitNew = %v want %v", s.GrossProfitNew, wantNew)
	}
	if s.GrossProfitDelta >= 0 {
		t.Fatalf("expected negative delta (reprice lowers margin), got %v", s.GrossProfitDelta)
	}
}

func TestPriceAll(t *testing.T) {
	e := New(rules())
	inv := []model.Ornament{orn(), orn()}
	out := e.PriceAll(gold(), inv)
	if len(out) != 2 {
		t.Fatalf("len = %d", len(out))
	}
	if out[0].SKU != out[1].SKU || out[0].SuggestedPrice != out[1].SuggestedPrice {
		t.Fatal("PriceAll output inconsistent")
	}
}

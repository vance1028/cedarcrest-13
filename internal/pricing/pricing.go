// Package pricing implements the repricing engine. Given the day's
// benchmark gold price and a configured set of rules it recomputes the
// suggested listing price for every ornament and the gross-profit
// impact of adopting the new price versus the current list price.
package pricing

import (
	"math"

	"github.com/goldchain/pricer/internal/model"
)

// Engine recomputes listing prices from pricing rules.
type Engine struct {
	Rules model.PricingRules
}

// New builds an engine from the configured pricing rules.
func New(rules model.PricingRules) *Engine {
	return &Engine{Rules: rules}
}

// Price recomputes the suggested price for a single ornament.
//
//	costBasis   = baseGoldPrice*weight + laborPerGram*weight
//	pretaxPrice = costBasis * (1 + brandPremiumRate)
//	suggested   = pretaxPrice * (1 + taxRate)
//
// Gross profit is measured pre-tax against the current gold-cost basis
// so that the delta isolates the effect of the reprice itself:
//
//	grossProfit     = listPrice / (1 + taxRate) - costBasis
//	grossProfitDelta = grossProfitNew - grossProfitOld
func (e *Engine) Price(gold model.GoldPrice, o model.Ornament) model.PriceSuggestion {
	bd := e.Breakdown(gold, o)

	old := pretaxFromList(o.CurrentListPrice, e.Rules.TaxRate) - bd.CostBasis
	now := bd.PretaxPrice - bd.CostBasis

	return model.PriceSuggestion{
		SKU:              o.SKU,
		StoreID:          o.StoreID,
		Brand:            o.Brand,
		Category:         o.Category,
		Weight:           o.Weight,
		CurrentListPrice: o.CurrentListPrice,
		SuggestedPrice:   round2(bd.PretaxPrice * (1 + e.Rules.TaxRate)),
		GrossProfitOld:   round2(old),
		GrossProfitNew:   round2(now),
		GrossProfitDelta: round2(now - old),
		Components:       bd,
	}
}

// Breakdown computes the price component breakdown for an ornament
// without the gross-profit comparison.
func (e *Engine) Breakdown(gold model.GoldPrice, o model.Ornament) model.PriceBreakdown {
	material := gold.PricePerGram * o.Weight
	labor := e.Rules.LaborPerGram * o.Weight
	costBasis := material + labor
	premium := costBasis * e.Rules.BrandPremiumRate
	pretax := costBasis + premium
	tax := pretax * e.Rules.TaxRate
	return model.PriceBreakdown{
		MaterialCost:  round2(material),
		LaborCost:     round2(labor),
		CostBasis:     round2(costBasis),
		PremiumAmount: round2(premium),
		PretaxPrice:   round2(pretax),
		TaxAmount:     round2(tax),
	}
}

// PriceAll recomputes suggestions for every ornament in the inventory.
func (e *Engine) PriceAll(gold model.GoldPrice, inv []model.Ornament) []model.PriceSuggestion {
	out := make([]model.PriceSuggestion, 0, len(inv))
	for i := range inv {
		out = append(out, e.Price(gold, inv[i]))
	}
	return out
}

// pretaxFromList strips tax from an inclusive list price.
func pretaxFromList(listPrice, taxRate float64) float64 {
	if (1 + taxRate) == 0 {
		return listPrice
	}
	return listPrice / (1 + taxRate)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

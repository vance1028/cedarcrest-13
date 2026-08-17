// Package anomaly inspects the day's inputs against the configured rules
// and surfaces three categories of issue for the preview report:
//
//  1. price_fluctuation   - the day's benchmark gold price moved more
//     than the configured threshold versus the previous close (critical,
//     blocks dispatch unless forced).
//  2. weight_book_mismatch - a sales/trade-in recorded weight disagrees
//     with the inventory ledger weight beyond tolerance (warning).
//  3. tradein_credit_unrecorded - a trade-in deduction exists but was
//     not posted to the books (warning).
package anomaly

import (
	"fmt"

	"github.com/goldchain/pricer/internal/model"
)

// Detector holds the rules used to evaluate the day's inputs.
type Detector struct {
	Rules model.PricingRules
}

// New constructs a detector from pricing rules.
func New(rules model.PricingRules) *Detector {
	return &Detector{Rules: rules}
}

// Detect runs all anomaly checks and returns the full list. The order is
// deterministic: price fluctuation first (global), then per-sale checks
// in input order so replay and replay diffs are stable.
func (d *Detector) Detect(gold model.GoldPrice, sales []model.SaleRecord, inv []model.Ornament) []model.Anomaly {
	out := d.PriceFluctuation(gold)
	bySKU := indexInventory(inv)
	for i := range sales {
		out = append(out, d.checkSale(sales[i], bySKU)...)
	}
	return out
}

// PriceFluctuation reports a critical anomaly when the day's benchmark
// price moved more than the configured threshold versus the previous
// close.
func (d *Detector) PriceFluctuation(gold model.GoldPrice) []model.Anomaly {
	if gold.PrevClose <= 0 {
		return nil
	}
	delta := (gold.PricePerGram - gold.PrevClose) / gold.PrevClose
	if abs(delta) > d.Rules.PriceFluctuationThreshold {
		return []model.Anomaly{{
			Type:     model.AnomalyPriceFluctuation,
			Severity: model.SeverityCritical,
			Detail: fmt.Sprintf(
				"gold price moved %.2f%% (from %.2f to %.2f), threshold %.2f%%",
				delta*100, gold.PrevClose, gold.PricePerGram, d.Rules.PriceFluctuationThreshold*100,
			),
			Value: delta,
		}}
	}
	return nil
}

// checkSale evaluates the weight-mismatch and trade-in-credit checks for
// a single sale record against the inventory index.
func (d *Detector) checkSale(s model.SaleRecord, bySKU map[string]model.Ornament) []model.Anomaly {
	var out []model.Anomaly
	orn, found := bySKU[s.SKU]
	if found {
		diff := s.Weight - orn.Weight
		if abs(diff) > d.Rules.WeightTolerance {
			out = append(out, model.Anomaly{
				Type:     model.AnomalyWeightMismatch,
				Severity: model.SeverityWarning,
				SKU:      s.SKU,
				StoreID:  s.StoreID,
				Detail: fmt.Sprintf(
					"sale %s recorded weight %.4f vs ledger %.4f (diff %.4f, tolerance %.4f)",
					s.ID, s.Weight, orn.Weight, diff, d.Rules.WeightTolerance,
				),
				Value: diff,
			})
		}
	}
	if s.Type == "trade_in" && s.TradeInCredit > 0 && !s.CreditBooked {
		out = append(out, model.Anomaly{
			Type:     model.AnomalyTradeInUnrecorded,
			Severity: model.SeverityWarning,
			SKU:      s.SKU,
			StoreID:  s.StoreID,
			Detail: fmt.Sprintf(
				"trade-in %s has credit %.2f not posted to the books",
				s.ID, s.TradeInCredit,
			),
			Value: s.TradeInCredit,
		})
	}
	return out
}

// Critical reports whether any anomaly is critical (blocks dispatch).
func Critical(anomalies []model.Anomaly) bool {
	for _, a := range anomalies {
		if a.Severity == model.SeverityCritical {
			return true
		}
	}
	return false
}

// CountCritical returns the number of critical anomalies.
func CountCritical(anomalies []model.Anomaly) int {
	n := 0
	for _, a := range anomalies {
		if a.Severity == model.SeverityCritical {
			n++
		}
	}
	return n
}

func indexInventory(inv []model.Ornament) map[string]model.Ornament {
	m := make(map[string]model.Ornament, len(inv))
	for i := range inv {
		m[inv[i].SKU] = inv[i]
	}
	return m
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

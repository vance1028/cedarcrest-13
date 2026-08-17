// Package model defines the core domain types shared across the gold
// repricing pipeline: inputs (benchmark gold price, sales & trade-in
// detail, inventory ledger), pricing rules, computed suggestions,
// detected anomalies, per-store dispatch artifacts and durable run
// state used for idempotency, retry and replay.
package model

import "time"

// GoldPrice is the daily international benchmark gold price used as the
// material-cost basis for every ornament.
type GoldPrice struct {
	Date         string  `json:"date"`
	PricePerGram float64 `json:"price_per_gram"`
	Currency     string  `json:"currency"`
	PrevClose    float64 `json:"prev_close"`
}

// Ornament is a single gold ornament record from the in-store inventory
// ledger. BookedSaleID links the ornament to the sales/trade-in entry
// that has been posted to the books; an empty value means it is still
// fully in stock and no transaction has been booked against it.
type Ornament struct {
	SKU              string  `json:"sku"`
	StoreID          string  `json:"store_id"`
	Brand            string  `json:"brand"`
	Category         string  `json:"category"`
	Weight           float64 `json:"weight"`
	Purity           string  `json:"purity"`
	CostBase         float64 `json:"cost_base"`
	CurrentListPrice float64 `json:"current_list_price"`
	Status           string  `json:"status"`
	BookedSaleID     string  `json:"booked_sale_id,omitempty"`
}

// SaleRecord is a single sales or trade-in transaction for the day.
// Type is "sale" or "trade_in". For trade-ins, TradeInCredit is the
// deduction offered to the customer and CreditBooked records whether
// that deduction has been posted to the books.
type SaleRecord struct {
	ID            string  `json:"id"`
	StoreID       string  `json:"store_id"`
	SKU           string  `json:"sku"`
	Date          string  `json:"date"`
	Weight        float64 `json:"weight"`
	Price         float64 `json:"price"`
	Type          string  `json:"type"`
	TradeInCredit float64 `json:"trade_in_credit"`
	CreditBooked  bool    `json:"credit_booked"`
}

// PricingRules is the configured set of repricing parameters.
type PricingRules struct {
	LaborPerGram              float64 `json:"labor_per_gram"`
	BrandPremiumRate          float64 `json:"brand_premium_rate"`
	TaxRate                   float64 `json:"tax_rate"`
	PriceFluctuationThreshold float64 `json:"price_fluctuation_threshold"`
	WeightTolerance           float64 `json:"weight_tolerance"`
}

// PriceBreakdown records every component feeding the suggested price so
// the preview report is fully auditable.
type PriceBreakdown struct {
	MaterialCost  float64 `json:"material_cost"`
	LaborCost     float64 `json:"labor_cost"`
	CostBasis     float64 `json:"cost_basis"`
	PremiumAmount float64 `json:"premium_amount"`
	PretaxPrice   float64 `json:"pretax_price"`
	TaxAmount     float64 `json:"tax_amount"`
}

// PriceSuggestion is the recomputed listing recommendation for one
// ornament plus the gross-profit impact of switching to it.
type PriceSuggestion struct {
	SKU              string         `json:"sku"`
	StoreID          string         `json:"store_id"`
	Brand            string         `json:"brand"`
	Category         string         `json:"category"`
	Weight           float64        `json:"weight"`
	CurrentListPrice float64        `json:"current_list_price"`
	SuggestedPrice   float64        `json:"suggested_price"`
	GrossProfitOld   float64        `json:"gross_profit_old"`
	GrossProfitNew   float64        `json:"gross_profit_new"`
	GrossProfitDelta float64        `json:"gross_profit_delta"`
	Components       PriceBreakdown `json:"components"`
}

// AnomalyType enumerates the anomaly categories the detector can emit.
type AnomalyType string

const (
	AnomalyPriceFluctuation  AnomalyType = "price_fluctuation"
	AnomalyWeightMismatch    AnomalyType = "weight_book_mismatch"
	AnomalyTradeInUnrecorded AnomalyType = "tradein_credit_unrecorded"
)

// Severity distinguishes blocking anomalies from warnings.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityWarning  Severity = "warning"
)

// Anomaly is a single detected issue surfaced in the preview report.
type Anomaly struct {
	Type     AnomalyType `json:"type"`
	Severity Severity    `json:"severity"`
	SKU      string      `json:"sku,omitempty"`
	StoreID  string      `json:"store_id,omitempty"`
	Detail   string      `json:"detail"`
	Value    float64     `json:"value,omitempty"`
}

// PriceSheetItem is one row of a store's next-day price-adjustment sheet.
type PriceSheetItem struct {
	SKU            string  `json:"sku"`
	Brand          string  `json:"brand"`
	Category       string  `json:"category"`
	Weight         float64 `json:"weight"`
	SuggestedPrice float64 `json:"suggested_price"`
	OldPrice       float64 `json:"old_price"`
}

// PriceSheet is the per-store next-day adjustment sheet.
type PriceSheet struct {
	StoreID     string           `json:"store_id"`
	Date        string           `json:"date"`
	GeneratedAt time.Time        `json:"generated_at"`
	Items       []PriceSheetItem `json:"items"`
}

// InventoryTaskItem is one row of a store's closing inventory-count task.
type InventoryTaskItem struct {
	SKU      string  `json:"sku"`
	Brand    string  `json:"brand"`
	Category string  `json:"category"`
	Weight   float64 `json:"weight"`
}

// InventoryTask is the per-store reconciliation/count task.
type InventoryTask struct {
	StoreID string              `json:"store_id"`
	Date    string              `json:"date"`
	Items   []InventoryTaskItem `json:"items"`
}

// InputBundle is the parsed, validated bundle of the three daily inputs.
// SHA is a content hash of the raw inputs used for idempotency.
type InputBundle struct {
	Gold      GoldPrice    `json:"gold_price"`
	Sales     []SaleRecord `json:"sales"`
	Inventory []Ornament   `json:"inventory"`
	SHA       string       `json:"sha"`
}

// StoreDispatchStatus tracks per-store dispatch progress.
type StoreDispatchStatus string

const (
	StatusPending    StoreDispatchStatus = "pending"
	StatusGenerated  StoreDispatchStatus = "generated"
	StatusDispatched StoreDispatchStatus = "dispatched"
	StatusFailed     StoreDispatchStatus = "failed"
)

// StoreState is the dispatch state for a single store within a run.
type StoreState struct {
	StoreID             string              `json:"store_id"`
	PriceSheetStatus    StoreDispatchStatus `json:"price_sheet_status"`
	InventoryTaskStatus StoreDispatchStatus `json:"inventory_task_status"`
	RetryCount          int                 `json:"retry_count"`
	LastError           string              `json:"last_error,omitempty"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

// RunPhase is the high-level lifecycle phase of a run.
type RunPhase string

const (
	PhasePreview    RunPhase = "preview"
	PhaseDispatched RunPhase = "dispatched"
	PhaseCompleted  RunPhase = "completed"
	PhaseFailed     RunPhase = "failed"
)

// RunState is the durable, per-run state persisted to disk. It drives
// idempotency, per-store retry and replay.
type RunState struct {
	RunID           string                `json:"run_id"`
	Date            string                `json:"date"`
	Operator        string                `json:"operator"`
	Phase           RunPhase              `json:"phase"`
	InputSHA        string                `json:"input_sha"`
	StartedAt       time.Time             `json:"started_at"`
	CompletedAt     time.Time             `json:"completed_at,omitempty"`
	Stores          map[string]StoreState `json:"stores"`
	AnomalyCount    int                   `json:"anomaly_count"`
	CriticalCount   int                   `json:"critical_count"`
	SuggestionCount int                   `json:"suggestion_count"`
}

// AuditEntry is one append-only record in the audit log.
type AuditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Operator  string    `json:"operator"`
	Action    string    `json:"action"`
	RunID     string    `json:"run_id"`
	Date      string    `json:"date"`
	StoreID   string    `json:"store_id,omitempty"`
	Detail    string    `json:"detail"`
}

// PreviewReport is the output of the preview/rehearsal phase.
type PreviewReport struct {
	RunID         string            `json:"run_id"`
	Date          string            `json:"date"`
	Operator      string            `json:"operator"`
	GeneratedAt   time.Time         `json:"generated_at"`
	GoldPrice     GoldPrice         `json:"gold_price"`
	Suggestions   []PriceSuggestion `json:"suggestions"`
	Anomalies     []Anomaly         `json:"anomalies"`
	Passed        bool              `json:"passed"`
	AnomalyCount  int               `json:"anomaly_count"`
	CriticalCount int               `json:"critical_count"`
}

// NewRunState constructs a fresh run state with every configured store
// initialised to pending.
func NewRunState(runID, date, operator, inputSHA string, stores []string) RunState {
	storeMap := make(map[string]StoreState, len(stores))
	for _, id := range stores {
		storeMap[id] = StoreState{
			StoreID:             id,
			PriceSheetStatus:    StatusPending,
			InventoryTaskStatus: StatusPending,
		}
	}
	return RunState{
		RunID:     runID,
		Date:      date,
		Operator:  operator,
		Phase:     PhasePreview,
		InputSHA:  inputSHA,
		StartedAt: time.Now().UTC(),
		Stores:    storeMap,
	}
}

// AllDispatched reports whether every store has been fully dispatched.
func (s RunState) AllDispatched() bool {
	for _, st := range s.Stores {
		if st.PriceSheetStatus != StatusDispatched || st.InventoryTaskStatus != StatusDispatched {
			return false
		}
	}
	return true
}

// FailedStores returns the store IDs that are still in a failed state.
func (s RunState) FailedStores() []string {
	var failed []string
	for id, st := range s.Stores {
		if st.PriceSheetStatus == StatusFailed || st.InventoryTaskStatus == StatusFailed {
			failed = append(failed, id)
		}
	}
	return failed
}

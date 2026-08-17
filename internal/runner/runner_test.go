package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/goldchain/pricer/internal/config"
	"github.com/goldchain/pricer/internal/dispatch"
	"github.com/goldchain/pricer/internal/input"
	"github.com/goldchain/pricer/internal/model"
)

// failingFS is a FileWriter that records writes and can be toggled to
// fail MkdirAll for selected store ids, letting the runner tests simulate
// a single store's dispatch failure.
type failingFS struct {
	mu         sync.Mutex
	files      map[string][]byte
	failStores map[string]bool
	enabled    bool
}

func newFailingFS() *failingFS {
	return &failingFS{files: map[string][]byte{}, failStores: map[string]bool{}}
}

func (f *failingFS) MkdirAll(path string, _ os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enabled {
		base := filepath.Base(path)
		if f.failStores[base] {
			return os.ErrPermission
		}
	}
	return nil
}

func (f *failingFS) WriteFile(name string, data []byte, _ os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = data
	return nil
}

// setup builds a self-contained environment: config, three input files
// under a temp data dir, and a runner backed by a failingFS so tests can
// toggle per-store failures. fluct controls the gold price delta to
// trigger (or avoid) a critical price-fluctuation anomaly.
func setup(t *testing.T, fluct float64) (*Runner, *failingFS, config.Config, input.Paths, string) {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "output")
	auditLog := filepath.Join(stateDir, "audit.jsonl")
	os.MkdirAll(dataDir, 0o755)

	price := 720.0
	prev := 720.0 / (1 + fluct) // so delta == fluct
	gold := model.GoldPrice{Date: "2026-08-17", PricePerGram: price, PrevClose: prev, Currency: "CNY"}
	writeJSON(t, filepath.Join(dataDir, "2026-08-17_gold_price.json"), gold)

	inv := []model.Ornament{
		{SKU: "SKU-1", StoreID: "store-001", Brand: "AuStar", Category: "necklace", Weight: 10, Purity: "9999", CostBase: 7000, CurrentListPrice: 9300, Status: "in_stock"},
		{SKU: "SKU-2", StoreID: "store-002", Brand: "GoldLeaf", Category: "ring", Weight: 5, Purity: "999", CostBase: 3500, CurrentListPrice: 4100, Status: "in_stock"},
		{SKU: "SKU-3", StoreID: "store-003", Brand: "GoldLeaf", Category: "band", Weight: 3, Purity: "999", CostBase: 2100, CurrentListPrice: 2500, Status: "in_stock"},
	}
	writeJSON(t, filepath.Join(dataDir, "2026-08-17_inventory.json"), inv)

	sales := []model.SaleRecord{
		{ID: "S1", StoreID: "store-001", SKU: "SKU-1", Date: "2026-08-17", Weight: 10, Price: 9500, Type: "sale"},
		{ID: "T1", StoreID: "store-002", SKU: "SKU-2", Date: "2026-08-17", Weight: 5, Price: 4200, Type: "trade_in", TradeInCredit: 800, CreditBooked: true},
	}
	writeJSON(t, filepath.Join(dataDir, "2026-08-17_sales.json"), sales)

	cfg := config.Config{
		Operator:  "hq-finance",
		DataDir:   dataDir,
		StateDir:  stateDir,
		OutputDir: outDir,
		AuditLog:  auditLog,
		Stores:    []string{"store-001", "store-002", "store-003"},
		Pricing: model.PricingRules{
			LaborPerGram: 12, BrandPremiumRate: 0.08, TaxRate: 0.13,
			PriceFluctuationThreshold: 0.03, WeightTolerance: 0.05,
		},
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatalf("new runner: %v", err)
	}
	fs := newFailingFS()
	r.SetDispatcher(&dispatch.Dispatcher{FS: fs, OutputDir: outDir})
	paths := input.PathsForDate(dataDir, "2026-08-17")
	return r, fs, cfg, paths, root
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := input.EncodeJSON(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestApplyHappyPathAndIdempotent(t *testing.T) {
	r, fs, _, paths, _ := setup(t, 0.01) // 1% fluctuation < 3% threshold
	rid := "2026-08-17-hq-finance"

	res, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.State.Phase != model.PhaseCompleted {
		t.Fatalf("phase = %v want completed", res.State.Phase)
	}
	if !res.State.AllDispatched() {
		t.Fatal("expected all stores dispatched")
	}
	if len(fs.files) != 6 { // 3 stores x 2 files
		t.Fatalf("files = %d want 6", len(fs.files))
	}

	// Second apply with unchanged inputs must be an idempotent skip.
	res2, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != nil {
		t.Fatalf("apply2: %v", err)
	}
	if !res2.IdempotentSkip {
		t.Fatal("expected idempotent skip on second apply")
	}
	if res2.State.Phase != model.PhaseCompleted {
		t.Fatalf("phase2 = %v", res2.State.Phase)
	}
}

func TestApplyCriticalBlocksThenForce(t *testing.T) {
	r, _, _, paths, _ := setup(t, 0.10) // 10% fluctuation > 3% -> critical
	rid := "2026-08-17-hq-finance"

	res, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != ErrCriticalAnomalies {
		t.Fatalf("expected ErrCriticalAnomalies, got %v", err)
	}
	if !res.Blocked {
		t.Fatal("expected blocked=true")
	}
	if res.State.Phase != model.PhaseFailed {
		t.Fatalf("phase = %v want failed", res.State.Phase)
	}

	// Force dispatch should proceed despite critical anomaly.
	res2, err := r.Apply(context.Background(), rid, "2026-08-17", paths, true)
	if err != nil {
		t.Fatalf("forced apply: %v", err)
	}
	if res2.State.Phase != model.PhaseCompleted {
		t.Fatalf("forced phase = %v want completed", res2.State.Phase)
	}
}

func TestApplyPartialFailureAndRetryStore(t *testing.T) {
	r, fs, _, paths, _ := setup(t, 0.01)
	rid := "2026-08-17-hq-finance"

	// Make store-002 fail at dispatch time.
	fs.enabled = true
	fs.failStores["store-002"] = true

	res, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.State.Phase != model.PhaseFailed {
		t.Fatalf("phase = %v want failed", res.State.Phase)
	}
	failed := res.State.FailedStores()
	if len(failed) != 1 || failed[0] != "store-002" {
		t.Fatalf("failed stores = %v", failed)
	}
	// store-001 and store-003 succeeded: 2 stores x 2 files = 4 files.
	if got := countDispatchedFiles(fs); got != 4 {
		t.Fatalf("files = %d want 4", got)
	}

	// Fix the filesystem and retry only store-002.
	fs.enabled = false
	state, err := r.RetryStore(context.Background(), rid, "store-002", paths)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if state.Phase != model.PhaseCompleted {
		t.Fatalf("phase after retry = %v want completed", state.Phase)
	}
	st := state.Stores["store-002"]
	if st.PriceSheetStatus != model.StatusDispatched || st.RetryCount < 1 {
		t.Fatalf("store-002 state = %+v", st)
	}
	// Now 6 files total.
	if got := countDispatchedFiles(fs); got != 6 {
		t.Fatalf("files after retry = %d want 6", got)
	}
}

func TestResumeAfterPartialFailureRetriesOnlyFailed(t *testing.T) {
	r, fs, _, paths, _ := setup(t, 0.01)
	rid := "2026-08-17-hq-finance"

	fs.enabled = true
	fs.failStores["store-002"] = true
	res, _ := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if res.State.Phase != model.PhaseFailed {
		t.Fatalf("phase = %v", res.State.Phase)
	}
	before := countDispatchedFiles(fs)

	// A second Apply with the same inputs (not yet completed) resumes and
	// retries only the failed store once the filesystem is fixed.
	fs.enabled = false
	res2, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != nil {
		t.Fatalf("resume apply: %v", err)
	}
	if res2.State.Phase != model.PhaseCompleted {
		t.Fatalf("phase = %v want completed", res2.State.Phase)
	}
	// Only store-002's 2 files should have been added (4 -> 6).
	after := countDispatchedFiles(fs)
	if after != before+2 {
		t.Fatalf("files before=%d after=%d (expected +2)", before, after)
	}
}

func TestPreviewDoesNotDispatch(t *testing.T) {
	r, fs, _, paths, _ := setup(t, 0.01)
	rid := "2026-08-17-hq-finance"

	report, err := r.Preview(context.Background(), rid, "2026-08-17", paths)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(report.Suggestions) != 3 {
		t.Fatalf("suggestions = %d want 3", len(report.Suggestions))
	}
	if !report.Passed {
		t.Fatal("clean day should pass")
	}
	if got := countDispatchedFiles(fs); got != 0 {
		t.Fatalf("preview must not dispatch, files = %d", got)
	}
}

func TestReplayAfterApply(t *testing.T) {
	r, _, _, paths, _ := setup(t, 0.01)
	rid := "2026-08-17-hq-finance"
	if _, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false); err != nil {
		t.Fatalf("apply: %v", err)
	}

	rr, err := r.Replay("2026-08-17")
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	// Exactly one real run state; the preview report JSON that also lives
	// in the state dir must not be counted as a run state.
	if len(rr.States) != 1 {
		t.Fatalf("states = %d want 1 (preview report must be excluded)", len(rr.States))
	}
	for _, st := range rr.States {
		if st.Phase == "" || st.RunID == "" {
			t.Fatalf("replay returned a non-state entry: %+v", st)
		}
	}
	if len(rr.Log) == 0 {
		t.Fatal("expected audit log entries")
	}
	if rr.Summary.Actions["preview"] == 0 {
		t.Fatalf("expected preview action in summary, got %+v", rr.Summary.Actions)
	}
	hasDispatched := false
	for action := range rr.Summary.Actions {
		if strings.HasPrefix(action, "dispatch") || action == "apply" {
			hasDispatched = true
		}
	}
	if !hasDispatched {
		t.Fatalf("expected a dispatch/apply action in summary, got %+v", rr.Summary.Actions)
	}
}

func TestApplyReRunsOnInputChange(t *testing.T) {
	r, _, cfg, paths, _ := setup(t, 0.01)
	rid := "2026-08-17-hq-finance"

	res, _ := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if res.State.Phase != model.PhaseCompleted {
		t.Fatalf("phase = %v", res.State.Phase)
	}

	// Mutate the inventory (extra ornament) -> different SHA -> not idempotent.
	inv := []model.Ornament{
		{SKU: "SKU-1", StoreID: "store-001", Brand: "AuStar", Category: "necklace", Weight: 10, Purity: "9999", CostBase: 7000, CurrentListPrice: 9300, Status: "in_stock"},
		{SKU: "SKU-2", StoreID: "store-002", Brand: "GoldLeaf", Category: "ring", Weight: 5, Purity: "999", CostBase: 3500, CurrentListPrice: 4100, Status: "in_stock"},
		{SKU: "SKU-3", StoreID: "store-003", Brand: "GoldLeaf", Category: "band", Weight: 3, Purity: "999", CostBase: 2100, CurrentListPrice: 2500, Status: "in_stock"},
		{SKU: "SKU-4", StoreID: "store-001", Brand: "AuStar", Category: "earring", Weight: 2, Purity: "9999", CostBase: 1400, CurrentListPrice: 1900, Status: "in_stock"},
	}
	writeJSON(t, filepath.Join(cfg.DataDir, "2026-08-17_inventory.json"), inv)

	res2, err := r.Apply(context.Background(), rid, "2026-08-17", paths, false)
	if err != nil {
		t.Fatalf("apply after change: %v", err)
	}
	if res2.IdempotentSkip {
		t.Fatal("changed inputs must not be idempotent-skip")
	}
	if res2.State.SuggestionCount != 4 {
		t.Fatalf("suggestions = %d want 4", res2.State.SuggestionCount)
	}
}

func countDispatchedFiles(fs *failingFS) int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := 0
	for name := range fs.files {
		if strings.HasSuffix(name, "_price_sheet.json") || strings.HasSuffix(name, "_inventory_task.json") {
			n++
		}
	}
	return n
}

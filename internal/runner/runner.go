// Package runner orchestrates the daily repricing pipeline: load inputs,
// compute suggestions and anomalies (preview), and on success dispatch
// per-store price sheets and inventory tasks. It is idempotent (a
// completed run with unchanged inputs is short-circuited), supports
// per-store retry of failed dispatches, and writes every action to the
// append-only audit log for per-day replay.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/goldchain/pricer/internal/anomaly"
	"github.com/goldchain/pricer/internal/audit"
	"github.com/goldchain/pricer/internal/config"
	"github.com/goldchain/pricer/internal/dispatch"
	"github.com/goldchain/pricer/internal/input"
	"github.com/goldchain/pricer/internal/model"
	"github.com/goldchain/pricer/internal/pricing"
)

// Sentinel errors surfaced to the caller / CLI.
var (
	ErrCriticalAnomalies = errors.New("critical anomalies present; preview did not pass")
	ErrAlreadyCompleted  = errors.New("run already completed with unchanged inputs")
)

// ApplyResult is the outcome of an Apply run.
type ApplyResult struct {
	Report         model.PreviewReport
	State          model.RunState
	IdempotentSkip bool
	Blocked        bool
	FailedStores   []string
}

// ReplayResult is the outcome of a Replay query.
type ReplayResult struct {
	Date    string
	States  []model.RunState
	Log     []model.AuditEntry
	Summary audit.ReplaySummary
}

// Runner wires together the pricing engine, anomaly detector, dispatcher
// and audit logger.
type Runner struct {
	cfg      config.Config
	pricing  *pricing.Engine
	detector *anomaly.Detector
	audit    *audit.Logger
	dispatch *dispatch.Dispatcher
}

// New builds a Runner from a validated configuration.
func New(cfg config.Config) (*Runner, error) {
	logger, err := audit.New(cfg.AuditLog)
	if err != nil {
		return nil, err
	}
	return &Runner{
		cfg:      cfg,
		pricing:  pricing.New(cfg.Pricing),
		detector: anomaly.New(cfg.Pricing),
		audit:    logger,
		dispatch: dispatch.New(cfg.OutputDir),
	}, nil
}

// Config returns the runner's configuration.
func (r *Runner) Config() config.Config { return r.cfg }

// Audit returns the audit logger (mainly for tests / inspection).
func (r *Runner) Audit() *audit.Logger { return r.audit }

// Dispatcher returns the dispatcher (for tests / inspection).
func (r *Runner) Dispatcher() *dispatch.Dispatcher { return r.dispatch }

// SetDispatcher replaces the dispatcher. Used by tests to inject a
// failing filesystem; production code never calls this.
func (r *Runner) SetDispatcher(d *dispatch.Dispatcher) { r.dispatch = d }

// Preview computes suggestions and anomalies without dispatching. It
// writes the preview report to <stateDir>/<runID>_preview.json and
// records a preview audit entry. It does not mutate run state beyond an
// initial preview-phase state file.
func (r *Runner) Preview(ctx context.Context, runID, date string, paths input.Paths) (model.PreviewReport, error) {
	bundle, err := input.Read(paths)
	if err != nil {
		return model.PreviewReport{}, err
	}
	return r.buildPreview(ctx, runID, date, bundle)
}

func (r *Runner) buildPreview(ctx context.Context, runID, date string, bundle model.InputBundle) (model.PreviewReport, error) {
	if err := ctx.Err(); err != nil {
		return model.PreviewReport{}, err
	}
	suggestions := r.pricing.PriceAll(bundle.Gold, bundle.Inventory)
	anomalies := r.detector.Detect(bundle.Gold, bundle.Sales, bundle.Inventory)
	report := model.PreviewReport{
		RunID:         runID,
		Date:          date,
		Operator:      r.cfg.Operator,
		GeneratedAt:   time.Now().UTC(),
		GoldPrice:     bundle.Gold,
		Suggestions:   suggestions,
		Anomalies:     anomalies,
		CriticalCount: anomaly.CountCritical(anomalies),
		AnomalyCount:  len(anomalies),
		Passed:        !anomaly.Critical(anomalies),
	}
	if err := r.writePreview(report); err != nil {
		return report, fmt.Errorf("write preview: %w", err)
	}
	state := model.NewRunState(runID, date, r.cfg.Operator, bundle.SHA, r.cfg.Stores)
	state.AnomalyCount = len(anomalies)
	state.CriticalCount = report.CriticalCount
	state.SuggestionCount = len(suggestions)
	if err := audit.SaveState(r.cfg.StateDir, state); err != nil {
		return report, fmt.Errorf("save preview state: %w", err)
	}
	r.log(runID, date, "", "preview",
		fmt.Sprintf("%d suggestions, %d anomalies (%d critical)", len(suggestions), len(anomalies), report.CriticalCount))
	return report, nil
}

// Apply runs the full pipeline: preview then dispatch. It is idempotent:
// if a completed run with the same input fingerprint exists, it returns
// early. If a previous attempt left some stores failed, only the failed
// stores are retried.
func (r *Runner) Apply(ctx context.Context, runID, date string, paths input.Paths, force bool) (ApplyResult, error) {
	bundle, err := input.Read(paths)
	if err != nil {
		return ApplyResult{}, err
	}

	existing, loadErr := audit.LoadState(r.cfg.StateDir, runID)
	if loadErr == nil && existing.Phase == model.PhaseCompleted && existing.InputSHA == bundle.SHA {
		r.log(runID, date, "", "idempotent_skip", "run already completed with unchanged inputs")
		return ApplyResult{State: existing, IdempotentSkip: true}, nil
	}

	res := ApplyResult{}
	if loadErr == nil && existing.RunID != "" {
		// Resume a prior attempt: keep its per-store state so only failed
		// stores are retried, but refresh the input fingerprint.
		res.State = r.resume(ctx, runID, date, existing, bundle, force)
	} else {
		res.State, res.Blocked, res.Report, err = r.freshApply(ctx, runID, date, bundle, force)
		if err != nil {
			return res, err
		}
	}
	if res.Blocked {
		r.log(runID, date, "", "preview_blocked", "critical anomalies present; dispatch skipped")
		return res, ErrCriticalAnomalies
	}
	res.FailedStores = res.State.FailedStores()
	r.log(runID, date, "", "apply",
		fmt.Sprintf("phase=%s dispatched=%v failed=%v", res.State.Phase, !res.State.AllDispatched() == false, len(res.FailedStores)))
	return res, nil
}

// freshApply performs preview + dispatch for a run with no prior state.
func (r *Runner) freshApply(ctx context.Context, runID, date string, bundle model.InputBundle, force bool) (model.RunState, bool, model.PreviewReport, error) {
	report, err := r.buildPreview(ctx, runID, date, bundle)
	if err != nil {
		return model.RunState{}, false, model.PreviewReport{}, err
	}
	if !force && !report.Passed {
		state, _ := audit.LoadState(r.cfg.StateDir, runID)
		state.Phase = model.PhaseFailed
		_ = audit.SaveState(r.cfg.StateDir, state)
		return state, true, report, nil
	}
	state, _ := audit.LoadState(r.cfg.StateDir, runID)
	state = r.dispatchStores(ctx, state, date, bundle)
	if state.AllDispatched() {
		state.Phase = model.PhaseCompleted
		state.CompletedAt = time.Now().UTC()
	} else {
		state.Phase = model.PhaseFailed
	}
	if err := audit.SaveState(r.cfg.StateDir, state); err != nil {
		return state, false, report, fmt.Errorf("save state: %w", err)
	}
	return state, false, report, nil
}

// resume retries only the failed stores of a prior attempt. It does not
// recompute the preview unless the input fingerprint changed, in which
// case it behaves like a fresh apply.
func (r *Runner) resume(ctx context.Context, runID, date string, existing model.RunState, bundle model.InputBundle, force bool) model.RunState {
	if existing.InputSHA != bundle.SHA {
		r.log(runID, date, "", "input_changed", "inputs changed since last attempt; re-running full preview+dispatch")
		state, _, _, _ := r.freshApply(ctx, runID, date, bundle, force)
		return state
	}
	state := existing
	state.InputSHA = bundle.SHA
	failed := state.FailedStores()
	if len(failed) == 0 {
		// Nothing failed but phase was not completed; re-dispatch all.
		state = r.dispatchStores(ctx, state, date, bundle)
	} else {
		byStore := groupByStore(r.pricing.PriceAll(bundle.Gold, bundle.Inventory))
		for _, storeID := range failed {
			if err := ctx.Err(); err != nil {
				break
			}
			r.retryOne(ctx, &state, date, storeID, byStore[storeID])
		}
	}
	if state.AllDispatched() {
		state.Phase = model.PhaseCompleted
		state.CompletedAt = time.Now().UTC()
	} else {
		state.Phase = model.PhaseFailed
	}
	_ = audit.SaveState(r.cfg.StateDir, state)
	return state
}

// dispatchStores dispatches every store concurrently and folds the
// results into the run state.
func (r *Runner) dispatchStores(ctx context.Context, state model.RunState, date string, bundle model.InputBundle) model.RunState {
	suggestions := r.pricing.PriceAll(bundle.Gold, bundle.Inventory)
	byStore := groupByStore(suggestions)
	results := r.dispatch.DispatchAll(ctx, date, byStore)
	for _, res := range results {
		st := state.Stores[res.StoreID]
		if res.Skipped {
			st.PriceSheetStatus = model.StatusDispatched
			st.InventoryTaskStatus = model.StatusDispatched
			st.LastError = ""
		} else if res.Err != nil {
			st.PriceSheetStatus = model.StatusFailed
			st.InventoryTaskStatus = model.StatusFailed
			st.LastError = res.Err.Error()
			st.RetryCount++
			r.log(state.RunID, date, res.StoreID, "dispatch_failed", res.Err.Error())
		} else {
			st.PriceSheetStatus = model.StatusDispatched
			st.InventoryTaskStatus = model.StatusDispatched
			st.LastError = ""
			r.log(state.RunID, date, res.StoreID, "dispatched", "price sheet + inventory task written")
		}
		st.UpdatedAt = time.Now().UTC()
		state.Stores[res.StoreID] = st
	}
	if state.AllDispatched() {
		state.Phase = model.PhaseCompleted
	} else {
		state.Phase = model.PhaseFailed
	}
	return state
}

// RetryStore re-dispatches a single store within an existing run.
func (r *Runner) RetryStore(ctx context.Context, runID, storeID string, paths input.Paths) (model.RunState, error) {
	state, err := audit.LoadState(r.cfg.StateDir, runID)
	if err != nil {
		return model.RunState{}, fmt.Errorf("load state for retry: %w", err)
	}
	bundle, err := input.Read(paths)
	if err != nil {
		return state, err
	}
	byStore := groupByStore(r.pricing.PriceAll(bundle.Gold, bundle.Inventory))
	if err := r.retryOne(ctx, &state, state.Date, storeID, byStore[storeID]); err != nil {
		return state, err
	}
	if state.AllDispatched() {
		state.Phase = model.PhaseCompleted
		state.CompletedAt = time.Now().UTC()
	}
	if err := audit.SaveState(r.cfg.StateDir, state); err != nil {
		return state, fmt.Errorf("save state after retry: %w", err)
	}
	r.log(runID, state.Date, storeID, "retry", "manual retry of single store")
	return state, nil
}

func (r *Runner) retryOne(ctx context.Context, state *model.RunState, date, storeID string, suggestions []model.PriceSuggestion) error {
	_, _, err := r.dispatch.Retry(ctx, date, storeID, suggestions)
	st := state.Stores[storeID]
	if err != nil {
		st.PriceSheetStatus = model.StatusFailed
		st.InventoryTaskStatus = model.StatusFailed
		st.LastError = err.Error()
		st.RetryCount++
		st.UpdatedAt = time.Now().UTC()
		state.Stores[storeID] = st
		return err
	}
	st.PriceSheetStatus = model.StatusDispatched
	st.InventoryTaskStatus = model.StatusDispatched
	st.LastError = ""
	st.UpdatedAt = time.Now().UTC()
	state.Stores[storeID] = st
	return nil
}

// Replay reconstructs the day's activity from the audit log and the
// persisted run states.
func (r *Runner) Replay(date string) (ReplayResult, error) {
	entries, err := audit.Replay(r.cfg.AuditLog, date)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return ReplayResult{}, err
		}
		entries = nil
	}
	states, err := audit.LoadStatesForDate(r.cfg.StateDir, date)
	if err != nil {
		return ReplayResult{}, err
	}
	return ReplayResult{
		Date:    date,
		States:  states,
		Log:     entries,
		Summary: audit.Summarize(entries, date),
	}, nil
}

func (r *Runner) writePreview(report model.PreviewReport) error {
	if err := os.MkdirAll(r.cfg.StateDir, 0o755); err != nil {
		return err
	}
	data, err := input.EncodeJSON(report)
	if err != nil {
		return err
	}
	path := filepath.Join(r.cfg.StateDir, report.RunID+"_preview.json")
	return os.WriteFile(path, data, 0o644)
}

func (r *Runner) log(runID, date, storeID, action, detail string) {
	_ = r.audit.Append(model.AuditEntry{
		Operator: r.cfg.Operator,
		Action:   action,
		RunID:    runID,
		Date:     date,
		StoreID:  storeID,
		Detail:   detail,
	})
}

// groupByStore partitions suggestions by store id.
func groupByStore(suggestions []model.PriceSuggestion) map[string][]model.PriceSuggestion {
	m := make(map[string][]model.PriceSuggestion)
	for i := range suggestions {
		s := suggestions[i]
		m[s.StoreID] = append(m[s.StoreID], s)
	}
	return m
}

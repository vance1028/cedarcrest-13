// Command goldpricer is the chain-gold-store daily repricing CLI.
//
// It reads the day's benchmark gold price, per-store sales & trade-in
// detail and the inventory ledger, runs a preview (suggested prices +
// anomalies) and, on success, dispatches next-day price-adjustment
// sheets and inventory-count tasks per store. Runs are idempotent,
// failed stores can be retried individually and the whole day can be
// replayed for reconciliation.
//
// Usage examples:
//
//	goldpricer -config config.json -mode preview  -date 2026-08-17
//	goldpricer -config config.json -mode apply    -date 2026-08-17
//	goldpricer -config config.json -mode retry    -run-id 2026-08-17-hq-finance -store store-002
//	goldpricer -config config.json -mode replay   -date 2026-08-17
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/goldchain/pricer/internal/config"
	"github.com/goldchain/pricer/internal/input"
	"github.com/goldchain/pricer/internal/runner"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "goldpricer: error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("goldpricer", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		cfgPath  = fs.String("config", "config.json", "path to JSON configuration")
		mode     = fs.String("mode", "apply", "preview|apply|retry|replay")
		date     = fs.String("date", "", "business date YYYY-MM-DD (defaults to today UTC)")
		operator = fs.String("operator", "", "override configured operator")
		runID    = fs.String("run-id", "", "run id (defaults to <date>-<operator>)")
		store    = fs.String("store", "", "store id for retry mode")
		force    = fs.Bool("force", false, "force dispatch even with critical anomalies")
		dataDir  = fs.String("data-dir", "", "override configured data directory")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if *operator != "" {
		cfg.Operator = *operator
	}
	if *dataDir != "" {
		cfg.DataDir = *dataDir
	}

	bizDate := *date
	if bizDate == "" {
		bizDate = time.Now().UTC().Format("2006-01-02")
	}
	rid := *runID
	if rid == "" {
		rid = bizDate + "-" + cfg.Operator
	}

	r, err := runner.New(cfg)
	if err != nil {
		return err
	}
	ctx := context.Background()

	switch strings.ToLower(*mode) {
	case "preview":
		paths := input.PathsForDate(cfg.DataDir, bizDate)
		report, err := r.Preview(ctx, rid, bizDate, paths)
		if err != nil {
			return err
		}
		return emit(report)

	case "apply":
		paths := input.PathsForDate(cfg.DataDir, bizDate)
		res, err := r.Apply(ctx, rid, bizDate, paths, *force)
		out := map[string]any{
			"run_id":           rid,
			"date":             bizDate,
			"phase":            res.State.Phase,
			"idempotent_skip":  res.IdempotentSkip,
			"blocked":          res.Blocked,
			"failed_stores":    res.FailedStores,
			"suggestion_count": res.State.SuggestionCount,
			"anomaly_count":    res.State.AnomalyCount,
			"critical_count":   res.State.CriticalCount,
			"stores":           res.State.Stores,
		}
		if res.IdempotentSkip {
			out["message"] = "run already completed with unchanged inputs"
		}
		if res.Blocked {
			out["message"] = "preview blocked by critical anomalies; use -force to dispatch anyway"
		}
		_ = emit(out)
		if err != nil && !res.Blocked {
			return err
		}
		return nil

	case "retry":
		if *store == "" {
			return fmt.Errorf("retry mode requires -store")
		}
		rid, retryDate, err := resolveRetry(*runID, rid, bizDate)
		if err != nil {
			return err
		}
		paths := input.PathsForDate(cfg.DataDir, retryDate)
		state, err := r.RetryStore(ctx, rid, *store, paths)
		out := map[string]any{
			"run_id":      rid,
			"store":       *store,
			"phase":       state.Phase,
			"store_state": state.Stores[*store],
		}
		if err != nil {
			out["error"] = err.Error()
		}
		_ = emit(out)
		return nil

	case "replay":
		rr, err := r.Replay(bizDate)
		if err != nil {
			return err
		}
		return emit(rr)

	default:
		return fmt.Errorf("unknown mode %q (want preview|apply|retry|replay)", *mode)
	}
}

// resolveRetry determines the run id and business date for a retry call.
// The date may be supplied explicitly; otherwise it is taken from the
// first 10 characters of the run id when those look like YYYY-MM-DD.
func resolveRetry(explicitRunID, defaultRunID, bizDate string) (string, string, error) {
	rid := defaultRunID
	if explicitRunID != "" {
		rid = explicitRunID
	}
	retryDate := bizDate
	if retryDate == "" && len(rid) >= 10 {
		candidate := rid[:10]
		if looksLikeDate(candidate) {
			retryDate = candidate
		}
	}
	if retryDate == "" {
		return rid, "", fmt.Errorf("retry mode requires -date or a run-id starting with YYYY-MM-DD")
	}
	return rid, retryDate, nil
}

func looksLikeDate(s string) bool {
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func emit(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

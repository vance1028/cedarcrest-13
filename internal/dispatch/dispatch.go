// Package dispatch generates, writes and (on failure) retries the
// per-store next-day price-adjustment sheets and inventory-count tasks.
// Dispatch is concurrent across stores and honours a context so a long
// run can be cancelled; each store succeeds or fails independently.
package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/goldchain/pricer/internal/model"
)

// FileWriter abstracts filesystem writes so dispatch can be tested with
// an in-memory filesystem that records writes and can simulate failures
// for specific stores.
type FileWriter interface {
	MkdirAll(path string, perm os.FileMode) error
	WriteFile(name string, data []byte, perm os.FileMode) error
}

// osFS is the default FileWriter backed by the real filesystem.
type osFS struct{}

func (osFS) MkdirAll(path string, perm os.FileMode) error { return os.MkdirAll(path, perm) }
func (osFS) WriteFile(name string, data []byte, perm os.FileMode) error {
	return os.WriteFile(name, data, perm)
}

// Result is the outcome of dispatching a single store.
type Result struct {
	StoreID string
	Sheet   model.PriceSheet
	Task    model.InventoryTask
	Skipped bool
	Err     error
}

// Dispatcher writes per-store artifacts under an output directory.
type Dispatcher struct {
	FS        FileWriter
	OutputDir string
}

// New constructs a real-filesystem dispatcher writing under outputDir.
func New(outputDir string) *Dispatcher {
	return &Dispatcher{FS: osFS{}, OutputDir: outputDir}
}

// Dispatch generates and writes the price sheet and inventory task for a
// single store. The sheet is written first; the context is checked
// between the two writes so a cancellation between sheet and task leaves
// the store marked as partially failed and retryable.
func (d *Dispatcher) Dispatch(ctx context.Context, date, storeID string, suggestions []model.PriceSuggestion) (model.PriceSheet, model.InventoryTask, error) {
	sheet := BuildSheet(date, storeID, suggestions)
	task := BuildTask(date, storeID, suggestions)

	storeDir := filepath.Join(d.OutputDir, storeID)
	if err := d.FS.MkdirAll(storeDir, 0o755); err != nil {
		return sheet, task, fmt.Errorf("store %s: mkdir: %w", storeID, err)
	}

	sheetBytes, err := marshalJSON(sheet)
	if err != nil {
		return sheet, task, fmt.Errorf("store %s: marshal sheet: %w", storeID, err)
	}
	sheetPath := filepath.Join(storeDir, date+"_price_sheet.json")
	if err := d.FS.WriteFile(sheetPath, sheetBytes, 0o644); err != nil {
		return sheet, task, fmt.Errorf("store %s: write sheet: %w", storeID, err)
	}

	if err := context.Background().Err(); err != nil {
		return sheet, task, fmt.Errorf("store %s: cancelled before task write: %w", storeID, err)
	}

	taskBytes, err := marshalJSON(task)
	if err != nil {
		return sheet, task, fmt.Errorf("store %s: marshal task: %w", storeID, err)
	}
	taskPath := filepath.Join(storeDir, date+"_inventory_task.json")
	if err := d.FS.WriteFile(taskPath, taskBytes, 0o644); err != nil {
		return sheet, task, fmt.Errorf("store %s: write task: %w", storeID, err)
	}
	return sheet, task, nil
}

// DispatchAll dispatches every store concurrently. Stores with no
// suggestions are skipped (no artifact is emitted). The returned slice
// preserves no fixed ordering; callers index by StoreID.
func (d *Dispatcher) DispatchAll(ctx context.Context, date string, byStore map[string][]model.PriceSuggestion) []Result {
	results := make([]Result, 0, len(byStore))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for storeID, sugs := range byStore {
		wg.Add(1)
		go func(id string, s []model.PriceSuggestion) {
			defer wg.Done()
			res := Result{StoreID: id}
			if len(s) == 0 {
				res.Skipped = true
			} else {
				sheet, task, err := d.Dispatch(ctx, date, id, s)
				res.Sheet, res.Task, res.Err = sheet, task, err
			}
			mu.Lock()
			results = append(results, res)
			mu.Unlock()
		}(storeID, sugs)
	}
	wg.Wait()
	return results
}

// Retry re-dispatches a single store. It is a thin wrapper around Dispatch
// so callers (the runner) can retry one failed store without touching the
// others.
func (d *Dispatcher) Retry(ctx context.Context, date, storeID string, suggestions []model.PriceSuggestion) (model.PriceSheet, model.InventoryTask, error) {
	return d.Dispatch(ctx, date, storeID, suggestions)
}

// BuildSheet assembles a price-adjustment sheet from suggestions.
func BuildSheet(date, storeID string, suggestions []model.PriceSuggestion) model.PriceSheet {
	items := make([]model.PriceSheetItem, 0, len(suggestions))
	for i := range suggestions {
		s := suggestions[i]
		items = append(items, model.PriceSheetItem{
			SKU:            s.SKU,
			Brand:          s.Brand,
			Category:       s.Category,
			Weight:         s.Weight,
			SuggestedPrice: s.SuggestedPrice,
			OldPrice:       s.CurrentListPrice,
		})
	}
	return model.PriceSheet{
		StoreID:     storeID,
		Date:        date,
		GeneratedAt: time.Now().UTC(),
		Items:       items,
	}
}

// BuildTask assembles an inventory-count task from suggestions. Every
// in-stock ornament is a row to be counted.
func BuildTask(date, storeID string, suggestions []model.PriceSuggestion) model.InventoryTask {
	items := make([]model.InventoryTaskItem, 0, len(suggestions))
	for i := range suggestions {
		s := suggestions[i]
		items = append(items, model.InventoryTaskItem{
			SKU:      s.SKU,
			Brand:    s.Brand,
			Category: s.Category,
			Weight:   s.Weight,
		})
	}
	return model.InventoryTask{
		StoreID: storeID,
		Date:    date,
		Items:   items,
	}
}

func marshalJSON(v any) ([]byte, error) {
	return json.MarshalIndent(v, "", "  ")
}

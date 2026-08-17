package dispatch

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/goldchain/pricer/internal/model"
)

// memFS is an in-memory FileWriter that records writes and can be
// configured to fail MkdirAll or WriteFile for specific store ids.
type memFS struct {
	mu         sync.Mutex
	files      map[string][]byte
	failStores map[string]bool
	mkdirFail  bool
}

func newMemFS() *memFS {
	return &memFS{files: map[string][]byte{}, failStores: map[string]bool{}}
}

func (m *memFS) MkdirAll(path string, _ os.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for s := range m.failStores {
		if filepath.Base(path) == s {
			return os.ErrNotExist
		}
	}
	return nil
}

func (m *memFS) WriteFile(name string, data []byte, _ os.FileMode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[name] = data
	return nil
}

func sampleSuggestions() map[string][]model.PriceSuggestion {
	return map[string][]model.PriceSuggestion{
		"store-001": {
			{SKU: "A", StoreID: "store-001", Brand: "Au", Category: "ring", Weight: 10, SuggestedPrice: 8800, CurrentListPrice: 9000},
		},
		"store-002": {
			{SKU: "B", StoreID: "store-002", Brand: "Au", Category: "neck", Weight: 5, SuggestedPrice: 4400, CurrentListPrice: 4100},
		},
		"store-003": {
			{SKU: "C", StoreID: "store-003", Brand: "Au", Category: "band", Weight: 3, SuggestedPrice: 2600, CurrentListPrice: 2500},
		},
	}
}

func TestDispatchSuccess(t *testing.T) {
	dir := t.TempDir()
	d := New(dir)
	sugs := sampleSuggestions()
	sheet, task, err := d.Dispatch(context.Background(), "2026-08-17", "store-001", sugs["store-001"])
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if len(sheet.Items) != 1 {
		t.Fatalf("sheet items = %d", len(sheet.Items))
	}
	if len(task.Items) != 1 {
		t.Fatalf("task items = %d", len(task.Items))
	}
	sheetPath := filepath.Join(dir, "store-001", "2026-08-17_price_sheet.json")
	if _, err := os.Stat(sheetPath); err != nil {
		t.Fatalf("sheet not written: %v", err)
	}
	taskPath := filepath.Join(dir, "store-001", "2026-08-17_inventory_task.json")
	if _, err := os.Stat(taskPath); err != nil {
		t.Fatalf("task not written: %v", err)
	}
}

func TestDispatchAllConcurrent(t *testing.T) {
	fs := newMemFS()
	d := &Dispatcher{FS: fs, OutputDir: "/out"}
	sugs := sampleSuggestions()
	results := d.DispatchAll(context.Background(), "2026-08-17", sugs)
	if len(results) != 3 {
		t.Fatalf("results = %d want 3", len(results))
	}
	failed := 0
	dispatched := 0
	for _, r := range results {
		if r.Err != nil {
			failed++
		} else if r.Skipped {
			continue
		} else {
			dispatched++
		}
	}
	if failed != 0 {
		t.Fatalf("expected no failures, got %d", failed)
	}
	if dispatched != 3 {
		t.Fatalf("expected 3 dispatched, got %d", dispatched)
	}
	// 2 files per store (sheet + task) => 6 files recorded.
	if len(fs.files) != 6 {
		t.Fatalf("files written = %d want 6", len(fs.files))
	}
}

func TestDispatchPartialFailureAndRetry(t *testing.T) {
	fs := newMemFS()
	fs.failStores["store-002"] = true // store-002 cannot create its dir.
	d := &Dispatcher{FS: fs, OutputDir: "/out"}
	sugs := sampleSuggestions()
	results := d.DispatchAll(context.Background(), "2026-08-17", sugs)

	var failedID string
	for _, r := range results {
		if r.Err != nil {
			failedID = r.StoreID
		}
	}
	if failedID != "store-002" {
		t.Fatalf("expected store-002 to fail, got %q", failedID)
	}

	// Other stores still succeeded: 2 stores * 2 files = 4 files.
	if len(fs.files) != 4 {
		t.Fatalf("expected 4 files from successful stores, got %d", len(fs.files))
	}

	// Retry store-002 after fixing the filesystem.
	fs.failStores = map[string]bool{}
	_, _, err := d.Retry(context.Background(), "2026-08-17", "store-002", sugs["store-002"])
	if err != nil {
		t.Fatalf("retry should succeed after fix: %v", err)
	}
	// Now 6 files total.
	if len(fs.files) != 6 {
		t.Fatalf("expected 6 files after retry, got %d", len(fs.files))
	}
}

func TestDispatchCancelContext(t *testing.T) {
	fs := newMemFS()
	d := &Dispatcher{FS: fs, OutputDir: "/out"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before dispatch
	sugs := sampleSuggestions()
	// Each store writes the sheet, then checks ctx before the task; with a
	// pre-cancelled context every store errors.
	for storeID, s := range sugs {
		_, _, err := d.Dispatch(ctx, "2026-08-17", storeID, s)
		if err == nil {
			t.Fatalf("store %s: expected cancellation error", storeID)
		}
	}
}

func TestDispatchAllSkipsEmptyStores(t *testing.T) {
	fs := newMemFS()
	d := &Dispatcher{FS: fs, OutputDir: "/out"}
	sugs := sampleSuggestions()
	sugs["store-003"] = nil // empty store
	results := d.DispatchAll(context.Background(), "2026-08-17", sugs)
	skipped := 0
	for _, r := range results {
		if r.Skipped {
			skipped++
		}
	}
	if skipped != 1 {
		t.Fatalf("expected 1 skipped store, got %d", skipped)
	}
}

func TestBuildSheetAndTask(t *testing.T) {
	sugs := sampleSuggestions()["store-001"]
	sheet := BuildSheet("2026-08-17", "store-001", sugs)
	task := BuildTask("2026-08-17", "store-001", sugs)
	if sheet.StoreID != "store-001" || sheet.Date != "2026-08-17" {
		t.Fatalf("sheet header = %+v", sheet)
	}
	if sheet.Items[0].OldPrice != 9000 || sheet.Items[0].SuggestedPrice != 8800 {
		t.Fatalf("sheet item = %+v", sheet.Items[0])
	}
	if task.Items[0].SKU != "A" {
		t.Fatalf("task item = %+v", task.Items[0])
	}
	if sheet.GeneratedAt.IsZero() {
		t.Fatal("generated at should be set")
	}
	if time.Since(sheet.GeneratedAt) > time.Minute {
		t.Fatal("generated at should be recent")
	}
}

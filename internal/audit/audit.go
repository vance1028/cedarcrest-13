// Package audit provides the append-only audit log and the durable run
// state store. The audit log is a JSON-lines file written under a mutex;
// the run state store persists per-run state as a JSON file keyed by
// run id. Together they enable idempotency, per-store retry and per-day
// replay/reconciliation.
package audit

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/goldchain/pricer/internal/model"
)

// Logger is a concurrency-safe append-only JSON-lines audit log.
type Logger struct {
	path string
	mu   sync.Mutex
	file *os.File
}

// New opens (creating parent dirs) the audit log at path.
func New(path string) (*Logger, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("audit: mkdir: %w", err)
		}
	}
	return &Logger{path: path}, nil
}

// Append writes one entry. A zero Timestamp is set to now (UTC).
func (l *Logger) Append(entry model.AuditEntry) error {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("audit: marshal: %w", err)
	}
	data = append(data, '\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("audit: open: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return fmt.Errorf("audit: write: %w", err)
	}
	return nil
}

// Replay reads the audit log and returns entries whose RunID starts with
// the given date prefix (e.g. "2026-08-17"). An empty date returns all
// entries.
func Replay(path, date string) ([]model.AuditEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("audit: open replay: %w", err)
	}
	defer f.Close()
	var out []model.AuditEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var entry model.AuditEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return out, fmt.Errorf("audit: parse line: %w", err)
		}
		if date == "" || strings.HasPrefix(entry.RunID, date) {
			out = append(out, entry)
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("audit: scan: %w", err)
	}
	return out, nil
}

// ReplaySummary aggregates replayed entries into action counts and the set
// of run ids and stores touched, for human-readable reconciliation.
type ReplaySummary struct {
	Date    string
	Entries []model.AuditEntry
	Actions map[string]int
	Runs    map[string]bool
	Stores  map[string]bool
}

// Summarize groups entries by action and collects the run ids and stores
// referenced.
func Summarize(entries []model.AuditEntry, date string) ReplaySummary {
	s := ReplaySummary{
		Date:    date,
		Actions: make(map[string]int),
		Runs:    make(map[string]bool),
		Stores:  make(map[string]bool),
	}
	for _, e := range entries {
		s.Actions[e.Action]++
		s.Runs[e.RunID] = true
		if e.StoreID != "" {
			s.Stores[e.StoreID] = true
		}
	}
	s.Entries = entries
	return s
}

// --- run state store ---

// StatePath returns the on-disk path of the state file for runID.
func StatePath(stateDir, runID string) string {
	return filepath.Join(stateDir, runID+".json")
}

// SaveState persists a run state to <stateDir>/<runID>.json atomically.
func SaveState(stateDir string, state model.RunState) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("state: mkdir: %w", err)
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("state: marshal: %w", err)
	}
	path := StatePath(stateDir, state.RunID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("state: write tmp: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("state: rename: %w", err)
	}
	return nil
}

// LoadState reads a run state. A missing file yields a zero RunState and
// os.ErrNotExist wrapped in the returned error so callers can branch.
func LoadState(stateDir, runID string) (model.RunState, error) {
	var state model.RunState
	data, err := os.ReadFile(StatePath(stateDir, runID))
	if err != nil {
		return state, fmt.Errorf("state: load %s: %w", runID, err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("state: parse %s: %w", runID, err)
	}
	return state, nil
}

// LoadStatesForDate scans the state directory and returns every run state
// whose RunID starts with the given date prefix. This powers per-day
// reconciliation alongside the audit log.
func LoadStatesForDate(stateDir, date string) ([]model.RunState, error) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("state: readdir: %w", err)
	}
	var states []model.RunState
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		runID := strings.TrimSuffix(name, ".json")
		if date != "" && !strings.HasPrefix(runID, date) {
			continue
		}
		st, err := LoadState(stateDir, runID)
		if err != nil {
			// A stray non-state .json file (e.g. a preview report) is
			// skipped rather than aborting reconciliation.
			continue
		}
		// Every persisted run state carries a non-empty phase; preview
		// reports and other JSON artifacts that unmarshal leniently into
		// a zero-phase value are excluded.
		if st.Phase == "" || st.RunID == "" {
			continue
		}
		states = append(states, st)
	}
	return states, nil
}

package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goldchain/pricer/internal/model"
)

func TestAppendAndReplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	l, err := New(path)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	entries := []model.AuditEntry{
		{Operator: "alice", Action: "preview", RunID: "2026-08-17-alice", Date: "2026-08-17", Detail: "ok"},
		{Operator: "alice", Action: "dispatched", RunID: "2026-08-17-alice", Date: "2026-08-17", StoreID: "s1", Detail: "sheet"},
		{Operator: "bob", Action: "preview", RunID: "2026-08-16-bob", Date: "2026-08-16", Detail: "prev day"},
	}
	for _, e := range entries {
		if err := l.Append(e); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	// Replay for 2026-08-17 should return exactly the two entries whose run id
	// starts with that date.
	got, err := Replay(path, "2026-08-17")
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("replay count = %d want 2", len(got))
	}
	for _, e := range got {
		if !strings.HasPrefix(e.RunID, "2026-08-17") {
			t.Fatalf("unexpected entry run id %q", e.RunID)
		}
	}
	// Replay with empty date returns all.
	all, _ := Replay(path, "")
	if len(all) != 3 {
		t.Fatalf("replay all = %d want 3", len(all))
	}
}

func TestAppendSetsTimestamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	l, _ := New(path)
	if err := l.Append(model.AuditEntry{Operator: "a", Action: "x", RunID: "r", Date: "d"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, _ := Replay(path, "")
	if len(got) != 1 || got[0].Timestamp.IsZero() {
		t.Fatalf("timestamp not set: %+v", got)
	}
}

func TestStateSaveLoad(t *testing.T) {
	dir := t.TempDir()
	state := model.NewRunState("2026-08-17-alice", "2026-08-17", "alice", "sha-xyz", []string{"s1", "s2"})
	state.Phase = model.PhaseCompleted
	state.SuggestionCount = 5
	if err := SaveState(dir, state); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := LoadState(dir, "2026-08-17-alice")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.RunID != state.RunID {
		t.Fatalf("run id = %q", loaded.RunID)
	}
	if loaded.Phase != model.PhaseCompleted {
		t.Fatalf("phase = %v", loaded.Phase)
	}
	if loaded.InputSHA != "sha-xyz" {
		t.Fatalf("sha = %q", loaded.InputSHA)
	}
	if len(loaded.Stores) != 2 {
		t.Fatalf("stores = %d", len(loaded.Stores))
	}
}

func TestLoadStateMissing(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadState(dir, "nope"); err == nil {
		t.Fatal("expected error for missing state")
	}
}

func TestLoadStatesForDate(t *testing.T) {
	dir := t.TempDir()
	for _, rid := range []string{"2026-08-17-a", "2026-08-17-b", "2026-08-16-c"} {
		st := model.NewRunState(rid, rid[:10], "op", "s", []string{"s1"})
		st.Phase = model.PhaseCompleted
		if err := SaveState(dir, st); err != nil {
			t.Fatalf("save %s: %v", rid, err)
		}
	}
	// Add a stray non-json file to ensure it's ignored.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadStatesForDate(dir, "2026-08-17")
	if err != nil {
		t.Fatalf("load for date: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("states = %d want 2", len(got))
	}
	all, err := LoadStatesForDate(dir, "")
	if err != nil {
		t.Fatalf("load all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("all states = %d want 3", len(all))
	}
}

func TestSummarize(t *testing.T) {
	entries := []model.AuditEntry{
		{Action: "preview", RunID: "2026-08-17-a", StoreID: "s1"},
		{Action: "preview", RunID: "2026-08-17-a", StoreID: "s2"},
		{Action: "dispatched", RunID: "2026-08-17-a", StoreID: "s1"},
	}
	s := Summarize(entries, "2026-08-17")
	if s.Actions["preview"] != 2 || s.Actions["dispatched"] != 1 {
		t.Fatalf("actions = %+v", s.Actions)
	}
	if !s.Runs["2026-08-17-a"] {
		t.Fatal("expected run recorded")
	}
	if !s.Stores["s1"] || !s.Stores["s2"] {
		t.Fatalf("stores = %+v", s.Stores)
	}
}

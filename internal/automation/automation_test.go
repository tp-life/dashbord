package automation

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
	"dashbord/modules/notes"
)

func TestAutomationRuleTriggerDedupRecursionAndLocalPause(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatalf("wb: %v", err)
	}

	b := broker.New(func(string) bool { return true }, func() bool { return false }, nil)
	nm := notes.NewWithStore(st.NotesStore(), filepath.Join(dir, "notes-assets"))
	nm.RegisterCapabilities(b)
	reg := toolregistry.New(st, b, func(string) bool { return true })
	toolregistry.RegisterFlagshipTools(reg, st, b)

	eng := New(st, wb, reg, nil, events.New())

	// 1. Disallowed action (read-only / non-AutoAction) is rejected.
	if _, err := eng.SaveRule(Rule{
		Name:    "bad",
		Enabled: true,
		Trigger: TriggerSpec{EventType: "github.alert"},
		Actions: []ActionSpec{{Tool: "notes_read", ArgsTemplate: map[string]any{"id": "x"}}},
	}); err == nil {
		t.Fatalf("expected non-AutoAction tool to be rejected")
	}

	// 2. Valid rule creating a note on github release event.
	rule, err := eng.SaveRule(Rule{
		Name:    "Release -> Note",
		Enabled: true,
		Trigger: TriggerSpec{
			EventType: "github.alert",
			Filters:   []FilterRule{{Field: "kind", Op: "eq", Value: "release"}},
		},
		Actions: []ActionSpec{{
			Tool: "notes_create",
			ArgsTemplate: map[string]any{
				"title":    "升级评估：{{.repo}}",
				"markdown": "版本：{{.title}}",
			},
		}},
	})
	if err != nil {
		t.Fatalf("SaveRule: %v", err)
	}

	ev := events.Event{
		Type:    "github.alert",
		Summary: "v2.0.0",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.0", "dedup_key": "gh:rel:2.0.0"},
	}
	eng.HandleEvent(context.Background(), ev)
	// Duplicate event on same device is deduplicated.
	eng.HandleEvent(context.Background(), ev)

	runs, err := eng.ListRuns(20)
	if err != nil || len(runs) != 1 || runs[0].Status != "ok" {
		t.Fatalf("expected 1 ok run after dedup, got %+v (err=%v)", runs, err)
	}

	// Verify deterministic ID is stable across devices.
	if id1, id2 := DeterministicID(rule.ID, "gh:rel:2.0.0"), DeterministicID(rule.ID, "gh:rel:2.0.0"); id1 != id2 || id1 == "" {
		t.Fatalf("expected stable deterministic ID, got %q vs %q", id1, id2)
	}

	// 3. Recursion depth >= MaxRecursionDepth is blocked.
	evDeep := events.Event{
		Type:    "github.alert",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.1", "dedup_key": "gh:rel:2.0.1", "automation_depth": MaxRecursionDepth},
	}
	eng.HandleEvent(context.Background(), evDeep)
	runs, _ = eng.ListRuns(20)
	if len(runs) != 2 || runs[0].Status != "blocked_recursion" {
		t.Fatalf("expected blocked_recursion run, got %+v", runs)
	}

	// 4. Local pause stops execution without modifying synced rule.
	if err := eng.SaveLocalSettings(LocalSettings{EngineEnabled: true, PausedRuleIDs: []string{rule.ID}}); err != nil {
		t.Fatal(err)
	}
	evPaused := events.Event{
		Type:    "github.alert",
		Payload: map[string]any{"kind": "release", "repo": "tp-life/dashbord", "title": "v2.0.2", "dedup_key": "gh:rel:2.0.2"},
	}
	eng.HandleEvent(context.Background(), evPaused)
	runs, _ = eng.ListRuns(20)
	if len(runs) != 2 {
		t.Fatalf("paused rule should not have executed, got %d runs", len(runs))
	}
}

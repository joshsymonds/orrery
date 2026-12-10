package store_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestStoreSessionUses reads what each orrery session that carries a Claude session was: a step with its agent, an
// engine and a pane session. A Claude session no session carries has no entry, and an empty or repeated id is read
// once at most.
func TestStoreSessionUses(t *testing.T) {
	raw, path := openUsageStore(t)
	insertUsageSession(t, raw, "uses-step", store.KindStep, "uses-claude-step")
	insertUsageStep(t, raw, "uses-step", usageEpic, "")
	execUsageRow(t, raw, `UPDATE steps SET agent = 'synthetic-reviewer' WHERE id = 'uses-step'`)
	insertUsageSession(t, raw, "uses-engine", store.KindEngine, "uses-claude-engine")
	insertUsageSession(t, raw, "uses-pane", "", "uses-claude-pane")
	// Two sessions carry one Claude session: the one with the least id answers.
	insertUsageSession(t, raw, "uses-shared-b", store.KindEngine, "uses-claude-shared")
	insertUsageSession(t, raw, "uses-shared-a", "", "uses-claude-shared")

	got, err := store.NewReader(path).SessionUses(context.Background(), []string{
		"uses-claude-step", "uses-claude-engine", "uses-claude-pane", "uses-claude-shared", "uses-claude-outside", "",
		"uses-claude-step",
	})
	if err != nil {
		t.Fatalf("SessionUses: %v", err)
	}
	want := map[string]store.SessionUse{
		"uses-claude-step":   {Kind: store.KindStep, Agent: "synthetic-reviewer"},
		"uses-claude-engine": {Kind: store.KindEngine},
		"uses-claude-pane":   {Kind: ""},
		"uses-claude-shared": {Kind: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SessionUses = %+v, want %+v", got, want)
	}
}

// TestStoreClaudeSessionReadsChunk reads more Claude sessions than one IN list binds, through SessionUses and
// StepEpics, and finds each one's session and epic, the last as well as the first.
func TestStoreClaudeSessionReadsChunk(t *testing.T) {
	raw, path := openUsageStore(t)
	const n = 1201
	ids := make([]string, 0, n)
	for i := range n {
		id := fmt.Sprintf("chunk-step-%04d", i)
		claude := fmt.Sprintf("chunk-claude-%04d", i)
		insertUsageSession(t, raw, id, store.KindStep, claude)
		insertUsageStep(t, raw, id, usageEpic, "")
		ids = append(ids, claude)
	}
	reader := store.NewReader(path)

	uses, err := reader.SessionUses(context.Background(), ids)
	if err != nil {
		t.Fatalf("SessionUses: %v", err)
	}
	if len(uses) != n {
		t.Errorf("SessionUses answered %d Claude sessions, want %d", len(uses), n)
	}
	epics, err := reader.StepEpics(context.Background(), ids)
	if err != nil {
		t.Fatalf("StepEpics: %v", err)
	}
	if len(epics) != n {
		t.Errorf("StepEpics answered %d Claude sessions, want %d", len(epics), n)
	}
	for _, claude := range []string{ids[0], ids[n-1]} {
		if use := uses[claude]; use.Kind != store.KindStep || use.Agent != "haiku" {
			t.Errorf("SessionUses[%s] = %+v, want a haiku step", claude, use)
		}
		if got := epics[claude]; !reflect.DeepEqual(got, []string{usageEpic}) {
			t.Errorf("StepEpics[%s] = %v, want [%s]", claude, got, usageEpic)
		}
	}
}

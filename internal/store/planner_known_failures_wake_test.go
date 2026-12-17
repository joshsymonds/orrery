package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// These tests check that a second task's report of an open ledger item wakes the epic's planner, through the pending
// trigger RecordFailure adds in the same write as the occurrence. The epic is an accepted epic of ledgerRepo, each
// report comes from a step of the epic that carries its task label, and the times are unix seconds the test gives, so
// no test reads a clock.

const wakeEpic = "orrery-8c9d0e1/wake-epic"

// openWakeEpic returns a store holding wakeEpic, an accepted epic of ledgerRepo with no contract.
func openWakeEpic(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	createLedgerEpic(t, s, wakeEpic, ledgerRepo)
	return s
}

// wakeStep starts step id of wakeEpic under task at unix second at, so a report can name it as its source.
func wakeStep(t *testing.T, s *Store, id, task string, at int64) {
	t.Helper()
	add := StepAdd{ID: id, Agent: "implementer", Prompt: "do it", Epic: wakeEpic, Task: task}
	if err := s.ApplyEngine(context.Background(), []EngineOp{add}, time.Unix(at, 0)); err != nil {
		t.Fatalf("ApplyEngine add step %s: %v", id, err)
	}
}

// wakeReport records an occurrence of identity by wakeEpic, reported from step source under task at unix second at.
func wakeReport(t *testing.T, s *Store, source, task string, identity FailureIdentity, at int64) {
	t.Helper()
	if err := s.RecordFailure(context.Background(), FailureRecord{
		Epic: wakeEpic, Task: task, Source: source, Commit: ledgerCommit, Ruling: FailureRulingBase,
		KeyLines: "key lines of " + source, Identity: identity,
	}, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure from %s: %v", source, err)
	}
}

// wakeTriggers returns the id, cause and state of each trigger of wakeEpic whose id starts known:, in the order they
// were added.
func wakeTriggers(t *testing.T, s *Store) [][]any {
	t.Helper()
	return rowsOfQuery(t, s.db.DB, fmt.Sprintf(
		`SELECT id, cause, state FROM epic_triggers WHERE epic = '%s' AND id LIKE 'known:%%' ORDER BY source_ordinal`,
		wakeEpic,
	))
}

// requireNoWake fails the test unless wakeEpic holds no known trigger.
func requireNoWake(t *testing.T, s *Store, when string) {
	t.Helper()
	if got := wakeTriggers(t, s); len(got) != 0 {
		t.Errorf("known triggers %s = %v, want none", when, got)
	}
}

// TestPlannerKnownFailuresWakeSecondTask checks that a second task's report of an open item adds one pending trigger to
// the epic's planner, named known:<item>, whose cause names the item, both tasks and the earlier report's description.
func TestPlannerKnownFailuresWakeSecondTask(t *testing.T) {
	t.Parallel()
	s := openWakeEpic(t)
	wakeStep(t, s, "step-t1", "T1", 1_700_000_100)
	wakeStep(t, s, "step-t2", "T2", 1_700_000_110)
	wakeReport(t, s, "step-t1", "T1", ledgerIdentity("TestWake", "boom from T1"), 1_700_000_200)
	wakeReport(t, s, "step-t2", "T2", ledgerIdentity("TestWake", "boom from T2"), 1_700_000_300)

	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	want := [][]any{
		{
			fmt.Sprintf("known:%d", item.ID),
			fmt.Sprintf(
				"T2 reported open ledger item %d (example.com/synthetic/pkg TestWake) that T1 reported: boom from T1",
				item.ID,
			),
			"pending",
		},
	}
	if got := wakeTriggers(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("known triggers after the second task's report = %v, want %v", got, want)
	}
}

// TestPlannerKnownFailuresWakeOncePerItem checks that an item wakes the epic's planner once: after the second task's
// report adds known:<item> and a turn claims it, reports of the same item by a third and a fourth task add nothing,
// however many tasks meet it.
func TestPlannerKnownFailuresWakeOncePerItem(t *testing.T) {
	t.Parallel()
	s := openWakeEpic(t)
	for i, task := range []string{"T1", "T2", "T3", "T4"} {
		wakeStep(t, s, "step-"+task, task, 1_700_000_100+int64(i))
	}
	wakeReport(t, s, "step-T1", "T1", ledgerIdentity("TestWake", "boom from T1"), 1_700_000_200)
	wakeReport(t, s, "step-T2", "T2", ledgerIdentity("TestWake", "boom from T2"), 1_700_000_300)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	if _, err := s.ClaimTurn(context.Background(), wakeEpic, time.Unix(1_700_000_350, 0)); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	wakeReport(t, s, "step-T3", "T3", ledgerIdentity("TestWake", "boom from T3"), 1_700_000_400)
	wakeReport(t, s, "step-T4", "T4", ledgerIdentity("TestWake", "boom from T4"), 1_700_000_500)

	got := wakeTriggers(t, s)
	if len(got) != 1 || got[0][0] != fmt.Sprintf("known:%d", item.ID) || got[0][2] != "claimed" {
		t.Errorf("known triggers after four tasks reported item %d = %v, want only the claimed known:%d", item.ID,
			got, item.ID)
	}
}

// TestPlannerKnownFailuresWakeFirstReport checks that the first report of an item, by any task, adds no trigger.
func TestPlannerKnownFailuresWakeFirstReport(t *testing.T) {
	t.Parallel()
	s := openWakeEpic(t)
	wakeStep(t, s, "step-t1", "T1", 1_700_000_100)
	wakeReport(t, s, "step-t1", "T1", ledgerIdentity("TestWake", "boom"), 1_700_000_200)

	ledgerItems(t, s, ledgerRepo, 1)
	requireNoWake(t, s, "after the first report")
}

// TestPlannerKnownFailuresWakeSameTaskRepeat checks that a second step of the same task reporting an item adds no
// trigger.
func TestPlannerKnownFailuresWakeSameTaskRepeat(t *testing.T) {
	t.Parallel()
	s := openWakeEpic(t)
	wakeStep(t, s, "step-t1a", "T1", 1_700_000_100)
	wakeStep(t, s, "step-t1b", "T1", 1_700_000_110)
	wakeReport(t, s, "step-t1a", "T1", ledgerIdentity("TestWake", "boom"), 1_700_000_200)
	wakeReport(t, s, "step-t1b", "T1", ledgerIdentity("TestWake", "boom again"), 1_700_000_300)

	ledgerItems(t, s, ledgerRepo, 1)
	requireNoWake(t, s, "after the same task's repeat")
}

// TestPlannerKnownFailuresWakeClosedItem checks that a task's report of a closed item adds no trigger, though the
// report reopens the item.
func TestPlannerKnownFailuresWakeClosedItem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWakeEpic(t)
	wakeStep(t, s, "step-t1", "T1", 1_700_000_100)
	wakeStep(t, s, "step-t2", "T2", 1_700_000_110)
	wakeReport(t, s, "step-t1", "T1", ledgerIdentity("TestWake", "boom"), 1_700_000_200)
	item := ledgerItems(t, s, ledgerRepo, 1)[0]
	closing := FailureStateChange{State: FailureClosed, Words: "fixed"}
	if err := s.SetFailure(ctx, item.ID, closing, time.Unix(1_700_000_250, 0)); err != nil {
		t.Fatalf("SetFailure closed: %v", err)
	}

	wakeReport(t, s, "step-t2", "T2", ledgerIdentity("TestWake", "boom again"), 1_700_000_300)
	if reopened := ledgerItems(t, s, ledgerRepo, 1)[0]; reopened.State != FailureOpen {
		t.Errorf("item state after the report = %q, want %q", reopened.State, FailureOpen)
	}
	requireNoWake(t, s, "after a second task reports a closed item")
}

// TestPlannerKnownFailuresWakeNoTask checks that a report that names no task adds no trigger, even when an earlier
// report came from another task.
func TestPlannerKnownFailuresWakeNoTask(t *testing.T) {
	t.Parallel()
	s := openWakeEpic(t)
	wakeStep(t, s, "step-t1", "T1", 1_700_000_100)
	wakeStep(t, s, "step-untasked", "", 1_700_000_110)
	wakeReport(t, s, "step-t1", "T1", ledgerIdentity("TestWake", "boom"), 1_700_000_200)
	wakeReport(t, s, "step-untasked", "", ledgerIdentity("TestWake", "boom again"), 1_700_000_300)

	ledgerItems(t, s, ledgerRepo, 1)
	requireNoWake(t, s, "after a report that names no task")
}

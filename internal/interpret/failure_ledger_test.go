package interpret

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// unwritableLedger is a store whose ledger writes fail, so a pass that records a failure logs the write and goes on.
type unwritableLedger struct {
	Store
}

// RecordFailure fails, as a write to a ledger that cannot be written does.
func (unwritableLedger) RecordFailure(context.Context, store.FailureRecord, time.Time) error {
	return errors.New("the ledger is shut")
}

// passKeepingLogs carries one pass out on the world's test epic as w.pass does, but leaves what the pass logs to the
// caller, for a test whose pass is expected to log a failed write.
func passKeepingLogs(w *integrateWorld) {
	w.t.Helper()
	if w.viaRunner {
		w.runner.passSettled(context.Background())
	} else {
		w.runner.passFlowSettled(context.Background(), epicOf(w.t, w.s), integrateFlow())
	}
}

// TestFailureLedgerRecordsAndJoins_TriagedEnvironmentAndFlakeRecordedOnce: a Done gate that a triage judges environment
// or flake is recorded once in the ledger of the epic's repository, as an occurrence of the item keyed by what
// SignIdentity gives, with the check's commit, its key lines and its verdict as its ruling. Passes after the triage's
// record write nothing more.
func TestFailureLedgerRecordsAndJoins_TriagedEnvironmentAndFlakeRecordedOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ verdict, evidence string }{
		{verdict: kinds.TriageEnvironment, evidence: loadLine},
		{verdict: kinds.TriageFlake, evidence: "tests exceeded 360s budget"},
	} {
		t.Run(tc.verdict, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			w, candidate := triageWorld(t)
			gate := workID(t, w.s, integrateBatch, "done 1")
			endCheckWith(t, w.s, gate, store.NodeCheckEnd{
				Exit: 124, Stdout: "ok  \tgithub.com/x/y\t257.075s\n", Stderr: loadedStderr,
			})
			w.pass()
			w.answerTriage(candidate, tc.verdict, tc.evidence, "")
			nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 1 rerun"), 0, "")
			w.pass()
			w.pass()
			w.pass()

			check, err := w.s.NodeCheck(ctx, gate)
			if err != nil {
				t.Fatalf("NodeCheck %s: %v", gate, err)
			}
			repository, err := w.s.LedgerRepository(ctx, runEpic)
			if err != nil {
				t.Fatalf("LedgerRepository: %v", err)
			}
			items, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository})
			if err != nil || len(items) != 1 {
				t.Fatalf("ledger items = %+v, %v; want the one item the triage recorded", items, err)
			}
			_, occurrences, err := w.s.FailureItemOccurrences(ctx, items[0].ID)
			if err != nil || len(occurrences) != 1 {
				t.Fatalf("occurrences = %+v, %v; want the triage's occurrence once", occurrences, err)
			}
			want := kinds.SignIdentity(check, integrateDoneGate)
			got := occurrences[0]
			if got.Epic != runEpic || got.Source != gate || got.Commit != candidate || got.Ruling != tc.verdict ||
				got.KeyLines != strings.Join(check.KeyLines, "\n") ||
				items[0].Identity.Sign != want.Sign || items[0].Identity.Kind != want.Kind {
				t.Errorf("occurrence = %+v of item %+v, want epic %s, source %s, commit %s, ruling %s, identity %+v",
					got, items[0].Identity, runEpic, gate, candidate, tc.verdict, want)
			}
		})
	}
}

// TestFailureLedgerRecordsAndJoins_NamedItemJoined: a triage whose return names an open ledger item records its
// occurrence under that item, and no item of its own is created.
func TestFailureLedgerRecordsAndJoins_NamedItemJoined(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	recordLedgerItem(t, w.s, candidate, "run-1", store.FailureIdentity{
		Package: "github.com/x/y", Test: "TestSlow", Kind: "assertion", Description: "TestSlow ran past its budget",
	})
	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	open, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository, Open: true})
	if err != nil {
		t.Fatalf("open FailureItems: %v", err)
	}
	item := itemIDOf(t, open, "TestSlow ran past its budget")

	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 124, Stderr: loadedStderr})
	w.pass()
	start := w.triageAt(candidate)
	endTaskStep(t, w.s, start.ID, "done", "done", map[string]any{
		"status": "done", "verdict": kinds.TriageEnvironment, "evidence": loadLine, "citation": "",
		"reason": "judged so", "item": item,
	})
	w.pass()

	items, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository})
	if err != nil || len(items) != 1 {
		t.Fatalf("ledger items = %+v, %v; want the named item alone", items, err)
	}
	_, occurrences, err := w.s.FailureItemOccurrences(ctx, item)
	if err != nil || len(occurrences) != 2 {
		t.Fatalf("occurrences of item %d = %+v, %v; want the recorded one and the triage's", item, occurrences, err)
	}
	if got := occurrences[1]; got.Source != gate || got.Ruling != kinds.TriageEnvironment {
		t.Errorf("triage occurrence = %+v, want source %s with ruling environment", got, gate)
	}
}

// TestFailureLedgerRecordsAndJoins_ChangeNotRecorded: a triage that judges a change records nothing in the ledger.
func TestFailureLedgerRecordsAndJoins_ChangeNotRecorded(t *testing.T) {
	t.Parallel()
	w, candidate := triageWorld(t)
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 1,
		Stdout: "--- FAIL: TestX (0.10s)\n    b_test.go:12: boom\nFAIL\tgithub.com/x/b\t0.2s\n"})
	w.pass()
	w.answerTriage(candidate, kinds.TriageChange, "", "--- FAIL: TestX (0.10s)")

	if got := triageOf(t, w.s, gate); got.Verdict != kinds.TriageChange {
		t.Fatalf("triage = %+v, want a change", got)
	}
	items, err := w.s.FailureItems(context.Background(), store.FailureFilter{})
	if err != nil || len(items) != 0 {
		t.Errorf("ledger items = %+v, %v; want none for a change", items, err)
	}
}

// TestFailureLedgerRecordsAndJoins_BaseCostCheckRecorded: a cost run whose check exits nonzero ends passed, and records
// that check once as a base failure under the epic's first Done gate, at the base it ran at.
func TestFailureLedgerRecordsAndJoins_BaseCostCheckRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	s := openRunStore(t)
	budget := reviewers.Reviewer{Name: "budget", Enabled: true, Stage: []string{reviewers.StageEpic}, GateOutput: true}
	createCostEpic(t, s, repo, base, []reviewers.Reviewer{budget})
	runner := runNodes(s, newNodeFakes(s))
	runner.passSettled(ctx)
	id := workID(t, s, "cost", "check")
	nodeEndCheck(t, s, id, 1, "cost: 4 units, then it failed\n")
	runner.passSettled(ctx)

	if run := runAt(t, s, "cost"); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Fatalf("node cost = %+v, want ended passed whatever its check exits", run)
	}
	check, err := s.NodeCheck(ctx, id)
	if err != nil {
		t.Fatalf("NodeCheck %s: %v", id, err)
	}
	items, err := s.FailureItems(ctx, store.FailureFilter{})
	if err != nil || len(items) != 1 {
		t.Fatalf("ledger items = %+v, %v; want the one item the cost check recorded", items, err)
	}
	_, occurrences, err := s.FailureItemOccurrences(ctx, items[0].ID)
	if err != nil || len(occurrences) != 1 {
		t.Fatalf("occurrences = %+v, %v; want the cost check's once", occurrences, err)
	}
	want := kinds.SignIdentity(check, "tests")
	if got := occurrences[0]; got.Source != id || got.Commit != base || got.Ruling != store.FailureRulingBase ||
		items[0].Identity.Sign != want.Sign {
		t.Errorf("occurrence = %+v of item %+v, want source %s at base %s with sign %q",
			got, items[0].Identity, id, base, want.Sign)
	}
}

// TestFailureLedgerRecordsAndJoins_NotRunCheckNotRecorded: a cost check that did not run, which carries the reason it
// did not, records nothing, and its run ends passed as it always did.
func TestFailureLedgerRecordsAndJoins_NotRunCheckNotRecorded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	s := openRunStore(t)
	createCostEpic(t, s, repo, base, nil)
	runNodes(s, newNodeFakes(s)).passSettled(ctx)

	check, err := s.NodeCheck(ctx, workID(t, s, "cost", "check"))
	if err != nil || check.NotRun == "" {
		t.Fatalf("cost check = %+v, %v; want one that did not run", check, err)
	}
	if run := runAt(t, s, "cost"); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Errorf("node cost = %+v, want ended passed", run)
	}
	if items, err := s.FailureItems(ctx, store.FailureFilter{}); err != nil || len(items) != 0 {
		t.Errorf("ledger items = %+v, %v; want none for a check that did not run", items, err)
	}
}

// TestFailureLedgerRecordsAndJoins_FailedWriteChangesNothing: a ledger write that fails is logged, and the triage, the
// check's rerun, the batch's advance and the epic's nodes go on as they do with a working ledger.
func TestFailureLedgerRecordsAndJoins_FailedWriteChangesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, candidate := triageWorld(t)
	w.runner.store = unwritableLedger{Store: w.runner.store}
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{
		Exit: 124, Stdout: "ok  \tgithub.com/x/y\t257.075s\n", Stderr: loadedStderr,
	})
	passKeepingLogs(w)
	start := w.triageAt(candidate)
	endTriage(t, w.s, start.ID, kinds.TriageEnvironment, loadLine, "")
	passKeepingLogs(w)

	if got := triageOf(t, w.s, gate); got.Verdict != kinds.TriageEnvironment || got.Evidence != loadLine ||
		got.Step != start.ID {
		t.Errorf("triage = %+v, want the environment verdict stored as with a working ledger", got)
	}
	rerun := workID(t, w.s, integrateBatch, "done 1 rerun")
	if check, err := w.s.NodeCheck(ctx, rerun); err != nil || check.Revision != candidate {
		t.Fatalf("rerun = %+v, %v; want the Done gate rerun at the candidate %s", check, err, candidate)
	}
	nodeEndCheck(t, w.s, rerun, 0, "")
	passKeepingLogs(w)
	w.endCapture(integrateBatch)
	passKeepingLogs(w)

	if tip := w.git("rev-parse", integrateBranch); tip != candidate {
		t.Errorf("branch = %s, want it advanced to the candidate %s", tip, candidate)
	}
	if !strings.Contains(w.logs.String(), "the ledger is shut") {
		t.Errorf("logs = %q, want the failed ledger write logged", w.logs.String())
	}
	if items, err := w.s.FailureItems(ctx, store.FailureFilter{}); err != nil || len(items) != 0 {
		t.Errorf("ledger items = %+v, %v; want none, the write failed", items, err)
	}
}

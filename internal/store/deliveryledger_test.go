package store

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// TestLedgerSeparatesBeforeFromCandidate checks each observation against its exact receipt and revision
// as the task advances. A missing or failed one is never reported as working.
func TestLedgerSeparatesBeforeFromCandidate(t *testing.T) {
	t.Parallel()
	s := plannedOrdinaryEpic(t)
	read := func() string {
		t.Helper()
		p, err := s.LiveDeliveryProgress(t.Context(), ordinaryEpic, ordinaryAt(100))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(p.LedgerLines(), "\n")
	}
	expect := func(want string) {
		t.Helper()
		if got := read(); !strings.Contains(got, want) {
			t.Fatalf("ledger lacks %q:\n%s", want, got)
		}
	}
	expect("R1 Stored as ordered rows\n  T1 open: before missing | candidate missing")

	endedOrdinaryCheck(t, s, ordinaryRedID, evidence.PhaseRed, buildBase, 1, ordinaryFailOut, 0)
	deliverOrdinaryTask(t, s)
	before := "before exit 1, receipt " + ordinaryRedID + " at " + buildBase
	expect("  T1 done: " + before + " | candidate missing")

	endedOrdinaryCheck(t, s, "stale", evidence.PhaseGreen, "other", 0, ordinaryPassOut, 5)
	expect("  T1 done: " + before + " | candidate missing")

	endedOrdinaryCheck(t, s, ordinaryGreenID, evidence.PhaseGreen, ordinaryCandidate, 0, ordinaryPassOut, 10)
	expect("  T1 done: " + before + " | candidate exit 0, receipt " + ordinaryGreenID + " at " + ordinaryCandidate)

	endedOrdinaryCheck(t, s, "later", evidence.PhaseGreen, ordinaryCandidate, 1, ordinaryFailOut, 20)
	expect("  T1 done: " + before + " | candidate exit 1, receipt later at " + ordinaryCandidate)
	expect("Assembled candidate: none")
	expect("None of these show delivery")
}

// TestLedgerJudgedRuns checks supplied evidence, whose judged runs name their own revision and verdict,
// and proofs that nobody can have observed yet.
func TestLedgerJudgedRuns(t *testing.T) {
	t.Parallel()
	item := evidence.Item{Supplied: []string{"demo.txt"}, Conclusion: "matches"}
	later := item
	later.AfterRelease = true
	task := ChangeTask{
		Seq:                1,
		Status:             taskDone,
		Requirements:       []string{"R1", "R2"},
		Evidence:           item,
		Build:              TaskBuild{Base: "base", Revision: "candidate"},
		AdditionalEvidence: []evidence.Item{later},
		Red:                &EvidenceRun{ID: "red", Revision: "base", State: runEnded, Verdict: evidence.VerdictHolds},
		Green: &EvidenceRun{
			ID:       "green",
			Revision: "older",
			State:    runEnded,
			Verdict:  evidence.VerdictHolds,
		},
	}
	split := ChangeTask{Seq: 2, Status: TaskSplit, Contributes: []string{"R2"}}
	open := ChangeTask{Seq: 3, Status: taskOpen, Contributes: []string{"R2"}, Evidence: item}
	p := DeliveryProgress{Ledger: ledgerOf(ChangeRow{
		Candidate:    "assembled",
		Requirements: []ChangeRequirement{{ID: "R1", Text: "First"}, {ID: "R2", Text: "Second"}},
		Tasks:        []ChangeTask{task, split, open},
	}, nil)}
	got := strings.Join(p.LedgerLines(), "\n")
	for _, want := range []string{
		"Assembled candidate: assembled",
		"R1 First\n  T1 done proof 1: before exit 0, judged holds, run red at base" +
			" | candidate stale, exit 0, judged holds, run green at older",
		"  T1 done proof 2: due after release, unknown here",
		"R2 Second\n  T1 as under R1\n  T2 split (contributes): not delivered, no observation claimed\n" +
			"  T3 open (contributes): judged evidence in progress, read change_get task T3",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("ledger lacks %q:\n%s", want, got)
		}
	}
}

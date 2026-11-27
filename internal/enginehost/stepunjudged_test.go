package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// An unjudged step's done return that passes its checks ends done with no judge call and no verdict stored, though a
// Haiku caller is there to judge it.
func TestStepLoopUnjudgedEndsDoneWithoutHaikuJudge(t *testing.T) {
	t.Parallel()
	haiku := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("met", "the report is complete")}}
	f := newJudgeLoopFixture(t, haiku, func(cfg *stepRunConfig) { cfg.unjudged = true })
	_, done := f.start(t)

	f.run.Return(judgeLoopDone("only"))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	if got := haiku.callInputs(); len(got) != 0 {
		t.Errorf("judge called %d times for an unjudged step, want 0", len(got))
	}
	if len(row.Verdicts) != 0 {
		t.Errorf("stored %d verdicts, want 0: %+v", len(row.Verdicts), row.Verdicts)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for an unjudged step, want 0", len(got))
	}
}

// A start that sets Unjudged hands its run the setting and stores it on the step's row, and a start that leaves it
// unset is judged.
func TestStepsStartStoresUnjudgedAndHandsItsRunIt(t *testing.T) {
	t.Parallel()
	for _, unjudged := range []bool{true, false} {
		f := newStepStartFixture(t)
		start := stepStartWriting(stepWorktreeTestAddLinked(t, stepGitTestRepo(t)))
		start.Unjudged = unjudged

		id, err := f.steps.Start(t.Context(), start)
		if err != nil {
			t.Fatalf("Start (unjudged %v): %v", unjudged, err)
		}

		run, ok := f.sessions.first(t).Observer.(*stepRun)
		if !ok {
			t.Fatal("StartStep Observer is not a *stepRun")
		}
		if run.unjudged != unjudged {
			t.Errorf("step run unjudged = %v, want the start's %v", run.unjudged, unjudged)
		}
		row, err := f.steps.Status(t.Context(), id)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if row.Unjudged != unjudged {
			t.Errorf("step row unjudged = %v, want the start's %v", row.Unjudged, unjudged)
		}
	}
}

// A step re-adopted from a row stored unjudged is rebuilt unjudged, so a restart does not bring the judge back, and a
// row stored judged is rebuilt judged.
func TestReadoptRunKeepsTheRowsUnjudged(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_700_000_000, 0)
	for _, unjudged := range []bool{true, false} {
		s, _ := openStore(t)
		if err := s.ApplyEngine(t.Context(), []store.EngineOp{
			store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep},
			store.StepAdd{
				ID: stepLoopID, Agent: "implementer", Prompt: "do it", Schema: stepLoopSchema, Workspace: "/ws",
				Revision: "abc123", DoneValue: stepLoopDone, Owned: []string{"a.go"}, Unjudged: unjudged,
			},
		}, at); err != nil {
			t.Fatalf("store the step: %v", err)
		}
		row, err := s.Step(t.Context(), stepLoopID)
		if err != nil {
			t.Fatalf("read step row: %v", err)
		}
		steps := &Steps{store: s, now: func() time.Time { return at }}

		run, err := steps.readoptRun(t.Context(), row)
		if err != nil {
			t.Fatalf("readoptRun (unjudged %v): %v", unjudged, err)
		}
		if run.unjudged != unjudged {
			t.Errorf("re-adopted run unjudged = %v, want the row's %v", run.unjudged, unjudged)
		}
	}
}

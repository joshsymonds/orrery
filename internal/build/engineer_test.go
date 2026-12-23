package build

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestEngineerOwnsCorrection(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 1, Build: store.TaskBuild{Base: "agreed", Attempt: 2}}
	epic := store.ChangeRow{ID: "change", Base: "agreed", StoredBase: "rejected", Phase: "correcting"}
	brief := OrdinaryBrief(epic, task, gates.Gate{}, nil, "wrong punctuation", PreviousAttempt{})
	for _, want := range []string{"responsible Engineer", "step_start", "rejected", "wrong punctuation", "agreed"} {
		if !strings.Contains(brief, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// A different defect can be exposed by the same gate after a correction.
// Preserve the exact failed work. There is no request for a ruling here.
func TestEngineerCorrectsChangedWorkAtTheSameGate(t *testing.T) {
	t.Parallel()
	st := &correctionStore{excStore: excStore{calls: &excCalls{}}}
	runner := &Runner{store: st, now: excNow}
	task := store.ChangeTask{
		Seq:    1,
		Status: taskOpen,
		Build:  store.TaskBuild{Stage: StageVerify, Attempt: 2, Revision: "changed"},
		Rungs: []store.TaskRung{
			{Rung: 1, Outcome: store.RungFailed, Tree: "earlier", Signature: signatureOf(findingFacts("review"))},
		},
	}
	const key = "earlier decision"
	task.Build.Decisions = 1
	task.Build.Decided = remember("", seen{Name: "T1-request-1", Key: key, Remeasure: true})
	view := View{Epic: passEpic, Task: task, ReviewGates: []string{"review"}}
	issue := Action{
		Kind:   ActFail,
		Reason: "a second finding",
		Move:   store.RungMove{MovedBy: store.MovedByFinding, Gate: "review"},
	}
	if !runner.fail(t.Context(), store.ChangeRow{ID: passEpic}, view, issue) || len(st.ends) != 1 {
		t.Fatal("no correction checkpoint")
	}
	end := st.ends[0]
	if end.to.Stage != StageImplement || end.to.Attempt != 3 || end.move.Tree != "changed" || end.park != "" ||
		end.decision != nil {
		t.Fatalf("unnecessary handoff: %+v", end)
	}
	if _, kept := repeatOf(end.to.Decided, key); !kept || end.to.Decisions != 1 || remeasures(end.to.Decided) {
		t.Fatalf("lost previous decision or repeated a sample: %+v", end.to)
	}
	view.Task.Build = end.to
	for _, change := range []func(*View){
		func(v *View) { v.Paused = true },
		func(v *View) { v.Parked = true },
		func(v *View) { v.TaskParked = true },
	} {
		held := view
		change(&held)
		if next := Decide(held); next.Kind != ActNone {
			t.Errorf("correction ran during hold: %+v", next)
		}
	}
}

type correctionStore struct{ excStore }

func (s *correctionStore) CorrectTry(_ context.Context, _ string, _ int64, from, to store.TaskBuild,
	move store.RungMove, _ *store.TaskVersionInput, _ time.Time) error {
	s.ends = append(s.ends, excEnd{from: from, to: to, move: move})
	return nil
}

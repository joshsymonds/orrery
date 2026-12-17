package store

import (
	"bytes"
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
)

type baselineDeclaration struct{}

func (baselineDeclaration) ReadProofBlob(
	ctx context.Context,
	repo, host, base, path string,
) (string, []byte, bool, error) {
	object, data, found, err := (storedProofSource{}).ReadProofBlob(ctx, repo, host, base, path)
	return object, bytes.ReplaceAll(data, []byte("green"), []byte("red")), found, err
}

func TestInitialTaskProofAuthority(t *testing.T) {
	ctx := t.Context()
	f, auth, s, b := phaseStageFixture(t, baselineStage, evidence.PhaseRed, baselineDeclaration{})
	st := f.store
	proofExec(
		t,
		st,
		"UPDATE epic_tasks SET stage='red',attempt=0,revision='',base=$1,generation=2,rerun=3 WHERE epic=$2",
		s.ExecutionBase,
		s.Change,
	)
	proofExec(t, st, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", s.Change)
	s.Generation, s.Attempt, s.TaskStage, s.Requirement = 2, 3, baselineStage, "R7"
	task := ChangeTask{Seq: 1, Generation: 2, Evidence: runItem()}
	s.EvidenceDigest = proofHash([]byte(traceJSON(t, task.Evidence)))
	s.EvidenceRun = task.ProofRunID(task.UnitScope(s.Change), evidence.PhaseRed, 0, 3)
	run := EvidenceRun{
		ID:       s.EvidenceRun,
		Epic:     s.Change,
		Item:     s.Task,
		Revision: s.ExecutionBase,
		Phase:    evidence.PhaseRed,
		Spec:     task.Evidence,
		Created:  epicCreated(),
		Source:   evidence.SourceCaptured,
	}
	finish := func(t *testing.T, id string) {
		t.Helper()
		if err := st.RecordEvidenceCapture(ctx, id, runCapture()); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordEvidenceVerdict(ctx, id, runVerdict()); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func(t *testing.T, bad proof.ActivationSpec) {
		t.Helper()
		if _, err := st.PrepareStage(ctx, auth, bad, b); err == nil {
			t.Fatal("registered stale baseline")
		}
	}
	if err := st.AddEvidenceRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	t.Run("unfinished run", func(t *testing.T) { refuse(t, s) })
	finish(t, run.ID)
	t.Run("wrong run", func(t *testing.T) {
		other := run
		other.ID = task.ProofRunID(task.UnitScope(s.Change), evidence.PhaseRed, 1, 3)
		if err := st.AddEvidenceRun(ctx, other); err != nil {
			t.Fatal(err)
		}
		finish(t, other.ID)
		bad := s
		bad.EvidenceRun = other.ID
		refuse(t, bad)
	})
	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"wrong phase":          func(v *proof.ActivationSpec) { v.TaskStage = "task-candidate" },
		"wrong base":           func(v *proof.ActivationSpec) { v.ExecutionBase = "other" },
		"wrong slot":           func(v *proof.ActivationSpec) { one := uint32(1); v.Slot = &one },
		"wrong version":        func(v *proof.ActivationSpec) { v.TaskVersion++ },
		"wrong generation":     func(v *proof.ActivationSpec) { v.Generation++ },
		"wrong rerun":          func(v *proof.ActivationSpec) { v.Attempt++ },
		"wrong try":            func(v *proof.ActivationSpec) { v.Try++ },
		"foreign claim":        func(v *proof.ActivationSpec) { v.Requirement = "R3" },
		"omitted contribution": func(v *proof.ActivationSpec) { v.Requirement = "" },
		"wrong item":           func(v *proof.ActivationSpec) { v.EvidenceDigest = "changed" },
	} {
		t.Run(name, func(t *testing.T) { bad := s; mutate(&bad); refuse(t, bad) })
	}
	t.Run("completed unlinked baseline", func(t *testing.T) {
		ctx := t.Context()
		key, err := st.PrepareStage(ctx, auth, s, b)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.InspectDelivery(ctx, auth, key.Activation); err != nil {
			t.Fatal(err)
		}
		err = st.stageTransaction(ctx, auth, key, nil, func(g *proofGraph) error {
			c := &proofConsumer{
				Scope:       g.owner.scope(),
				Task:        s.Task,
				TaskVersion: s.TaskVersion,
				TaskTry:     s.Try,
				Slot:        s.Slot,
				Phase:       run.Phase,
				Requirement: s.Requirement,
				ConsumerId:  "baseline",
				Obligation:  "manual",
				Expectation: "links",
			}
			if check := g.consumer(ctx, c); check != nil {
				return check
			}
			other := run
			other.ID = task.ProofRunID(task.UnitScope(s.Change), evidence.PhaseRed, 1, 3)
			if g.runOwner(ctx, c, other) == nil {
				t.Fatal("consumer accepted substituted run")
			}
			return g.runOwner(ctx, c, run)
		})
		if err != nil {
			t.Fatal(err)
		}
		proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", s.Change)
		if _, err = st.InspectDelivery(ctx, auth, key.Activation); err == nil {
			t.Fatal("inspection accepted expired baseline")
		}
	})
	t.Run("outside live red", func(t *testing.T) {
		proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", s.Change)
		refuse(t, s)
	})
}

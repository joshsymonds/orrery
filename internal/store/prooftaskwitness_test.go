package store

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
)

// greenWitness is a task at its live green unit on try 2. The runner's completed green run at the solution revision is
// the receiver's evidence, and Decide has not linked it yet.
type greenWitness struct {
	st       *Store
	auth     proof.RunAuthority
	spec     proof.ActivationSpec
	binding  proof.StageBinding
	planned  ChangeTask
	solution string
}

// newGreenWitness puts T1 at green with its row at revision, and returns the pre-fix witness spec for the solution.
func newGreenWitness(t *testing.T, revision string) greenWitness {
	t.Helper()
	f, auth, s, b := phaseStageFixture(t, witnessStage, evidence.PhaseRed, baselineDeclaration{})
	w := greenWitness{st: f.store, auth: auth, binding: b, solution: strings.Repeat("5", 40)}
	proofExec(t, w.st, `UPDATE epic_tasks SET status='open',stage='green',attempt=2,rerun=0,generation=0,
 base=$1,revision=$2,green_run='' WHERE epic=$3`, s.ExecutionBase, revision, s.Change)
	proofExec(t, w.st, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", s.Change)
	w.planned = ChangeTask{Seq: 1, Evidence: runItem()}
	s.Try, s.TaskStage, s.Requirement, s.Solution = 2, witnessStage, "R7", w.solution
	s.EvidenceDigest = proofHash([]byte(traceJSON(t, runItem())))
	s.EvidenceRun = w.runID(s.Change, evidence.PhaseGreen, 2, 0)
	w.spec = s
	return w
}

// runID is the id the runner gives T1's unit, as build.RunID does.
func (w greenWitness) runID(change, phase string, attempt, rerun int64) string {
	return w.planned.ProofRunID(w.planned.UnitScope(change), phase, attempt, rerun)
}

// record stores a run of T1 the way the runner starts one. Delivery ownership follows the task's links at this moment.
func (w greenWitness) record(t *testing.T, id, phase, revision string) {
	t.Helper()
	run := EvidenceRun{
		ID: id, Epic: w.spec.Change, Item: w.spec.Task, Revision: revision, Phase: phase, Spec: runItem(),
		Created: epicCreated(), Source: evidence.SourceCaptured,
	}
	if err := w.st.AddEvidenceRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
}

// finish captures and judges a recorded run, ending it.
func (w greenWitness) finish(t *testing.T, id string) {
	t.Helper()
	capture := runCapture()
	capture.Exit = 0
	if err := w.st.RecordEvidenceCapture(t.Context(), id, capture); err != nil {
		t.Fatal(err)
	}
	if err := w.st.RecordEvidenceVerdict(t.Context(), id, runVerdict()); err != nil {
		t.Fatal(err)
	}
}

func (w greenWitness) refuse(t *testing.T, bad proof.ActivationSpec) {
	t.Helper()
	if _, err := w.st.PrepareStage(t.Context(), w.auth, bad, w.binding); err == nil {
		t.Fatal("registered a pre-fix witness for a run that is not the live green unit's", bad.EvidenceRun)
	}
}

func (w greenWitness) greenLink(t *testing.T) string {
	t.Helper()
	var linked string
	if err := w.st.read.QueryRowContext(t.Context(), "SELECT green_run FROM epic_tasks WHERE epic=$1 AND seq=1",
		w.spec.Change).Scan(&linked); err != nil {
		t.Fatal(err)
	}
	return linked
}

// TestUnlinkedGreenWitness: RequireSolution registers the pre-fix witness of the live green unit before Decide links its
// run, so the store must accept that exact completed run as it does a pending red. Substituted, stale and unowned runs
// stay refused, and the registration writes no provisional link.
func TestUnlinkedGreenWitness(t *testing.T) {
	ctx := t.Context()
	w := newGreenWitness(t, strings.Repeat("5", 40))
	s, st := w.spec, w.st
	w.record(t, s.EvidenceRun, evidence.PhaseGreen, w.solution)
	t.Run("unfinished green", func(t *testing.T) { w.refuse(t, s) })
	w.finish(t, s.EvidenceRun)
	// Each substitute is completed, current with the item and delivery-owned for R7 at the solution revision.
	for _, sub := range []struct {
		name, phase string
		try, rerun  int64
	}{
		{"rerun of the unit", evidence.PhaseGreen, 2, 1},
		{"earlier try", evidence.PhaseGreen, 1, 0},
		{"red run of the unit", evidence.PhaseRed, 2, 0},
	} {
		id := w.runID(s.Change, sub.phase, sub.try, sub.rerun)
		w.record(t, id, sub.phase, w.solution)
		w.finish(t, id)
		t.Run("substituted "+sub.name, func(t *testing.T) { bad := s; bad.EvidenceRun = id; w.refuse(t, bad) })
	}
	// R8 is linked after the run was recorded, so no delivery proof owns the run for it.
	proofExec(t, st, "INSERT INTO epic_task_contributes VALUES ($1,1,2,'R8')", s.Change)
	t.Run("unowned claim", func(t *testing.T) { bad := s; bad.Requirement = "R8"; w.refuse(t, bad) })
	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"unknown run":          func(v *proof.ActivationSpec) { v.EvidenceRun = "unknown" },
		"wrong solution":       func(v *proof.ActivationSpec) { v.Solution = strings.Repeat("6", 40) },
		"wrong base":           func(v *proof.ActivationSpec) { v.ExecutionBase = "other" },
		"wrong slot":           func(v *proof.ActivationSpec) { one := uint32(1); v.Slot = &one },
		"wrong version":        func(v *proof.ActivationSpec) { v.TaskVersion++ },
		"wrong generation":     func(v *proof.ActivationSpec) { v.Generation++ },
		"wrong rerun":          func(v *proof.ActivationSpec) { v.Attempt++ },
		"wrong try":            func(v *proof.ActivationSpec) { v.Try-- },
		"foreign claim":        func(v *proof.ActivationSpec) { v.Requirement = "R3" },
		"omitted contribution": func(v *proof.ActivationSpec) { v.Requirement = "" },
		"wrong item":           func(v *proof.ActivationSpec) { v.EvidenceDigest = "changed" },
	} {
		t.Run(name, func(t *testing.T) { bad := s; mutate(&bad); w.refuse(t, bad) })
	}
	t.Run("outside live green", func(t *testing.T) {
		proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", s.Change)
		w.refuse(t, s)
		proofExec(t, st, "UPDATE epic_tasks SET stage='green' WHERE epic=$1", s.Change)
	})
	key, err := st.PrepareStage(ctx, w.auth, s, w.binding)
	if err != nil {
		t.Fatal("pre-fix witness of the completed, unlinked green run:", err)
	}
	if _, err = st.InspectDelivery(ctx, w.auth, key.Activation); err != nil {
		t.Fatal("inspect pre-fix witness:", err)
	}
	if linked := w.greenLink(t); linked != "" {
		t.Fatalf("green link moved to %s before judgment", linked)
	}
	proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", s.Change)
	if _, err = st.InspectDelivery(ctx, w.auth, key.Activation); err == nil {
		t.Fatal("inspection kept the witness after the green unit ended unlinked")
	}
}

// TestUnlinkedGreenCandidateSlot: the candidate receiver of the same live green unit reads the run the transaction
// checked, before Decide links it. The pre-fix witness receiver, another phase and another try do not.
func TestUnlinkedGreenCandidateSlot(t *testing.T) {
	ctx := t.Context()
	w := newGreenWitness(t, strings.Repeat("5", 40))
	s, st := w.spec, w.st
	w.record(t, s.EvidenceRun, evidence.PhaseGreen, w.solution)
	w.finish(t, s.EvidenceRun)
	key, err := st.PrepareStage(ctx, w.auth, s, w.binding)
	if err != nil {
		t.Fatal(err)
	}
	err = st.stageTransaction(ctx, w.auth, key, nil, func(g *proofGraph) error {
		if g.owner.pendingGreen == nil || g.owner.pendingGreen.ID != s.EvidenceRun || g.owner.pendingRed != nil {
			t.Fatal("transaction did not check the unlinked green unit apart from the red overlay")
		}
		receiver := func(phase string, try int64) *proofConsumer {
			return &proofConsumer{
				Scope: g.owner.scope(), Task: s.Task, TaskVersion: s.TaskVersion, TaskTry: try, Slot: s.Slot,
				Requirement: s.Requirement, Phase: phase,
			}
		}
		if _, slot, _ := g.taskSlot(ctx, receiver(evidence.PhaseGreen, s.Try)); slot != nil {
			t.Fatal("pre-fix witness receiver read the unlinked green unit:", slot.ID)
		}
		// Exercise the candidate receiver of the same unit separately from its witness verification.
		g.owner.key.Stage, g.owner.spec.TaskStage = candidateStage, candidateStage
		g.owner.spec.Candidate, g.owner.spec.Solution = w.solution, ""
		g.owner.binding.Scope.Phases = []string{evidence.PhaseGreen}
		if _, slot, slotErr := g.taskSlot(ctx, receiver(evidence.PhaseGreen, s.Try)); slotErr != nil ||
			slot == nil || slot.ID != s.EvidenceRun {
			t.Fatal("candidate receiver did not read the unlinked green unit:", slot, slotErr)
		}
		if _, slot, _ := g.taskSlot(ctx, receiver(evidence.PhaseRed, s.Try)); slot != nil && slot.ID == s.EvidenceRun {
			t.Fatal("red receiver read the green unit")
		}
		if _, slot, slotErr := g.taskSlot(ctx, receiver(evidence.PhaseGreen, s.Try-1)); slotErr == nil {
			t.Fatal("earlier try read the green unit:", slot)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestUnlinkedGreenWitnessStaleRevision: the run with the unit's exact id was recorded at a solution the task has since
// moved past. Neither the old nor the new solution may register it.
func TestUnlinkedGreenWitnessStaleRevision(t *testing.T) {
	old := strings.Repeat("4", 40)
	w := newGreenWitness(t, old)
	w.record(t, w.spec.EvidenceRun, evidence.PhaseGreen, old)
	w.finish(t, w.spec.EvidenceRun)
	proofExec(t, w.st, "UPDATE epic_tasks SET revision=$1 WHERE epic=$2", w.solution, w.spec.Change)
	t.Run("current solution", func(t *testing.T) { w.refuse(t, w.spec) })
	t.Run("recorded solution", func(t *testing.T) { bad := w.spec; bad.Solution = old; w.refuse(t, bad) })
}

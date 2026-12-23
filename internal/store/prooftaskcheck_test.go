package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Exercise the additional slot at a nonzero retry. A late assignment
// must not be backfilled by replaying AddNodeCheck.
func TestCommandWitnessAuthority(t *testing.T) {
	ctx := t.Context()
	w := newGreenWitness(t, strings.Repeat("5", 40))
	spec := w.spec
	spec.Attempt = 3
	slot := uint32(1)
	spec.Slot = &slot
	task := w.planned
	task.Version = spec.TaskVersion
	task.AdditionalEvidence = []evidence.Item{task.Evidence}
	task.Build = TaskBuild{
		Stage:    evidence.PhaseGreen,
		Base:     spec.ExecutionBase,
		Revision: w.solution,
		Attempt:  spec.Try,
		Rerun:    spec.Attempt,
		ProofPos: 1,
	}
	proofExec(t, w.st, "UPDATE epic_tasks SET additional_evidence=$1,proof_pos=1,rerun=3 WHERE epic=$2",
		traceJSON(t, task.AdditionalEvidence), spec.Change)
	spec.EvidenceRun = task.CaptureCheckID(spec.Change, spec.Attempt)
	check := NodeCheck{ID: spec.EvidenceRun, Epic: spec.Change, Path: OrdinaryReceiptPath(1, 0, evidence.PhaseGreen, 1),
		Revision: w.solution, Argv: task.Evidence.Capture, Limit: task.Evidence.Limit}
	if err := w.st.AddNodeCheck(ctx, check, epicCreated()); err != nil {
		t.Fatal(err)
	}
	w.refuse(t, spec)
	if err := w.st.EndNodeCheck(ctx, check.ID, NodeCheckEnd{}, runEndedAt()); err != nil {
		t.Fatal(err)
	}
	proofExec(t, w.st, "INSERT INTO epic_task_contributes VALUES ($1,1,2,'R8')", spec.Change)
	if err := w.st.AddNodeCheck(ctx, check, epicCreated()); err != nil {
		t.Fatal(err)
	}
	late := spec
	late.Requirement = "R8"
	if _, err := w.st.PrepareStage(ctx, w.auth, late, w.binding); !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("late assignment: %v", err)
	}
	collected := task.ProofRunID(task.UnitScope(spec.Change), evidence.PhaseGreen, spec.Try, spec.Attempt)
	w.record(t, collected, evidence.PhaseGreen, w.solution)
	w.finish(t, collected)
	for name, mutate := range map[string]func(*proof.ActivationSpec){
		"wrong retry":      func(s *proof.ActivationSpec) { s.Attempt-- },
		"wrong try":        func(s *proof.ActivationSpec) { s.Try-- },
		"wrong version":    func(s *proof.ActivationSpec) { s.TaskVersion++ },
		"wrong generation": func(s *proof.ActivationSpec) { s.Generation++ },
		"primary slot":     func(s *proof.ActivationSpec) { s.Slot = new(uint32) },
		"foreign claim":    func(s *proof.ActivationSpec) { s.Requirement = "R3" },
		"unassigned":       func(s *proof.ActivationSpec) { s.Requirement = "" },
		"changed item":     func(s *proof.ActivationSpec) { s.EvidenceDigest = "different" },
		"prior receipt":    func(s *proof.ActivationSpec) { s.EvidenceRun = task.CaptureCheckID(spec.Change, spec.Attempt-1) },
		"collected run":    func(s *proof.ActivationSpec) { s.EvidenceRun = collected },
	} {
		t.Run(name, func(t *testing.T) { bad := spec; mutate(&bad); w.refuse(t, bad) })
	}
	key, err := w.st.PrepareStage(ctx, w.auth, spec, w.binding)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.st.InspectDelivery(ctx, w.auth, key.Activation); err != nil {
		t.Fatal(err)
	}
	// A baseline with the very same command at the base must not be
	// substituted for the independent pre-fix witness.
	red := check
	red.ID = "earlier-red"
	red.Path = OrdinaryReceiptPath(1, 0, evidence.PhaseRed, 1)
	red.Revision = spec.ExecutionBase
	if err = w.st.AddNodeCheck(ctx, red, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err = w.st.EndNodeCheck(ctx, red.ID, NodeCheckEnd{Exit: 1}, runEndedAt()); err != nil {
		t.Fatal(err)
	}
	err = w.st.stageTransaction(ctx, w.auth, key, nil, func(g *proofGraph) error {
		g.nodes["manifest"] = &proof.Record{
			Payload: &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{Argv: red.Argv}},
		}
		return g.nodeCheck(ctx, &v1.ProofRecord_Attempt{ManifestId: "manifest", Check: red.ID}, &physicalProof{})
	})
	if !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("witness borrowed the initial baseline: %v", err)
	}
	proofExec(t, w.st, "UPDATE epic_tasks SET rerun=4 WHERE epic=$1", spec.Change)
	if _, err = w.st.InspectDelivery(ctx, w.auth, key.Activation); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("prior rerun remained active: %v", err)
	}
	proofExec(t, w.st, "UPDATE epic_tasks SET rerun=3 WHERE epic=$1", spec.Change)
	later := check
	later.ID = "another-green"
	if err = w.st.AddNodeCheck(ctx, later, epicCreated()); err != nil {
		t.Fatal(err)
	}
	if err = w.st.EndNodeCheck(ctx, later.ID, NodeCheckEnd{Exit: 1}, runEndedAt()); err != nil {
		t.Fatal(err)
	}
	if _, err = w.st.InspectDelivery(ctx, w.auth, key.Activation); !errors.Is(err, proof.ErrStale) {
		t.Errorf("earlier success survived a later failed capture: %v", err)
	}
}

func TestSolutionClaimsRefuseMissingReceipt(t *testing.T) {
	st := plannedOrdinaryEpic(t)
	deliverOrdinaryTask(t, st)
	row, err := st.Epic(t.Context(), ordinaryEpic)
	if err != nil {
		t.Fatal(err)
	}
	task := row.Tasks[0]
	if claims, err := st.SolutionClaims(
		t.Context(),
		ordinaryEpic,
		task,
		0,
	); !errors.Is(err, proof.ErrStale) ||
		len(claims) != 0 {
		t.Fatalf("completed task without green receipt: %+v, %v", claims, err)
	}
}

// Exercise the projection over settled candidate rows in isolation. R8 has
// no matching activation and must not be queried for a check of R7.
func TestPriorSolutionClaims(t *testing.T) {
	for _, capture := range []bool{true, false} {
		for _, basis := range []proof.Basis{proof.Defect, proof.Preservation} {
			t.Run(fmt.Sprintf("%t/%s", capture, basis), func(t *testing.T) {
				ctx := t.Context()
				w := newGreenWitness(t, strings.Repeat("5", 40))
				task := w.planned
				task.Version, task.Requirements = w.spec.TaskVersion, []string{"R7", "R8"}
				task.AdditionalEvidence = []evidence.Item{task.Evidence}
				task.Build = TaskBuild{Stage: evidence.PhaseGreen, Base: w.spec.ExecutionBase,
					Revision: w.solution, Attempt: w.spec.Try}
				w.keepPriorClaim(t, &task, capture, basis)
				task.Build.ProofPos = 1
				got, err := w.st.PriorSolutionClaims(ctx, w.spec.Change, task, "R7")
				if err != nil || len(got) != 1 || got[0].Requirement != "R7" || got[0].Basis != basis {
					t.Fatalf("prior claim %v: %v", got, err)
				}
				if capture {
					if rows, err := w.st.SolutionClaims(ctx, w.spec.Change, task, 0); err != nil || len(rows) != 0 {
						t.Fatalf("open capture leaked to integration: %v, %v", rows, err)
					}
				}
				proofExec(
					t,
					w.st,
					"UPDATE proof_activations SET retired_reason='withdrawn' WHERE activation_key='prior'",
				)
				if rows, err := w.st.PriorSolutionClaims(ctx, w.spec.Change, task, "R7"); err == nil || len(rows) != 0 {
					t.Fatal("retired sibling still covers the control")
				}
			})
		}
	}
}

func (w greenWitness) keepPriorClaim(t *testing.T, task *ChangeTask, capture bool, basis proof.Basis) {
	t.Helper()
	ctx := t.Context()
	s := w.spec
	s.TaskStage, s.Candidate, s.Solution, s.Witness = candidateStage, w.solution, "", "witness"
	s.ClaimBasis, s.Claim = basis, &proof.ClaimExpectation{ItemDigest: s.EvidenceDigest}
	if capture {
		s.EvidenceRun = task.CaptureCheckID(s.Change, s.Attempt)
		check := NodeCheck{ID: s.EvidenceRun, Epic: s.Change, Path: OrdinaryReceiptPath(1, 0, evidence.PhaseGreen, 0),
			Revision: w.solution, Argv: task.Evidence.Capture, Limit: task.Evidence.Limit}
		if err := w.st.AddNodeCheck(ctx, check, epicCreated()); err != nil {
			t.Fatal(err)
		}
		if err := w.st.EndNodeCheck(ctx, check.ID, NodeCheckEnd{}, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	} else {
		task.AdditionalEvidence[0].Capture = nil
		task.Green = &EvidenceRun{ID: s.EvidenceRun, Epic: s.Change, Item: "T1",
			Phase: evidence.PhaseGreen, Revision: w.solution, Spec: task.Evidence}
	}
	proofExec(t, w.st, `INSERT INTO proof_activations(activation_key,change_id,candidate,identity_json,provisional)
 VALUES('prior',$1,$2,$3,0)`, s.Change, w.solution, []byte(traceJSON(t, s)))
	proofExec(t, w.st, `INSERT INTO proof_stage_progress
 (stage_key,activation_key,stage,gate,obligation,revision,disposition,explanation,request_id,application_id,verdict_id)
 VALUES('prior','prior','task-candidate','','proof',1,'settled','','request','application','verdict')`)
}

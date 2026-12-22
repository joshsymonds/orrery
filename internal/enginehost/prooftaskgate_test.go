package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type returnedProof struct {
	proof.UnavailableStages
	spec    proof.ActivationSpec
	key     proof.StageKey
	missing bool
}

func (*returnedProof) ResolveTaskProof(_ context.Context, req TaskProofRequest) (*TaskProofPlan, error) {
	if req.GateDigest != "reviewed" {
		return nil, proof.ErrStale
	}
	return &TaskProofPlan{Spec: proof.ActivationSpec{Actor: "driver", Authority: "pin"},
		Binding: proof.StageBinding{Stage: TaskGate, Gate: req.Gate}, Obligations: []string{"regression"}}, nil
}

func (s *returnedProof) PrepareStage(
	_ context.Context,
	_ proof.RunAuthority,
	spec proof.ActivationSpec,
	b proof.StageBinding,
) (proof.StageKey, error) {
	a, err := proof.FreezeActivation(spec)
	s.spec = spec
	s.key = proof.StageKey{Activation: a, Stage: b.Stage, Gate: b.Gate}
	return s.key, err
}

func (s *returnedProof) InspectDelivery(
	context.Context,
	proof.RunAuthority,
	proof.Activation,
) ([]proof.StageProgress, error) {
	if s.missing {
		return nil, nil
	}
	return []proof.StageProgress{
		{
			Key:         s.key,
			Obligation:  "regression",
			Revision:    1,
			Disposition: proof.Inapplicable,
			DecisionID:  "decision",
			Explanation: "unaffected package",
		},
	}, nil
}

func TestProofTaskGateReturn(t *testing.T) {
	t.Parallel()
	dir := stepGitTestRepo(t)
	base := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	tip := stepGitTestCommit(t, dir, map[string]string{"owned": "solution"})
	host := hostexec.NewLocal()
	slot := uint32(0)
	req := TaskProofRequest{Change: "change", Task: "T2", Step: "step", Gate: "check", GateDigest: "reviewed",
		Stage: TaskGate, Base: base, Version: 3, Try: 2, Slot: &slot}
	start := StepStart{ID: req.Step, Task: req.Task, Epic: req.Change, Revision: base, ProofGate: &req}
	gate, err := new(Steps).resolveStepGate(t.Context(), "", host, start)
	if err != nil {
		t.Fatal(err)
	}
	row := store.StepRow{GateName: gate.name, GateSource: gate.source, Gate: gate.argv}
	if stepRowRunsAgentGate(row) {
		t.Fatal("proof gate readopted as agent")
	}
	driver := new(returnedProof)
	r := &stepRun{
		stepRunConfig: stepRunConfig{
			taskStages: NewProofStages(driver),
			id:         req.Step,
			task:       req.Task,
			epic:       req.Change,
			start:      base,
			host:       host,
			dir:        dir,
			owned:      []string{"owned"},
			gateSource: row.GateSource,
			gateName:   row.GateName,
		},
		gateStart: make(chan struct{}),
	}
	checks, _, _, err := r.doneChecks(t.Context(), 2, "HEAD", nil, nil)
	if err != nil || len(checks) != 5 || !checks[4].OK || checks[4].Name != "gate" || driver.spec.Candidate != tip ||
		driver.spec.Round != 2 || driver.spec.ExecutionBase != base || driver.key.Gate != "check" {
		t.Fatalf("returned revision %s, stage %+v checks %+v err %v", tip, driver.spec, checks, err)
	}
	row.LoopRound, row.Checks = 2, checks
	if !TaskGateProved(row, tip) || TaskGateProved(row, base) {
		t.Fatal("stored return lost its exact revision")
	}
	driver.missing = true
	check := r.taskGateCheck(t.Context(), 2, tip)
	if check.OK || !strings.Contains(check.Detail, "missing regression") {
		t.Fatalf("missing stage: %+v", check)
	}
	r.taskStages = ProofStages{}
	if r.taskGateCheck(t.Context(), 2, tip).OK {
		t.Fatal("lost driver granted credit on restart")
	}
}

func TestTaskWitnessActivation(t *testing.T) {
	slot := uint32(0)
	req := TaskProofRequest{
		Stage:     TaskWitness,
		Change:    "change",
		Task:      "T1",
		Slot:      &slot,
		Base:      "before",
		Candidate: "solution",
	}
	freeze := func() proof.ActivationSpec {
		t.Helper()
		spec, err := req.activation(proof.ActivationSpec{Actor: "writer", Authority: "reviewed"})
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	first := freeze()
	req.Candidate = "replacement"
	second := freeze()
	if first.Candidate != req.Base || second.Candidate != req.Base || first.Solution != "solution" ||
		second.Solution != req.Candidate || first.InputDigest == second.InputDigest {
		t.Fatalf("witness revisions %+v, %+v", first, second)
	}
	req.Stage, req.Witness = TaskCandidate, "first"
	green := freeze()
	req.Witness = "reassessed"
	next := freeze()
	if green.Witness != "first" || next.Witness != req.Witness || green.InputDigest == next.InputDigest ||
		next.Candidate != second.Solution {
		t.Fatalf("candidate decisions %+v, %+v", green, next)
	}
}

type controlResolver struct{ returnedProof }

func (*controlResolver) ResolveTaskProof(_ context.Context, req TaskProofRequest) (*TaskProofPlan, error) {
	if req.Stage != TaskWitness {
		return nil, proof.ErrInvalid
	}
	return &TaskProofPlan{
		Binding: proof.StageBinding{Stage: req.Stage}, Obligations: []string{"control"},
		CheckControls: func(context.Context) error { return proof.ErrStale },
	}, nil
}

func TestSolutionChecksControlsBeforeSpending(t *testing.T) {
	t.Parallel()
	svc := new(controlResolver)
	stages := NewProofStages(svc)
	req := TaskProofRequest{Stage: TaskCandidate}
	if err := stages.RequireSolution(t.Context(), req, &TaskProofPlan{}); !errors.Is(err, proof.ErrStale) ||
		svc.key.Stage != "" {
		t.Fatalf("check before witness and candidate: %v, prepared %q", err, svc.key.Stage)
	}
}

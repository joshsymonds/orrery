package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Interrupt the first pass after durable judgment but before Decide can retain it.
type baselineRestart struct {
	*productionStages
	prepared proof.StageKey
}

func (r *baselineRestart) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	key, err := r.productionStages.PrepareStage(ctx, auth, spec, binding)
	if err != nil {
		return key, fmt.Errorf("baseline: %w", err)
	}
	if spec.Requirement != "R1" || spec.TaskStage != enginehost.TaskBaseline {
		return key, proof.ErrForbidden
	}
	r.prepared = key
	return key, proof.ErrUnavailable
}

type baselineBuild struct {
	build.Steps
	build.Evidence
	st     *store.Store
	starts []string
	steps  []string
	stale  bool
}

func (f *baselineBuild) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	f.steps = append(f.steps, start.ID)
	return start.ID, nil
}

func (f *baselineBuild) Status(_ context.Context, id string) (store.StepRow, error) {
	if len(f.steps) == 0 {
		return store.StepRow{}, store.ErrNoStep
	}
	return store.StepRow{ID: id}, nil
}

func (f *baselineBuild) RunTask(
	ctx context.Context,
	id, change string,
	seq int64,
	revision, phase string,
	retried bool,
) (store.EvidenceRun, error) {
	row, err := f.st.Epic(ctx, change)
	if err != nil {
		return store.EvidenceRun{}, fmt.Errorf("task: %w", err)
	}
	f.starts = append(f.starts, id)
	if f.stale {
		revision = "stale"
	}
	run := store.EvidenceRun{
		ID:       id,
		Epic:     change,
		Item:     fmt.Sprintf("T%d", seq),
		Revision: revision,
		Phase:    phase,
		Spec:     row.Tasks[0].RunItem(phase),
		Source:   evidence.SourceCaptured,
		Retried:  retried,
		Created:  routingNow(),
	}
	if err = f.st.AddEvidenceRun(ctx, run); err != nil {
		return run, fmt.Errorf("start: %w", err)
	}
	return run, nil
}

func TestProductionTaskBaseline(t *testing.T) {
	t.Run("restart before retention and additional contribution", func(t *testing.T) { productionBaseline(t, false) })
	t.Run("stale evidence cannot advance", func(t *testing.T) { productionBaseline(t, true) })
}

func productionBaseline(t *testing.T, stale bool) {
	t.Helper()
	ctx := t.Context()
	p, pin, stages, _ := proofProductionFixture(t)
	// Drive the isolated change exclusively through the passes below.
	p.host.stopFlow()
	<-p.host.flowDone
	writeRoutingFile(
		t,
		filepath.Join(p.getenv("XDG_CONFIG_HOME"), "orrery", "role-definitions.toml"),
		roleDefinitionsText("verifier", "warden", "planner", routingImplementer)+`writer_guide="Bounded work"`,
	)
	gate := store.EpicGate{
		Name:  "check",
		Argv:  []string{"/bin/true"},
		Limit: 60,
		Needs: []store.EpicGateNeed{{Pool: "gate", Count: 1}},
	}
	row := activationDelivery(t, p, pin, stages, []store.EpicGate{gate})
	turn, err := p.st.ClaimTurn(ctx, row.ID, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	plan := buildWiringPlan()
	task := &plan.Tasks[0]
	task.Requirements = nil
	task.Contributes = []string{"R1"}
	task.Evidence.Capture = []string{"/bin/true"}
	task.AdditionalEvidence = []evidence.Item{task.Evidence}
	if err = p.st.CompleteTurn(ctx, row.ID, turn.Seq, plan, routingNow()); err != nil {
		t.Fatal(err)
	}
	placement := &activationPlacement{
		productionStages: p,
		finish:           true,
		sources: []*v1.ProofRecord_Input{
			{
				Name:       "source",
				Identity:   pin.Base,
				Sha256:     pin.SHA256,
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				Provenance: "controlled",
			},
		},
	}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	p.driver = enginehost.ProofStageDriver{StageService: placement, Runs: runs}
	p.StageDecisions, p.StageScheduling = p.driver, p.driver
	f := &baselineBuild{st: p.st, stale: stale}
	cfg := build.Config{
		Store:       p.st,
		Steps:       f,
		Evidence:    f,
		ProofStages: p,
		StateDir:    t.TempDir(),
		Getenv:      p.getenv,
		Now:         routingNow,
	}
	pass := func() store.ChangeTask {
		build.New(cfg).PassTasks(ctx, row.ID, []int64{1})
		epic, readErr := p.st.Epic(ctx, row.ID)
		if readErr != nil || epic.Parked != "" {
			t.Fatalf("read %v park %s", readErr, epic.Parked)
		}
		return epic.Tasks[0]
	}
	current := pass()
	for slot := range 2 {
		id := build.RunID(row.ID, current, build.StageRed, 0, 0)
		if len(f.starts) != slot+1 || f.starts[slot] != id || current.Build.Attempt != 0 ||
			current.Build.Stage != build.StageRed ||
			current.Build.ProofPos != int64(slot) ||
			current.ProofRed() != nil {
			t.Fatalf("slot %d starts %v build %+v", slot, f.starts, current.Build)
		}
		if err = p.st.RecordEvidenceCapture(ctx, id, store.EvidenceCapture{At: routingNow()}); err != nil {
			t.Fatal(err)
		}
		if err = p.st.RecordEvidenceVerdict(
			ctx,
			id,
			store.EvidenceVerdict{Verdict: "holds", Reason: "controlled", Passed: true, At: routingNow()},
		); err != nil {
			t.Fatal(err)
		}
		if slot == 0 && !stale {
			restart := &baselineRestart{productionStages: p}
			cfg.ProofStages = restart
			interrupted := pass()
			if restart.prepared.Key() == "" || interrupted.Build.RedRun != "" || interrupted.Build.Attempt != 0 ||
				placement.launches != 1 ||
				len(f.starts) != 1 {
				t.Fatalf("before retention: %+v", interrupted.Build)
			}
			cfg.ProofStages = p
		}
		current = pass()
		if stale {
			if current.Build.RedRun != "" || current.Build.Stage != build.StageRed || len(f.steps) != 0 ||
				len(f.starts) != 1 {
				t.Fatal(current.Build)
			}
			return
		}
		if current.Build.RedRun != f.starts[0] || placement.launches != slot+1 {
			t.Fatalf("launches %d build %+v", placement.launches, current.Build)
		}
	}
	current = pass()
	if current.Build.Stage != build.StageImplement || current.Build.Attempt != 1 ||
		current.Build.ProofRuns != f.starts[1] ||
		current.Build.GreenRun != "" ||
		len(f.starts) != 2 ||
		len(f.steps) != 1 ||
		current.Build.Step != f.steps[0] {
		t.Fatalf("starts %v steps %v build %+v", f.starts, f.steps, current.Build)
	}
}

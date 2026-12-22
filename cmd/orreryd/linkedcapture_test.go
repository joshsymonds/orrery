package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// linkedStages keeps the authority of each Requirement's stage and can lose the daemon before one settles.
type linkedStages struct {
	*productionStages
	auths map[string]proof.RunAuthority
	stop  string
}

// unsettledStages loses the progress of a borrowed review after it is filed.
type unsettledStages struct{ *activationPlacement }

func (unsettledStages) CompleteStage(context.Context, proof.RunAuthority, proof.StageProgress) error {
	return proof.ErrUnavailable
}

func (s *linkedStages) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	key, err := s.productionStages.PrepareStage(ctx, auth, spec, binding)
	if spec.TaskStage == enginehost.TaskBaseline {
		auth.Access.Stage = key
		s.auths[spec.Requirement] = auth
		if err == nil && spec.Requirement == s.stop {
			return key, proof.ErrUnavailable
		}
	}
	return key, err
}

// linkedVerifier records which Requirement each judgment answered for.
type linkedVerifier struct {
	*activationPlacement
	refuse  string
	applied []string
	reviews []string
}

func (v *linkedVerifier) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	req := j.Request.GetRequest()
	id := req.GetReceiver().GetRequirement()
	answer, err := v.activationPlacement.Decide(ctx, j)
	if err != nil {
		return nil, err
	}
	switch {
	case req.GetReview() != nil:
		v.reviews = append(v.reviews, id)
	case req.GetApplicability() != nil:
		v.applied = append(v.applied, id)
		if id == v.refuse && req.GetApplicability().GetSource().GetRequirement() != id {
			answer.State = v1.ProofRecord_OUTCOME_MISSING
			answer.Reason = baselineGap
			app := answer.GetDecision().GetApplicability()
			app.Applicable = answer.State
			app.Coverage.Gaps = []string{baselineGap}
		}
	}
	return answer, nil
}

type linkedCase struct {
	*baselineFixture
	stages   *linkedStages
	verifier *linkedVerifier
}

// failedCommand reports the usual baseline, a command that fails before the change.
type failedCommand struct{ *activationPlacement }

func (f failedCommand) Observe(
	ctx context.Context,
	auth proof.RunAuthority,
	work proof.RunWork,
	retain func(*proof.Record) error,
) (*v1.ProofRecord_Executed, error) {
	return f.activationPlacement.Observe(ctx, auth, work, func(record *proof.Record) error {
		record.GetObservation().Members[0].State = v1.ProofRecord_OUTCOME_FAILED
		return retain(record)
	})
}

func newLinkedCase(t *testing.T) *linkedCase {
	t.Helper()
	return newLinkedCaseWithPolicy(t, "")
}

func newLinkedCaseWithPolicy(t *testing.T, policy string) *linkedCase {
	t.Helper()
	b := newBaselineFixture(t, baselineSetup{commandOnly: true, twoClaims: true, writerPolicy: policy})
	b.commandChecks(t, nil)
	c := &linkedCase{
		baselineFixture: b,
		stages:          &linkedStages{productionStages: b.productionStages, auths: map[string]proof.RunAuthority{}},
		verifier:        &linkedVerifier{activationPlacement: b.activationPlacement},
	}
	c.cfg.ProofStages = c.stages
	services := &c.driver.Runs.Services
	app, ok := services.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", services.Application)
	}
	app.Model = c.verifier
	services.Application, services.Model = app, c.verifier
	c.commandReceipt(t, build.StageRed, 1)
	return c
}

// settle judges both baselines, then loses the daemon before the build can
// consume them. Their activations stay live and can be inspected.
func (c *linkedCase) settle(t *testing.T) {
	t.Helper()
	c.stages.stop = "R2"
	if task := c.pass(t); task.Build.Stage != build.StageRed || len(c.build.steps) != 0 {
		t.Fatalf("the interrupted baseline advanced: %+v", task.Build)
	}
}

func (c *linkedCase) progress(t *testing.T, id string) proof.StageProgress {
	t.Helper()
	auth := c.stages.auths[id]
	rows, err := c.st.InspectDelivery(t.Context(), auth, auth.Access.Stage.Activation)
	if err != nil || len(rows) != 1 || !rows[0].Resolved() {
		t.Fatalf("%s: want one settled baseline, got %+v, error %v", id, rows, err)
	}
	return rows[0]
}

func observed(row proof.StageProgress) []string {
	return row.Verdicts.GetExecution().GetObservationIds()
}

// One capture of the Task's command serves both Requirements it links. Each
// still has its own applicability decision, reviewer verdict and progress.
func TestLinkedBaselineSharesOneCapture(t *testing.T) {
	t.Parallel()
	c := newLinkedCase(t)
	c.failRequirement = "R2"
	c.settle(t)
	if c.launches != 1 {
		t.Fatalf("want one physical capture for R1 and R2, got %d", c.launches)
	}
	first, second := c.progress(t, "R1"), c.progress(t, "R2")
	if !slices.Equal(observed(first), observed(second)) || first.ApplicationID == second.ApplicationID ||
		first.VerdictID == second.VerdictID {
		t.Fatalf("want one observation under two reviews, got %+v and %+v", first, second)
	}
	both := []string{"R1", "R2"}
	if !slices.Equal(c.verifier.applied, both) || !slices.Equal(c.verifier.reviews, both) {
		t.Fatalf("judgments: applied %v, reviewed %v", c.verifier.applied, c.verifier.reviews)
	}
	if first.Verdicts.Assertion.Outcome != v1.ProofRecord_OUTCOME_SUCCEEDED ||
		second.Verdicts.Assertion.Outcome != v1.ProofRecord_OUTCOME_FAILED {
		t.Fatalf("verdict crossed Requirements: R1 %v, R2 %v", first.Verdicts.Assertion, second.Verdicts.Assertion)
	}
	// Re-entry reads both settlements. It judges and measures nothing again.
	c.stages.stop = ""
	task := c.pass(t)
	if task.Build.Stage != build.StageImplement || len(c.build.steps) != 1 || c.launches != 1 ||
		!slices.Equal(c.verifier.applied, both) || !slices.Equal(c.verifier.reviews, both) {
		t.Fatalf("replay: %d launches, applied %v, reviewed %v, build %+v",
			c.launches, c.verifier.applied, c.verifier.reviews, task.Build)
	}
}

func TestLinkedBaselineMeasuresAgain(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*linkedCase){
		"different inputs": func(c *linkedCase) { c.changedChange, c.changedRequirement = c.change, "R2" },
		"verifier refusal": func(c *linkedCase) { c.verifier.refuse = "R2" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newLinkedCase(t)
			change(c)
			c.settle(t)
			if first, second := c.progress(t, "R1"), c.progress(t, "R2"); c.launches != 2 ||
				slices.Equal(observed(first), observed(second)) {
				t.Fatalf("want a capture of its own for R2, got %d launches, R1 %v, R2 %v",
					c.launches, observed(first), observed(second))
			}
		})
	}
}

func TestLinkedBaselineSharesFailedCommand(t *testing.T) {
	t.Parallel()
	c := newLinkedCase(t)
	c.driver.Runs.Services.Executor = failedCommand{c.activationPlacement}
	c.settle(t)
	if first, second := c.progress(t, "R1"), c.progress(t, "R2"); c.launches != 1 ||
		!slices.Equal(observed(first), observed(second)) {
		t.Fatalf("want one failed capture for both, got %d launches, R1 %v, R2 %v",
			c.launches, observed(first), observed(second))
	}
}

// A policy that asks for a fresh sample gets one for each Requirement.
func TestLinkedBaselineKeepsFreshSamples(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("../..", proof.StagePolicyPath))
	if err != nil {
		t.Fatal(err)
	}
	const shared = "stage = \"task-baseline\"\nscope = { required = true, phases"
	policy := strings.Replace(string(data), shared,
		"stage = \"task-baseline\"\nscope = { required = true, fresh = true, phases", 1)
	if policy == string(data) {
		t.Fatal("baseline binding not found")
	}
	c := newLinkedCaseWithPolicy(t, policy)
	c.settle(t)
	if first, second := c.progress(t, "R1"), c.progress(t, "R2"); c.launches != 2 ||
		slices.Equal(observed(first), observed(second)) {
		t.Fatalf("fresh baselines shared a sample: %d launches, R1 %v, R2 %v",
			c.launches, observed(first), observed(second))
	}
}

// Withdrawing the borrower leaves the producer's credit. Withdrawing the
// producer leaves no live source for the borrower to cite.
func TestLinkedBaselineWithdrawal(t *testing.T) {
	t.Parallel()
	for _, withdrawn := range []string{"R1", "R2"} {
		t.Run(withdrawn, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			c := newLinkedCase(t)
			c.settle(t)
			c.progress(t, "R1")
			c.progress(t, "R2")
			auth := c.stages.auths[withdrawn]
			if err := c.InvalidateStage(ctx, auth, auth.Access.Stage.Activation, "withdrawn"); err != nil {
				t.Fatal(err)
			}
			if withdrawn == "R2" {
				c.progress(t, "R1")
				return
			}
			other := c.stages.auths["R2"]
			rows, err := c.st.InspectDelivery(ctx, other, other.Access.Stage.Activation)
			if !errors.Is(err, proof.ErrStale) && !errors.Is(err, proof.ErrForbidden) {
				t.Fatalf("R2 kept credit from a withdrawn capture: %+v, error %v", rows, err)
			}
		})
	}
}

// The verdict can commit before its progress. The next pass settles the same
// review without another judgment or capture.
func TestLinkedBaselineResumesFiledReview(t *testing.T) {
	t.Parallel()
	c := newLinkedCase(t)
	c.driver.StageService = unsettledStages{c.activationPlacement}
	c.pass(t)
	if c.launches != 1 || len(c.verifier.reviews) != 2 {
		t.Fatalf("interrupted: %d launches, reviews %v", c.launches, c.verifier.reviews)
	}
	c.driver.StageService = c.activationPlacement
	c.settle(t)
	c.progress(t, "R2")
	if c.launches != 1 || !slices.Equal(c.verifier.reviews, []string{"R1", "R2"}) {
		t.Fatalf("resumed: %d launches, reviews %v", c.launches, c.verifier.reviews)
	}
}

// Only a baseline shared by several Requirements names the Task capture alone.
// Its sealed inputs are then the same for each of them.
func TestTaskClaimNamesSharedCapture(t *testing.T) {
	t.Parallel()
	c := newLinkedCase(t)
	c.pass(t)
	epic, err := c.st.Epic(t.Context(), c.change)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(epic store.ChangeRow, id string) proof.RecipeClaim {
		var spec proof.ActivationSpec
		identity := c.stages.auths[id].Access.Stage.Activation.Identity()
		if jsonErr := json.Unmarshal([]byte(identity), &spec); jsonErr != nil {
			t.Fatal(jsonErr)
		}
		claims, _, claimErr := taskClaim(epic, spec, &v1.ProofRecord_Agreement{Contract: "c"}, "red")
		if claimErr != nil || len(claims) != 1 {
			t.Fatalf("%s claims %+v, error %v", id, claims, claimErr)
		}
		return claims[0]
	}
	for _, id := range []string{"R1", "R2"} {
		if got := claim(epic, id); got.Requirement != "" || got.Task != "T1" || got.Run == "" {
			t.Errorf("%s: want the Task capture, got %+v", id, got)
		}
	}
	epic.Tasks[0].Contributes = []string{"R1"}
	if got := claim(epic, "R1"); got.Requirement != "R1" {
		t.Errorf("a single Requirement lost its claim: %+v", got)
	}
}

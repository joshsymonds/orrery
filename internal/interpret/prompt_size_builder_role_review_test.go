package interpret

import (
	"context"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
)

// TestPromptSizeBuilderRoleNamesEachBuildersStart: each builder of the review, gate triage, task integrate and verify steps
// sets its role name on the start it makes, so the step's row names the builder that wrote its prompt. Each case makes the
// start through the fakes the builder's own tests use, and its subtest is named by the role it expects.
func TestPromptSizeBuilderRoleNamesEachBuildersStart(t *testing.T) {
	t.Parallel()
	cases := []struct {
		role  string
		start func(t *testing.T) enginehost.StepStart
	}{
		{
			role: "epic-reviewer",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				start, err := NewEpicReviewers().Start(
					context.Background(), rvEpic(rvModel()), "correctness", "base111", "frozen222", nil, nil)
				if err != nil {
					t.Fatalf("Start: %v", err)
				}
				return start
			},
		},
		{
			role: "closure-verifier",
			start: func(*testing.T) enginehost.StepStart {
				return closureStart(rpEpic(), "frozen111", "rev222", rpFinding(), "step-9", "verifier")
			},
		},
		{
			role: "run-cost-reviewer",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				s, epic, candidate, _ := costReviewerSetup(t)
				return costReviewerStartOf(t, s, epic, candidate)
			},
		},
		{
			role: "gate-triage",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				rig := newStepGateRig(t, roleFile(t, fmt.Sprintf("triage = %q\n", triageAgent)), "done", stepGateFlake)
				if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err != nil {
					t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
				}
				return onlyStepGateStart(t, rig.steps)
			},
		},
		{
			role: "task-integrator",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				return newRoundWorld(t).roundStart(1)
			},
		},
		{
			role: "triage",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				w, candidate := triageWorld(t)
				nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 1"), 1, "lint failed")
				w.pass()
				return w.triageAt(candidate)
			},
		},
		{
			role: "review-verifier",
			start: func(t *testing.T) enginehost.StepStart {
				t.Helper()
				w := newVerifyWorld(t, map[string]string{roleVerify: verifyAgent, roleJudge: verifyJudgeAgent})
				return verifyStart(t, w, kinds.VerifyID(runAt(t, w.s, integrateBatch), 0, 0))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			t.Parallel()
			if got := tc.start(t).Role; got != tc.role {
				t.Errorf("start Role = %q, want %q", got, tc.role)
			}
		})
	}
}

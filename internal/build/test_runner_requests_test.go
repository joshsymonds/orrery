package build

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// passRequestsReview is the kept return of a review gate that failed with one finding and asked for a test run. The
// review's own step ran it before it ended, as node checks of the step.
const passRequestsReview = `{"status":"done","findings":[{"id":"F1","claim":"the thing is wrong","citation":"R1",` +
	`"location":"thing.go:3","evidence":"line 3","verify_by":"run it"}],` +
	`"test_runner_requests":[{"command":"go test ./internal/thing","revision":""}],"results":[{"result":"fails"}]}`

// requestsFixture returns a fixture whose task's review gate, with verify on, has ended failed with kept return ret,
// and whose build is at that review, so the next pass stores the review.
func requestsFixture(t *testing.T, ret string) *passFixture {
	t.Helper()
	review := agentReviewer("review")
	review.Verify = true
	f := newPassFixtureWith(t, []reviewers.Reviewer{review})
	f.pass()
	f.setGreen(1, evidence.VerdictHolds)
	f.setBuild(store.TaskBuild{
		Stage: StageReview, Base: f.base, Attempt: 1, Revision: f.base, GreenRun: f.runID(StageGreen, 1, 0),
	})
	f.setStep(passStep(StageReview, 1, 0), endGateFailed, ret)
	return f
}

// TestTestRunnerRequestsAreTheReviewStepsOwn: a failed review whose return asked for test runs goes straight to its
// verifier. The build starts no step to run them, since the review's own step ran them and the reviewer judged with
// their output before its step ended.
func TestTestRunnerRequestsAreTheReviewStepsOwn(t *testing.T) {
	t.Parallel()
	f := requestsFixture(t, passRequestsReview)
	f.pass()
	if len(f.steps.starts) != 1 {
		t.Fatalf("Start calls = %d after the review, want the verifier alone", len(f.steps.starts))
	}
	if start := f.lastStart(); start.ID != passStep(StageVerify, 1, 0) || start.Agent != "claude-verify" {
		t.Errorf("start %s on %s, want finding 0's verifier under its derived id", start.ID, start.Agent)
	}
}

// TestTestRunnerRequestsOutputReachesVerifier: the verifier of a finding is given the test runs the review's step ran,
// its node checks, with each one's command, revision, exit and output, under their heading.
func TestTestRunnerRequestsOutputReachesVerifier(t *testing.T) {
	t.Parallel()
	f := requestsFixture(t, passRequestsReview)
	ctx := context.Background()
	review := passStep(StageReview, 1, 0)
	run := store.NodeCheck{
		ID: "0123456789abcdef0123456789abcdef", Epic: passEpic, Step: review, Path: "step " + review + " round 1",
		Revision: f.base, Argv: []string{"sh", "-c", "go test ./internal/thing"}, Limit: 60,
	}
	if err := f.store.AddNodeCheck(ctx, run, passClock()); err != nil {
		t.Fatalf("AddNodeCheck: %v", err)
	}
	end := store.NodeCheckEnd{Exit: 1, Stdout: "--- FAIL: TestThing\n"}
	if err := f.store.EndNodeCheck(ctx, run.ID, end, passClock()); err != nil {
		t.Fatalf("EndNodeCheck: %v", err)
	}
	f.pass()

	verifier := f.lastStart()
	if verifier.ID != passStep(StageVerify, 1, 0) {
		t.Fatalf("last start %s, want the verifier of finding 0", verifier.ID)
	}
	stored, err := f.store.NodeCheck(ctx, run.ID)
	if err != nil {
		t.Fatalf("NodeCheck: %v", err)
	}
	block := testRunsHeading + "\n" + strings.Join(enginehost.GateRunLines([]store.NodeCheck{stored}), "\n")
	if !strings.Contains(verifier.Prompt, block) {
		t.Errorf("verifier prompt does not carry the review step's test run %q:\n%s", block, verifier.Prompt)
	}
	for _, want := range []string{"Test run 1: go test ./internal/thing", "Exit: 1", "--- FAIL: TestThing"} {
		if !strings.Contains(verifier.Prompt, want) {
			t.Errorf("verifier prompt lacks %q:\n%s", want, verifier.Prompt)
		}
	}
}

// TestTestRunnerRequestsNoneLeavesVerifierPromptWithout: a review step that ran no test runs gives its verifier no
// test run block.
func TestTestRunnerRequestsNoneLeavesVerifierPromptWithout(t *testing.T) {
	t.Parallel()
	f := requestsFixture(t, passRequestsReview)
	f.pass()
	if prompt := f.lastStart().Prompt; strings.Contains(prompt, testRunsHeading) {
		t.Errorf("verifier prompt of a review with no test runs has a test run block:\n%s", prompt)
	}
}

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type interruptedAssessment struct {
	*commandStages
	at       string
	requests []*proof.Record
	keys     []proof.StageKey
}

const assessmentProblem = "review fields disagree on the cited lines"

func (s *interruptedAssessment) ReviewTaskCommand(
	ctx context.Context,
	auth proof.RunAuthority,
	req *proof.Record,
) (*v1.ProofRecord_Verdicts, error) {
	key := auth.Access.Stage
	s.requests = append(s.requests, proto.CloneOf(req))
	s.keys = append(s.keys, key)
	if key.Stage == s.at {
		if key.Stage == enginehost.TaskWitness {
			return nil, &proof.CommandAssessmentError{Issue: assessmentProblem}
		}
		return nil, &enginehost.WitnessStepError{Step: "assessor", End: "checks_failed", Reason: assessmentProblem}
	}
	return s.commandStages.ReviewTaskCommand(ctx, auth, req)
}

func TestTaskAssessmentRetryUsesStoredObservation(t *testing.T) {
	for _, at := range []string{enginehost.TaskWitness, enginehost.TaskCandidate} {
		t.Run(at, func(t *testing.T) {
			ctx := t.Context()
			b := newBaselineFixture(t, baselineSetup{commandOnly: true})
			b.commandChecks(t, nil)
			s := &interruptedAssessment{
				commandStages: &commandStages{activationPlacement: b.activationPlacement},
				at:            at,
			}
			b.cfg.ProofStages = s
			b.driver.Runs.Services.Model = s
			b.commandReceipt(t, build.StageRed, 1)
			b.pass(t)
			writer := &b.build.writer
			writeRoutingFile(t, filepath.Join(writer.Workspace, "wiring.go"), "package wiring\n")
			buildWiringGit(t, writer.Workspace, "add", "wiring.go")
			buildWiringGit(t, writer.Workspace, "commit", "-qm", "wire the build")
			head := buildWiringGit(t, writer.Workspace, "rev-parse", "HEAD")
			writer.End = "done"
			writer.Result = fmt.Sprintf(`{"summary":"wired","commit":%q}`, head)
			green := b.commandReceipt(t, build.StageGreen, 0)
			parked := b.pass(t)
			n := len(s.requests)
			if !parked.Park.Parked() || parked.Build.Stage != build.StageGreen || parked.Build.Revision != head ||
				n == 0 ||
				!strings.Contains(parked.Park.Reason, assessmentProblem) ||
				!strings.Contains(parked.Park.Reason, green.ID) ||
				!strings.Contains(parked.Park.Reason, "retry_task") ||
				!strings.Contains(parked.Park.Reason, "same") {
				t.Fatalf("need an actionable assessment park, got %+v build %+v", parked.Park, parked.Build)
			}
			first := s.requests[n-1]
			if !strings.Contains(parked.Park.Reason, first.GetRequest().GetReview().ObservationIds[0]) {
				t.Fatalf("missing exact observation in %s", parked.Park.Reason)
			}
			if again := b.pass(t); again.Park != parked.Park || len(s.requests) != n || b.launches != 1+n {
				t.Fatalf("wait churned: %+v judgments %d launches %d", again.Park, len(s.requests), b.launches)
			}
			held, err := b.st.StageRunAuthorities(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, auth := range held {
				if auth.Access.Stage == s.keys[n-1] {
					t.Fatal("startup would dispatch the parked assessment without a planner decision")
				}
			}
			turn, err := b.st.ClaimTurn(ctx, b.change, routingNow())
			if err != nil {
				t.Fatal(err)
			}
			s.at = ""
			b.takeAction(
				t,
				turn.Seq,
				store.EpicActionInput{Kind: store.ActionRetryTask, Task: 1, Reason: "Inspect the individual lines"},
			)
			if at == enginehost.TaskWitness {
				// Simulate a restart after the controller writes the release
				// and before it delivers the rejected return to the verifier.
				released := parked.Build
				released.Held, released.Decided = "", ""
				if err = b.st.SetTaskBuild(ctx, b.change, 1, parked.Build, released); err != nil {
					t.Fatal(err)
				}
				ready, listErr := b.st.StageRunAuthorities(ctx)
				if listErr != nil {
					t.Fatal(listErr)
				}
				for _, auth := range ready {
					if auth.Access.Stage == s.keys[n-1] {
						t.Fatal("startup would start the verifier without the controller's diagnostic")
					}
				}
			}
			done := b.pass(t)
			if len(s.requests) <= n || !strings.Contains(s.requests[n].Reason, assessmentProblem) {
				t.Errorf("reassessment did not receive the rejected return's diagnostic")
			}
			if at == enginehost.TaskWitness && len(s.requests) > n+1 &&
				strings.Contains(s.requests[n+1].Reason, assessmentProblem) {
				t.Error("candidate received feedback from a different review")
			}
			checks, err := b.st.NodeChecks(ctx, b.change)
			if err != nil || done.Status != "done" || len(checks) != 2 || b.launches != 3 || len(b.build.steps) != 1 ||
				len(s.requests) != 3 ||
				s.keys[n] != s.keys[n-1] ||
				!proto.Equal(first.GetRequest(), s.requests[n].GetRequest()) {
				t.Fatalf(
					"want same scoped assessment and one solution, got task %+v, captures %d (%v), launches %d, writers %d, reviews %d",
					done.Build,
					len(checks),
					err,
					b.launches,
					len(b.build.steps),
					len(s.requests),
				)
			}
		})
	}
}

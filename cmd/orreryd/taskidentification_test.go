package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// identifyingStages leaves identification to the production stages, their store and a real step loop.
type identifyingStages struct{ *commandStages }

func (s identifyingStages) ResolveTaskProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	return s.productionStages.ResolveTaskProof(ctx, req)
}

// identifyingSessions answers for the verifier's model. It doubts the witness of each Requirement the first time it is
// asked, and names it the next time.
type identifyingSessions struct {
	remoteGrantStepSessions
	asked []string
}

func (s *identifyingSessions) StartStep(ctx context.Context, step enginehost.StepSession) error {
	_, tail, found := strings.Cut(step.Prompt, " The full Requirement ")
	link, _, _ := strings.Cut(tail, " ")
	if !found || !strings.Contains(step.Prompt, "Before running the capture, identify the specific assertion") {
		return errors.New("unexpected verifier question")
	}
	doubts := []string{}
	if !slices.Contains(s.asked, link) {
		doubts = append(doubts, "which file shows "+link)
	}
	s.asked = append(s.asked, link)
	answer, err := json.Marshal(map[string]any{
		"status": "done", "reason": "Read the solution source", "uncertainties": doubts,
		"assertion": "wiring.go exists", "tests": []string{}, "literal": "", "basis": "direct",
	})
	if err != nil {
		return fmt.Errorf("encode identification: %w", err)
	}
	if err := s.remoteGrantStepSessions.StartStep(ctx, step); err != nil {
		return err
	}
	started := <-s.started
	started.Observer.Return(session.TurnEnded{StructuredOutput: answer})
	return nil
}

// The retry marker belongs to the capture, so every link of the task receives it. A link whose witness is already
// identified must recover that answer from its activation when a sibling's doubt is retried.
func TestIdentificationRetryAsksOnlyTheUnresolvedLink(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBaselineFixture(t, baselineSetup{commandOnly: true, twoClaims: true})
	b.commandChecks(t, nil)
	writer := remoteGrantWriter(t, b.st)
	sessions := &identifyingSessions{remoteGrantStepSessions: remoteGrantStepSessions{
		writer: writer, started: make(chan enginehost.StepSession, 1),
	}}
	installed := b.host.steps
	b.host.steps = enginehost.NewSteps(enginehost.StepsConfig{
		Sessions: sessions, Store: b.st, Writer: writer, Worktrees: t.TempDir(), Now: routingNow,
		NewTimer: remoteGrantNoTimer, Host: noticesWiringHost, Hosts: b.hosts,
	})
	t.Cleanup(func() {
		b.host.steps.Close()
		b.host.steps = installed
	})
	stages := identifyingStages{&commandStages{activationPlacement: b.activationPlacement}}
	b.cfg.ProofStages = stages
	b.driver.Runs.Services.Model = stages

	b.commandReceipt(t, build.StageRed, 1)
	b.pass(t)
	row := &b.build.writer
	writeRoutingFile(t, filepath.Join(row.Workspace, "wiring.go"), "package wiring\n")
	buildWiringGit(t, row.Workspace, "add", "wiring.go")
	buildWiringGit(t, row.Workspace, "commit", "-qm", "wire the build")
	head := buildWiringGit(t, row.Workspace, "rev-parse", "HEAD")
	row.End = "done"
	row.Result = fmt.Sprintf(`{"summary":"wired","commit":%q}`, head)
	green := b.commandReceipt(t, build.StageGreen, 0)

	for _, want := range []struct {
		doubt string
		asked []string
	}{
		{"which file shows R1", []string{"R1"}},
		{"which file shows R2", []string{"R1", "R1", "R2"}},
	} {
		parked := b.pass(t)
		if !parked.Park.Parked() || !strings.Contains(parked.Park.Reason, want.doubt) ||
			!strings.Contains(parked.Park.Reason, green.ID) || !slices.Equal(sessions.asked, want.asked) {
			t.Fatalf("want %q parked after asking %v, got %+v after %v",
				want.doubt, want.asked, parked.Park, sessions.asked)
		}
		turn, err := b.st.ClaimTurn(ctx, b.change, routingNow())
		if err != nil {
			t.Fatal(err)
		}
		b.takeAction(t, turn.Seq, store.EpicActionInput{
			Kind: store.ActionRetryTask, Task: 1, Reason: "The capture reads wiring.go",
		})
	}
	done := b.pass(t)
	if done.Status != "done" || !slices.Equal(sessions.asked, []string{"R1", "R1", "R2", "R2"}) {
		t.Fatalf("want only the unresolved link asked again, got %v, task %+v park %+v",
			sessions.asked, done.Build, done.Park)
	}
	checks, err := b.st.NodeChecks(ctx, b.change)
	if err != nil || len(checks) != 2 || len(b.build.steps) != 1 {
		t.Fatalf("retries repeated work: captures %d, writers %d, error %v", len(checks), len(b.build.steps), err)
	}
	// Both links earn credit from their own witness on the one retained receipt.
	for _, link := range []string{"R1", "R2"} {
		var got []string
		for _, spec := range stages.specs {
			if spec.Requirement == link && spec.EvidenceRun == green.ID && !slices.Contains(got, spec.TaskStage) {
				got = append(got, spec.TaskStage)
			}
		}
		if !slices.Equal(got, []string{enginehost.TaskWitness, enginehost.TaskCandidate}) {
			t.Errorf("%s stages on the retained receipt: %v", link, got)
		}
	}
}

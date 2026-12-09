package planner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/store"
)

// requireOrchestratorTell fails unless the runner epic is parked as the orchestrator class with reason, holds no open
// question, holds the one tell for the steerer that gives reason, and no pending trigger is a planner park trigger.
func requireOrchestratorTell(ctx context.Context, t *testing.T, s *store.Store, reason string) {
	t.Helper()
	epic, err := s.Epic(ctx, runnerEpicID)
	if err != nil {
		t.Fatalf("Epic %s: %v", runnerEpicID, err)
	}
	if epic.Parked != reason || epic.ParkClass != store.ParkClassOrchestrator {
		t.Errorf("park of epic = %q %q, want %q %q", epic.ParkClass, epic.Parked, store.ParkClassOrchestrator, reason)
	}
	if len(epic.Questions) != 0 {
		t.Errorf("questions = %+v, want none: an orchestrator park is told, not asked", epic.Questions)
	}
	history, err := s.EpicHistory(ctx, runnerEpicID)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	if len(history.Tells) != 1 || history.Tells[0].Audience != store.TellSteerer ||
		!strings.HasPrefix(history.Tells[0].Text, reason) {
		t.Errorf("tells = %+v, want one tell for the steerer that gives %q", history.Tells, reason)
	}
	for _, trigger := range history.Triggers {
		if strings.HasPrefix(trigger.ID, "park:") {
			t.Errorf("trigger %s = %+v, want no planner park trigger", trigger.ID, trigger)
		}
	}
}

// requireOneTellNotice fails unless one attention pass over s routes exactly one notice, and its body gives reason and
// the line that says a retry of the epic ends the park.
func requireOneTellNotice(ctx context.Context, t *testing.T, s *store.Store, reason string) {
	t.Helper()
	router := &fakeAttentionRouter{}
	attentionOver(s, router).pass(ctx)
	if len(router.notices) != 1 {
		t.Fatalf("notices after one attention pass = %d, want exactly one", len(router.notices))
	}
	desk, err := router.notices[0].Desk(ctx)
	if err != nil {
		t.Fatalf("Desk: %v", err)
	}
	want := reason + "\nA retry of the epic ends this park: orrery epic retry " + runnerEpicID
	if desk.Body != want {
		t.Errorf("notice body = %q, want %q", desk.Body, want)
	}
}

// requireOneNotice fails unless one attention pass over s routes exactly one notice, and its body names reason and opens
// on the park question.
func requireOneNotice(ctx context.Context, t *testing.T, s *store.Store, reason string) {
	t.Helper()
	router := &fakeAttentionRouter{}
	attentionOver(s, router).pass(ctx)
	if len(router.notices) != 1 {
		t.Fatalf("notices after one attention pass = %d, want exactly one", len(router.notices))
	}
	desk, err := router.notices[0].Desk(ctx)
	if err != nil {
		t.Fatalf("Desk: %v", err)
	}
	if !strings.Contains(desk.Body, reason) || !strings.Contains(desk.Body, "Q1 park:") {
		t.Errorf("notice body = %q, want the park reason %q and its park question", desk.Body, reason)
	}
}

// TestCatastropheParkPlannerRoutesItsOwnerNotice checks that an orchestrator park, on an epic with no steerer, routes
// its tell to the owner as one notice in one attention pass. An orchestrator whose role or agent does not resolve is
// parked by a Pass, and a met-at-base park on an epic that has had no planner turn is routed although the epic has no
// turn.
func TestCatastropheParkPlannerRoutesItsOwnerNotice(t *testing.T) {
	t.Parallel()
	t.Run("role does not resolve", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		roleErr := errors.New("planner role: no agent")
		var reads atomic.Int64
		runner := New(runnerConfig(s, newFakeSteps(), agentReturning("", roleErr, &reads)))
		runner.Pass(ctx)
		runner.WaitTurns()
		requireOrchestratorTell(ctx, t, s, roleErr.Error())
		requireOneTellNotice(ctx, t, s, roleErr.Error())
	})
	t.Run("agent does not resolve", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		steps := newFakeSteps()
		steps.startErr = agents.ErrUnresolved
		var reads atomic.Int64
		runner := New(runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
		runner.Pass(ctx)
		runner.WaitTurns()
		reason := "start planner step: " + agents.ErrUnresolved.Error()
		requireOrchestratorTell(ctx, t, s, reason)
		requireOneTellNotice(ctx, t, s, reason)
	})
}

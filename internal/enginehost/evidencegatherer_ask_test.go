package enginehost

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// askTestSteps is the EvidenceSteps of the ask tests. It is a gathererTestSteps that also sends each start and each
// subscription on a channel, so a test waits for them without polling.
type askTestSteps struct {
	gathererTestSteps
	started    chan StepStart
	subscribed chan struct{}
}

// newAskTestSteps returns an askTestSteps whose channels hold n events each.
func newAskTestSteps(n int) *askTestSteps {
	return &askTestSteps{started: make(chan StepStart, n), subscribed: make(chan struct{}, n)}
}

// Start records and sends start, and returns its id.
func (s *askTestSteps) Start(ctx context.Context, start StepStart) (string, error) {
	id, err := s.gathererTestSteps.Start(ctx, start)
	s.started <- start
	return id, err
}

// Subscribe records and sends the subscription, which no end reaches.
func (s *askTestSteps) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	sub, err := s.gathererTestSteps.Subscribe(ctx, ids)
	s.subscribed <- struct{}{}
	return sub, err
}

// askTestDeliveries is the Deliver of the ask tests. It sends each request on delivered, and accepts it.
type askTestDeliveries struct {
	delivered chan DeliverRequest
}

// deliver sends req on delivered and returns nil.
func (d *askTestDeliveries) deliver(_ context.Context, req DeliverRequest) error {
	d.delivered <- req
	return nil
}

// askTestEpic stores the gatherer test epic over a repository at its base, with two waiting briefs, and returns the
// store.
func askTestEpic(t *testing.T) *store.Store {
	t.Helper()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	gathererTestAddBrief(t, st, "brief-2", base, []string{"/bin/sh", "-c", "cat marker"})
	return st
}

// askTestGatherers returns a Gatherers of the ask tests over st, steps and deliveries, reading the agents of
// gathererTestRoles. Close ends it at cleanup, so it is registered after st's own cleanup.
func askTestGatherers(
	t *testing.T, st GathererStore, steps EvidenceSteps, deliveries *askTestDeliveries,
) *Gatherers {
	t.Helper()
	g := NewGatherers(GatherersConfig{
		Store: st, Steps: steps, Deliver: deliveries.deliver, Getenv: gathererTestGetenv(t, gathererTestRoles),
	})
	t.Cleanup(g.Close)
	return g
}

// TestWardenChoiceCarriedOutAsk has the warden's ask carried out both ways. With a gatherer running for the epic, the
// gatherer is delivered the ask, which names the briefs and the text. With none running, the epic's next gatherer's
// prompt holds the ask, and the ask is then dropped.
func TestWardenChoiceCarriedOutAsk(t *testing.T) {
	t.Parallel()
	const text = "Narrow brief-1 to the package it names; combine brief-2 with it."
	const want = "The warden asks about briefs brief-1, brief-2:\n" + text

	t.Run("running gatherer", func(t *testing.T) {
		t.Parallel()
		st := askTestEpic(t)
		steps := newAskTestSteps(8)
		deliveries := &askTestDeliveries{delivered: make(chan DeliverRequest, 8)}
		g := askTestGatherers(t, st, steps, deliveries)

		g.Wake(t.Context(), gathererTestEpic)
		step := <-steps.started
		<-steps.subscribed
		if err := g.Ask(t.Context(), gathererTestEpic, []string{"brief-1", "brief-2"}, text); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		req := <-deliveries.delivered
		if req.ID != step.ID || req.Text != want || !strings.HasPrefix(req.PromptID, gathererAskPrefix) {
			t.Fatalf("delivered %+v, want the ask %q as an event to %s", req, want, step.ID)
		}
	})

	t.Run("next gatherer", func(t *testing.T) {
		t.Parallel()
		st := askTestEpic(t)
		steps := newAskTestSteps(8)
		deliveries := &askTestDeliveries{delivered: make(chan DeliverRequest, 8)}
		g := askTestGatherers(t, st, steps, deliveries)

		if err := g.Ask(t.Context(), gathererTestEpic, []string{"brief-1", "brief-2"}, text); err != nil {
			t.Fatalf("Ask: %v", err)
		}
		start := <-steps.started
		<-steps.subscribed
		if !strings.Contains(start.Prompt, want) {
			t.Fatalf("the next gatherer's prompt lacks the ask %q:\n%s", want, start.Prompt)
		}
		if kept := g.pendingAsks(gathererTestEpic); len(kept) != 0 {
			t.Fatalf("%d asks still kept once the prompt holds them, want none", len(kept))
		}
	})
}

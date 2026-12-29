package enginehost

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// A writing step has reached its first Git check. Only shutdown releases the host.
type stalledCheckHost struct {
	hostexec.Host
	entered chan struct{}
}

func (h *stalledCheckHost) Git(ctx context.Context, _ hostexec.GitCall) ([]byte, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

type unlimitedStepStore struct{ StepStore }

func (*unlimitedStepStore) StepRateLimit(context.Context, string) (store.RateLimit, bool, error) {
	return store.RateLimit{}, false, nil
}

func requireBusyStep(t *testing.T, steps *Steps, req DeliverRequest) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- steps.DeliverChildEnd(t.Context(), req) }()
	synctest.Wait()
	select {
	case err := <-result:
		if !errors.Is(err, ErrSessionBusy) {
			t.Fatalf("deliver %s = %v, want busy", req.PromptID, err)
		}
	default:
		t.Errorf("delivery of %s waited for the step loop", req.PromptID)
	}
}

func TestStepBusyCheckout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		host := &stalledCheckHost{entered: make(chan struct{}, 1)}
		// Resume inside checks so there are no store writes before the blocked Git call.
		wakes := 0
		run := newStepRun(stepRunConfig{
			id: stepLoopID, host: host, writing: true, store: &unlimitedStepStore{},
			wake:      func() { wakes++ },
			doneValue: stepLoopDone, schema: stepLoopSchema,
			restore: &stepRestore{
				Row: store.StepRow{LoopStage: store.StepStageChecks}, Found: true,
				Turn: store.StepTurnEnd{Output: string(stepDoneReturn("abc").StructuredOutput)},
			},
		})
		steps := &Steps{runs: map[string]*stepRun{stepLoopID: run}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go run.run(ctx)
		<-host.entered
		for _, id := range []string{"wake:timer", "step:child"} {
			requireBusyStep(t, steps, DeliverRequest{ID: stepLoopID, PromptID: id, Text: "ready"})
		}
		// A shutdown leaves checks for restart. A caller seeing a stopped loop
		// while its row remains open must keep the event owed.
		cancel()
		synctest.Wait()
		if wakes != 0 {
			t.Error("woke delivery for an unfinished step during shutdown")
		}
		requireBusyStep(t, steps, DeliverRequest{ID: stepLoopID, PromptID: "step:child", Text: "ready"})
	})
}

func TestStepBusyWakeOnAvailability(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sessions := &stepLoopSessions{}
		wakes := 0
		run := newStepRun(stepRunConfig{
			id: stepLoopID, sessions: sessions, wake: func() { wakes++ },
		})
		steps := &Steps{runs: map[string]*stepRun{stepLoopID: run}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go run.run(ctx)
		release := make(chan struct{})
		go func() {
			if err := run.do(ctx, func(context.Context) error {
				<-release
				return nil
			}); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		req := DeliverRequest{ID: stepLoopID, PromptID: "step:child", Text: "ready"}
		requireBusyStep(t, steps, req)
		requireBusyStep(t, steps, req)
		if wakes != 0 {
			t.Error("woke while still busy")
		}
		close(release)
		synctest.Wait()
		if wakes != 1 || len(sessions.continuedTexts()) != 0 {
			t.Fatalf("want one wake and no deferred send, got %d wakes and %q", wakes, sessions.continuedTexts())
		}
		if err := steps.DeliverChildEnd(ctx, req); err != nil {
			t.Fatal(err)
		}
		if prompts := sessions.continuedPrompts(); len(prompts) != 1 || prompts[0].PromptID != req.PromptID ||
			prompts[0].Sender != store.PromptSenderEvent {
			t.Fatalf("want one child event after retry, got %+v", prompts)
		}
	})
}

// A caller can miss the wake at commit by offering the event while the
// ending step is still cleaning up on its host.
func TestStepBusyEndDuringCleanup(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	steps := &Steps{runs: map[string]*stepRun{stepLoopID: f.run}}
	entered := make(chan struct{})
	cleanup, release := context.WithCancel(t.Context())
	defer release()
	wakes := 0
	f.run.wake = func() { wakes++ }
	f.run.cleanup = func(context.Context) error {
		close(entered)
		<-cleanup.Done()
		return nil
	}
	_, done := f.start(t)
	f.run.Return(stepDoneReturn("abc"))
	<-entered
	req := DeliverRequest{ID: stepLoopID, PromptID: "step:child", Text: "ready"}
	requireDelivery := func(want error) {
		t.Helper()
		result := make(chan error, 1)
		go func() { result <- steps.DeliverChildEnd(t.Context(), req) }()
		guard, stop := waittest.Guard(t)
		defer stop()
		select {
		case err := <-result:
			if !errors.Is(err, want) {
				t.Fatalf("delivery = %v, want %v", err, want)
			}
		case <-guard:
			t.Fatalf("delivery waited for the step loop, want %v", want)
		}
	}
	requireDelivery(ErrSessionBusy)
	release()
	waitRunEnd(t, done)
	if wakes != 2 {
		t.Fatalf("wakes = %d, want wakes at commit and cleanup", wakes)
	}
	requireDelivery(ErrStepNotRunning)
}

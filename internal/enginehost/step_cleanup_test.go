package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/store"
)

type stalledStopSessions struct {
	*stepLoopSessions
	release chan struct{}
}

func (s *stalledStopSessions) Stop(ctx context.Context, id string) error {
	<-s.release
	return s.stepLoopSessions.Stop(ctx, id)
}

// The scheduler holds its selection lock until delivery replies. A failed
// send must still end the step, even if its host never answers Stop.
func TestStepDeliveryFaultRepliesBeforeStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		provider := errors.New("provider send failed")
		sessions := &stalledStopSessions{&stepLoopSessions{continueErr: provider}, make(chan struct{})}
		applier := newWriterSignalApplier(nil, func(int) bool { return true })
		writer := NewWriter(WriterConfig{Applier: applier})
		startRun(t, writer)
		cleaned := 0
		run := newStepRun(stepRunConfig{
			id: stepLoopID, sessions: sessions, writer: writer, logger: slog.New(slog.DiscardHandler),
			cleanup: func(context.Context) error { cleaned++; return nil },
		})
		steps := &Steps{runs: map[string]*stepRun{stepLoopID: run}}
		go run.run(t.Context())
		synctest.Wait()
		req := DeliverRequest{ID: stepLoopID, PromptID: "wake:timer", Text: "ready"}
		reply := make(chan error, 1)
		go func() { reply <- steps.DeliverChildEnd(t.Context(), req) }()
		synctest.Wait()
		if len(reply) != 0 {
			t.Error("delivery replied before the step fault committed")
		}
		applier.open()
		synctest.Wait()
		select {
		case err := <-reply:
			if !errors.Is(err, provider) {
				t.Errorf("delivery = %v, want provider error", err)
			}
		default:
			t.Error("delivery waited for host Stop")
		}
		requireBusyStep(t, steps, req)
		close(sessions.release)
		<-run.runDone
		if cleaned != 1 || len(sessions.stoppedIDs()) != 1 {
			t.Fatalf("cleanup calls = %d, stopped = %v", cleaned, sessions.stoppedIDs())
		}
		calls := applier.recorded()
		if len(calls) != 1 || len(calls[0]) != 1 {
			t.Fatalf("want one step end, got %+v", calls)
		}
		end, ok := calls[0][0].(store.StepEnd)
		if !ok || end.End != stepLoopEndFailed || end.Fault != store.StepFaultContinue ||
			!strings.Contains(end.Reason, provider.Error()) {
			t.Fatalf("want provider continue fault, got %+v", calls)
		}
	})
}

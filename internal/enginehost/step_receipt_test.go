package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestStepDeliveryReceiptReadRetry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sessions := &stepLoopSessions{continueErr: fmt.Errorf("check event: %w", errReceiptRead)}
		applier := newWriterSignalApplier(nil, nil)
		writer := NewWriter(WriterConfig{Applier: applier})
		startRun(t, writer)
		wakes := 0
		run := newStepRun(stepRunConfig{
			id: stepLoopID, sessions: sessions, writer: writer, logger: slog.New(slog.DiscardHandler),
			wake: func() { wakes++ },
		})
		// A pending turn read is superseded only once a prompt lands.
		retry := make(chan time.Time)
		run.retryAt = retry
		run.setStage(store.StepStageChecks)
		steps := &Steps{runs: map[string]*stepRun{stepLoopID: run}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go run.run(ctx)
		synctest.Wait()
		req := DeliverRequest{ID: stepLoopID, PromptID: "step:child", Text: "ready", After: 42}
		if err := steps.DeliverChildEnd(ctx, req); !errors.Is(err, errReceiptRead) {
			t.Fatalf("delivery = %v, want receipt read error for the caller to retry", err)
		}
		synctest.Wait()
		if run.retryAt != retry || wakes != 0 || len(applier.recorded()) != 0 || len(sessions.stoppedIDs()) != 0 {
			t.Fatalf("receipt read changed the step: retry = %v, wakes = %d, writes = %+v, stops = %v",
				run.retryAt, wakes, applier.recorded(), sessions.stoppedIDs())
		}
		if run.stage != store.StepStageChecks {
			t.Fatalf("unsent prompt moved step to %q", run.stage)
		}
		sessions.continueErr = nil
		if err := steps.DeliverChildEnd(ctx, req); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		prompts := sessions.continuedPrompts()
		if run.stage != store.StepStageTurn {
			t.Fatalf("sent prompt left step in %q", run.stage)
		}
		if run.retryAt != nil || wakes != 1 || len(prompts) != 2 || prompts[1].PromptID != req.PromptID ||
			prompts[1].Sender != store.PromptSenderEvent || prompts[1].After != req.After {
			t.Fatalf("retry = %v, wakes = %d, attempts = %+v", run.retryAt, wakes, prompts)
		}
	})
}

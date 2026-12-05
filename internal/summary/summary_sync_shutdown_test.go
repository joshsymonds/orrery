package summary_test

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/summary"
)

// TestSummarizerSummarySyncShutdown checks that a run whose context is cancelled after it writes its pane's options
// still leaves them readable: OnWrite's context is not cancelled with the run, so a read of the pane's summary under
// it works, and the options are on the pane once the run returns.
func TestSummarizerSummarySyncShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// OnWrite cancels the run, then reads the summary under its own context, as a reader of the pane would.
	var r rig
	var hookSummary string
	var hookErr, readErr error
	r = newRigWith(t, summary.Config{OnWrite: func(hook context.Context, pane string) {
		cancel()
		hookErr = hook.Err()
		hookSummary, _, readErr = r.client.PaneOption(hook, pane, protocol.OptionSummary)
	}})

	r.place(t, "reply", "summary: fresh summary\nlabel: fresh label\n")
	if err := r.s.Summarize(ctx, r.job(true)); err != nil {
		t.Fatalf("Summarize: %v", err)
	}

	if hookErr != nil {
		t.Fatalf("OnWrite's context after the run was cancelled = %v, want none", hookErr)
	}
	if readErr != nil || hookSummary != "fresh summary" {
		t.Fatalf("summary read in OnWrite = (%q, %v), want %q", hookSummary, readErr, "fresh summary")
	}
	for name, want := range map[string]string{
		protocol.OptionSummary: "fresh summary",
		protocol.OptionLabel:   "fresh label",
	} {
		got, _, err := r.client.PaneOption(t.Context(), r.pane, name)
		if err != nil || got != want {
			t.Errorf("pane %s after the run = (%q, %v), want %q", name, got, err, want)
		}
	}
}

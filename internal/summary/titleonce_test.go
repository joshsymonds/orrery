package summary_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// TestTitleWrittenOncePane checks that a pane labeled at its first Stop keeps that label through later Stop runs whose
// replies carry other labels, and that the later runs ask for no label while still writing their summaries.
func TestTitleWrittenOncePane(t *testing.T) {
	r := newRig(t, nil, 0)
	r.place(t, "reply", "summary: first summary\nlabel: first label\n")
	r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
	waitIdle(t, r.s)
	if got, want := r.option(t, protocol.OptionLabel), "first label"; got != want {
		t.Fatalf("%s after the first run = %q, want %q", protocol.OptionLabel, got, want)
	}

	const later = 12
	for i := 2; i <= later+1; i++ {
		r.place(t, "reply", fmt.Sprintf("summary: summary %d\nlabel: other label %d\n", i, i))
		message := fmt.Sprintf("Example message %d", i)
		r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, i), message))
		waitIdle(t, r.s)
		if got, want := r.option(t, protocol.OptionLabel), "first label"; got != want {
			t.Fatalf("%s after run %d = %q, want %q", protocol.OptionLabel, i, got, want)
		}
	}
	if got, want := r.option(t, protocol.OptionSummary), fmt.Sprintf("summary %d", later+1); got != want {
		t.Fatalf("%s after the last run = %q, want %q", protocol.OptionSummary, got, want)
	}

	calls := recordedCalls(t, r.bin)
	if len(calls) != later+1 {
		t.Fatalf("claude runs = %d, want %d", len(calls), later+1)
	}
	asked := 0
	for _, c := range calls {
		if strings.Contains(c.stdin, labelMarker) {
			asked++
		}
	}
	if asked != 1 {
		t.Fatalf("runs that asked for a label = %d, want 1: the first run only", asked)
	}
}

// TestTitleWrittenOnceFreshSummarizerKeepsRenameConversation checks that a summarizer that has run nothing, over a pane
// whose label is already set, asks for no label and leaves the label as it is. An owner's rename is a stored label, so
// the same check shows that a fresh summarizer leaves a renamed title alone.
func TestTitleWrittenOnceFreshSummarizerKeepsRenameConversation(t *testing.T) {
	r := newRig(t, nil, 0)
	r.setOption(t, protocol.OptionLabel, previousLabel)
	r.place(t, "reply", "summary: fresh summary\nlabel: other label\n")
	r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
	waitIdle(t, r.s)

	got := onlyCall(t, r.bin)
	if want := argvFor(protocol.DefaultSummaryModel, baseURLSettings(exampleBaseURL), exampleSystem); got.args != want {
		t.Fatalf("argv = %q, want %q", got.args, want)
	}
	if strings.Contains(got.stdin, labelMarker) {
		t.Fatalf("stdin asks for a label of a labeled pane: %q", got.stdin)
	}
	if got, want := r.option(t, protocol.OptionLabel), previousLabel; got != want {
		t.Fatalf("%s = %q, want the pane's %q", protocol.OptionLabel, got, want)
	}
	if got, want := r.option(t, protocol.OptionSummary), "fresh summary"; got != want {
		t.Fatalf("%s = %q, want %q", protocol.OptionSummary, got, want)
	}
}

// TestTitleWrittenOnceRunKeepsLaterLabel checks that a run which asked for a label does not overwrite a label set on
// its pane while it is in flight, nor write one once the pane has a new Claude session.
func TestTitleWrittenOnceRunKeepsLaterLabel(t *testing.T) {
	t.Run("label set during the run", func(t *testing.T) {
		r := newRig(t, nil, 0)
		r.hold(t)
		r.place(t, "reply", "summary: held summary\nlabel: run label\n")
		r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
		waitRunning(t, r.bin, 1)
		r.setOption(t, protocol.OptionLabel, "renamed label")
		r.release(t)
		waitIdle(t, r.s)

		if got, want := r.option(t, protocol.OptionLabel), "renamed label"; got != want {
			t.Fatalf("%s = %q, want the label set during the run %q", protocol.OptionLabel, got, want)
		}
		if got, want := r.option(t, protocol.OptionSummary), "held summary"; got != want {
			t.Fatalf("%s = %q, want %q", protocol.OptionSummary, got, want)
		}
		if got := onlyCall(t, r.bin); !strings.Contains(got.stdin, labelMarker) {
			t.Fatalf("run did not ask for a label, so the test proves nothing: stdin = %q", got.stdin)
		}
	})

	t.Run("new session bound during the run", func(t *testing.T) {
		r := newRig(t, nil, 0)
		r.setOption(t, protocol.OptionClaudeSession, "session-held")
		r.hold(t)
		r.place(t, "reply", "summary: held summary\nlabel: run label\n")
		r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
		waitRunning(t, r.bin, 1)
		r.setOption(t, protocol.OptionClaudeSession, "session-new")
		r.release(t)
		waitIdle(t, r.s)

		if got := r.option(t, protocol.OptionLabel); got != "" {
			t.Fatalf("%s = %q, want unset: the run belongs to the session that is gone", protocol.OptionLabel, got)
		}
		if got, want := r.option(t, protocol.OptionSummary), "held summary"; got != want {
			t.Fatalf("%s = %q, want %q", protocol.OptionSummary, got, want)
		}
		if got := onlyCall(t, r.bin); !strings.Contains(got.stdin, labelMarker) {
			t.Fatalf("run did not ask for a label, so the test proves nothing: stdin = %q", got.stdin)
		}
	})
}

package summary_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/summary"
)

const (
	storedTitle          = "stored title"
	previousConversation = "previous conversation summary"
)

// TestConversationSummaryPaneAsks checks that a pane's run asks for the conversation summary, and that its stdin
// carries the pane's stored title and previous conversation summary, each between its own delimiters, before the
// excerpt.
func TestConversationSummaryPaneAsks(t *testing.T) {
	r := newRig(t, nil, 0)
	r.setOption(t, protocol.OptionLabel, storedTitle)
	r.setOption(t, protocol.OptionConversationSummary, previousConversation)
	r.place(t, "reply", validReply)
	transcript := exampleTranscript(t, 2)
	const last = "Example final message"
	excerpt, err := summary.ReadExcerpt(transcript, last)
	if err != nil {
		t.Fatalf("ReadExcerpt: %v", err)
	}

	r.s.Request(t.Context(), exampleRequest(r.pane, true, transcript, last))
	waitIdle(t, r.s)
	got := onlyCall(t, r.bin)

	const askLine = "conversation: <" + haikuprompt.ConversationSummaryInstruction + ">\n"
	if !strings.Contains(got.args, askLine) {
		t.Errorf("system prompt does not ask for the conversation line %q: args = %q", askLine, got.args)
	}
	if !strings.Contains(got.stdin, askLine) {
		t.Errorf("stdin does not restate the conversation line %q: stdin = %q", askLine, got.stdin)
	}
	title := strings.Index(got.stdin, "<title>\n"+storedTitle+"\n</title>")
	previous := strings.Index(got.stdin, "<previous_summary>\n"+previousConversation+"\n</previous_summary>")
	excerptAt := strings.Index(got.stdin, "<excerpt>\n"+excerpt.Text+"\n</excerpt>")
	if title < 0 || previous < 0 || excerptAt < 0 {
		t.Fatalf("stdin lacks a delimited block: title at %d, previous summary at %d, excerpt at %d; stdin = %q",
			title, previous, excerptAt, got.stdin)
	}
	if !(title < previous && previous < excerptAt) {
		t.Errorf("stdin blocks out of order: title at %d, previous summary at %d, excerpt at %d",
			title, previous, excerptAt)
	}
}

// TestConversationSummaryPaneWrites checks that a reply's conversation line lands in @orrery_conversation_summary and
// its summary line in @orrery_summary, from the same run, with the conversation line cut to 240 runes.
func TestConversationSummaryPaneWrites(t *testing.T) {
	t.Run("conversation and summary lines", func(t *testing.T) {
		r := newRig(t, nil, 0)
		r.setOption(t, protocol.OptionSummary, previousSummary)
		r.place(t, "reply", "summary: short line\nconversation: about the parser, now in review\n")
		r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
		waitIdle(t, r.s)

		if got, want := r.option(t, protocol.OptionConversationSummary),
			"about the parser, now in review"; got != want {
			t.Errorf("%s = %q, want %q", protocol.OptionConversationSummary, got, want)
		}
		if got, want := r.option(t, protocol.OptionSummary), "short line"; got != want {
			t.Errorf("%s = %q, want %q", protocol.OptionSummary, got, want)
		}
	})

	t.Run("conversation cut to 240 runes", func(t *testing.T) {
		r := newRig(t, nil, 0)
		r.place(t, "reply", "summary: short line\nconversation: "+strings.Repeat("é", 300)+"\n")
		r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
		waitIdle(t, r.s)

		if got, want := r.option(t, protocol.OptionConversationSummary), strings.Repeat("é", 240); got != want {
			t.Errorf("%s = %d runes, want %d runes", protocol.OptionConversationSummary,
				len([]rune(got)), len([]rune(want)))
		}
	})
}

// TestConversationSummaryPaneEachStop checks that each Stop of a pane makes its own call and writes a new conversation
// summary, and that the second call is given the first call's conversation summary as the previous one.
func TestConversationSummaryPaneEachStop(t *testing.T) {
	r := newRig(t, nil, 0)
	r.place(t, "reply", "summary: first\nconversation: first conversation\n")
	r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
	waitIdle(t, r.s)
	if got, want := r.option(t, protocol.OptionConversationSummary), "first conversation"; got != want {
		t.Fatalf("%s after the first Stop = %q, want %q", protocol.OptionConversationSummary, got, want)
	}

	r.place(t, "reply", "summary: second\nconversation: second conversation\n")
	r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 2), "Example message 2"))
	waitIdle(t, r.s)
	if got, want := r.option(t, protocol.OptionConversationSummary), "second conversation"; got != want {
		t.Fatalf("%s after the second Stop = %q, want %q", protocol.OptionConversationSummary, got, want)
	}

	calls := recordedCalls(t, r.bin)
	if len(calls) != 2 {
		t.Fatalf("claude runs = %d, want 2", len(calls))
	}
	second := callWith(t, calls, "Example message 2")
	if want := "<previous_summary>\nfirst conversation\n</previous_summary>"; !strings.Contains(second.stdin, want) {
		t.Errorf("second run's stdin lacks %q: stdin = %q", want, second.stdin)
	}
}

// TestConversationSummaryPaneNoLine checks that a reply with no conversation line writes the short summary and leaves
// the pane's conversation summary as it is, and that an empty conversation line does the same.
func TestConversationSummaryPaneNoLine(t *testing.T) {
	cases := []struct {
		name  string
		reply string
	}{
		{"no conversation line", "summary: fresh summary\n"},
		{"empty conversation line", "summary: fresh summary\nconversation:  \n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, nil, 0)
			r.setOption(t, protocol.OptionConversationSummary, previousConversation)
			r.place(t, "reply", tc.reply)
			if err := r.s.Summarize(t.Context(), r.job(false)); err != nil {
				t.Fatalf("Summarize: %v", err)
			}
			if got, want := r.option(t, protocol.OptionSummary), "fresh summary"; got != want {
				t.Errorf("%s = %q, want %q", protocol.OptionSummary, got, want)
			}
			if got, want := r.option(t, protocol.OptionConversationSummary), previousConversation; got != want {
				t.Errorf("%s = %q, want the previous %q", protocol.OptionConversationSummary, got, want)
			}
		})
	}
}

// TestConversationSummaryPaneForget checks that Forget unsets a pane's conversation summary along with its summary.
func TestConversationSummaryPaneForget(t *testing.T) {
	r := newRig(t, nil, 0)
	r.place(t, "reply", "summary: fresh summary\nconversation: fresh conversation\n")
	if err := r.s.Summarize(t.Context(), r.job(false)); err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if got, want := r.option(t, protocol.OptionConversationSummary), "fresh conversation"; got != want {
		t.Fatalf("%s before Forget = %q, want %q", protocol.OptionConversationSummary, got, want)
	}

	r.s.Forget(r.pane)

	if value, ok, err := r.client.PaneOption(t.Context(), r.pane, protocol.OptionConversationSummary); err != nil {
		t.Fatalf("PaneOption(%s): %v", protocol.OptionConversationSummary, err)
	} else if ok {
		t.Errorf("%s = %q after Forget, want unset", protocol.OptionConversationSummary, value)
	}
}

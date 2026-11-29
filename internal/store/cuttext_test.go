package store

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// gateFailureHead is the first line of the climb cause of an implementer step whose gate failed: the step's end, the
// check and its exit, and the first line of the gate's stdout tail.
const gateFailureHead = "checks_failed: gate: gate exited 1; stdout tail: ok  \texample.test/pkg/p000\t0.10s"

// gateFailureEnd is the end of that cause's stdout tail: the failing test, its message and the failing package.
const gateFailureEnd = "--- FAIL: TestExampleLast (0.00s)\n    last_test.go:12: got 2, want 3\nFAIL\texample.test/pkg/last\t0.20s"

// gateFailureCause returns the climb cause of a step whose gate printed 300 passing packages and then the failing test,
// as a step ends with its gate check's 8 KiB tail: far longer than TurnReasonMax, with the failure at its end.
func gateFailureCause() string {
	var cause strings.Builder
	cause.WriteString(gateFailureHead)
	for n := 1; n <= 300; n++ {
		fmt.Fprintf(&cause, "\nok  \texample.test/pkg/p%03d\t0.10s", n)
	}
	cause.WriteString("\n" + gateFailureEnd)
	return cause.String()
}

// cutParts splits got, a text cutKeepingEnd cut, into the first line it kept, the count its cut line gives and the end
// it kept, and fails the test when got has no cut line after its first line.
func cutParts(t *testing.T, got string) (string, int, string) {
	t.Helper()
	head, rest, found := strings.Cut(got, "\n[")
	if !found {
		t.Fatalf("cut text has no cut line after its first line:\n%s", got)
	}
	count, tail, found := strings.Cut(rest, " bytes cut]\n")
	if !found {
		t.Fatalf("cut text has no `[<n> bytes cut]` line:\n%s", got)
	}
	var n int
	if _, err := fmt.Sscanf(count, "%d", &n); err != nil {
		t.Fatalf("cut line counts %q: %v", count, err)
	}
	return head, n, tail
}

// requireCutOf fails the test unless got is text cut to limit as cutKeepingEnd cuts it: at most limit bytes of valid
// UTF-8, a start of text, the cut line, and an end of text, with the cut line counting exactly the bytes
// between them.
func requireCutOf(t *testing.T, text, got string, limit int) {
	t.Helper()
	if len(got) > limit {
		t.Errorf("cut text is %d bytes, want at most %d", len(got), limit)
	}
	if !utf8.ValidString(got) {
		t.Errorf("cut text is not valid UTF-8: %q", got)
	}
	head, n, tail := cutParts(t, got)
	if !strings.HasPrefix(text, head) {
		t.Errorf("cut text starts %q, want a start of the text", head)
	}
	if !strings.HasSuffix(text, tail) {
		t.Errorf("cut text ends %q, want an end of the text", tail)
	}
	if want := len(text) - len(head) - len(tail); n != want {
		t.Errorf("cut line counts %d bytes, want the %d bytes left out", n, want)
	}
}

// TestClimbCauseKeepsTheEndOfALongGateFailure: the cause of a climb off a gate failure longer than TurnReasonMax keeps
// its first line, which names the end, the check and its exit, and opens the stdout tail, so no passing package of the
// tail takes the head's room, and its end, where the failing test and package are,
// and fills TurnReasonMax exactly. The cut used to keep the first TurnReasonMax bytes, which held passing packages only.
func TestClimbCauseKeepsTheEndOfALongGateFailure(t *testing.T) {
	t.Parallel()
	cause := gateFailureCause()
	got := ClimbCause(cause, false)

	requireCutOf(t, cause, got, TurnReasonMax)
	if len(got) != TurnReasonMax {
		t.Errorf("cause is %d bytes, want it to fill TurnReasonMax, %d", len(got), TurnReasonMax)
	}
	if !strings.HasPrefix(got, gateFailureHead+"\n[") {
		t.Errorf("cause does not keep its first line %q:\n%s", gateFailureHead, got)
	}
	if !strings.HasSuffix(got, gateFailureEnd) {
		t.Errorf("cause does not keep the failing test at its end %q:\n%s", gateFailureEnd, got)
	}
}

// TestClimbCauseOfADecisionKeepsItsEnd: a decided cause longer than TaskDecisionMax keeps its leading lines and its end
// the same way, and fills TaskDecisionMax.
func TestClimbCauseOfADecisionKeepsItsEnd(t *testing.T) {
	t.Parallel()
	cause := "T1 fail: the gate cannot pass\n" + strings.Repeat("the orchestrator's digest line\n", 200) +
		"the last line names the fix"
	got := ClimbCause(cause, true)

	requireCutOf(t, cause, got, TaskDecisionMax)
	if len(got) != TaskDecisionMax {
		t.Errorf("cause is %d bytes, want it to fill TaskDecisionMax, %d", len(got), TaskDecisionMax)
	}
	if !strings.HasPrefix(got, "T1 fail: the gate cannot pass\n") || !strings.HasSuffix(got, "names the fix") {
		t.Errorf("cause does not keep its first line and its end:\n%s", got)
	}
}

// TestCutKeepingEnd covers the cut's edges: a text that fits is kept whole, the leading whole lines that fit in half
// the limit are kept whole, a first line longer than half the limit keeps that half, runes that straddle either cut
// are left out whole, and a limit too small for the cut line keeps the newest bytes.
func TestCutKeepingEnd(t *testing.T) {
	t.Parallel()
	t.Run("a text that fits is kept whole", func(t *testing.T) {
		t.Parallel()
		text := strings.Repeat("a", 100) + "\nend"
		if got := cutKeepingEnd(text, len(text)); got != text {
			t.Errorf("cut of a text of the limit = %q, want it whole", got)
		}
	})
	t.Run("the leading lines that fit in half the limit are kept whole", func(t *testing.T) {
		t.Parallel()
		lead := "what failed\n- step 1 landed, undo: a\n- step 2 landed, undo: b"
		text := lead + "\n" + strings.Repeat("o", 500) + "\nhow it failed"
		got := cutKeepingEnd(text, 200)
		requireCutOf(t, text, got, 200)
		if head, _, _ := cutParts(t, got); head != lead {
			t.Errorf("leading lines kept = %q, want %q", head, lead)
		}
	})
	t.Run("a line that opens a stream ends the head", func(t *testing.T) {
		t.Parallel()
		lead := "what failed\nstderr:"
		text := lead + "\n" + strings.Repeat("ok  pkg\n", 100) + "how it failed"
		got := cutKeepingEnd(text, 200)
		requireCutOf(t, text, got, 200)
		if head, _, _ := cutParts(t, got); head != lead {
			t.Errorf("head kept = %q, want %q, the lines up to the stream", head, lead)
		}
	})
	t.Run("a long first line keeps half of the limit", func(t *testing.T) {
		t.Parallel()
		text := strings.Repeat("h", 500) + "\n" + strings.Repeat("t", 500)
		got := cutKeepingEnd(text, 200)
		requireCutOf(t, text, got, 200)
		if head, _, _ := cutParts(t, got); head != strings.Repeat("h", 100) {
			t.Errorf("first line kept = %q, want the first 100 bytes", head)
		}
		if len(got) != 200 {
			t.Errorf("cut text is %d bytes, want 200", len(got))
		}
	})
	t.Run("runes that straddle a cut are left out whole", func(t *testing.T) {
		t.Parallel()
		text := "a" + strings.Repeat("é", 300) + "\n" + strings.Repeat("ü", 300) + "b"
		got := cutKeepingEnd(text, 201)
		requireCutOf(t, text, got, 201)
		if head, _, _ := cutParts(t, got); head != "a"+strings.Repeat("é", 49) {
			t.Errorf("first line kept = %q, want a and 49 runes of é, 99 of the 100 bytes", head)
		}
		if !strings.HasSuffix(got, "üb") {
			t.Errorf("cut text ends %q, want the text's end", got[len(got)-10:])
		}
	})
	t.Run("a text with no line break keeps its start and its end", func(t *testing.T) {
		t.Parallel()
		text := "start" + strings.Repeat("-", 1000) + "end"
		got := cutKeepingEnd(text, 100)
		requireCutOf(t, text, got, 100)
		if !strings.HasPrefix(got, "start") || !strings.HasSuffix(got, "end") {
			t.Errorf("cut text = %q, want its start and its end", got)
		}
	})
	t.Run("a limit too small for the cut line keeps the newest bytes", func(t *testing.T) {
		t.Parallel()
		text := strings.Repeat("x", 100) + "the end"
		if got := cutKeepingEnd(text, 10); got != "xxxthe end" {
			t.Errorf("cut to 10 bytes = %q, want the newest 10 bytes", got)
		}
	})
}

package enginehost

import (
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestWithdrawOwedNotLiveWithTheProcessDead holds the owner's line queued behind a hanging turn, and lets the fake
// read it, so the line is in its stdin log. The process is then killed, which leaves the line owed with no process
// running the session. Withdraw returns the line's text and the store reads it canceled. The Say that resumes the
// session starts the next launch, which does not write the line: only the prompt that Say sends is written after the
// withdraw.
func TestWithdrawOwedNotLiveWithTheProcessDead(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()
	id := holdWithdrawnLine(t, m, path, dir)
	waitUntil(t, engineOf(m), "the fake to read the held line", func() bool {
		return stdinLinesWith(t, dir, "withdrawn words") == 1
	})

	pid := fakePID(t, dir)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)
	waitUntil(t, engineOf(m), "the killed process's session to end", func() bool {
		return !slices.Contains(m.Live(), id)
	})

	texts, err := m.Withdraw(t.Context(), id, "p-held")
	if err != nil {
		t.Fatalf("Withdraw of the owed line with the process dead: %v", err)
	}
	state := carriedStateOf(t, path, id, "withdrawn words")
	before := len(stdinLines(t, dir))
	if err = m.Say(t.Context(), SayRequest{ID: id, Text: "after the withdraw", PromptID: "p-resume"}); err != nil {
		t.Fatalf("Say that starts the next launch: %v", err)
	}
	waitUntil(t, engineOf(m), "the prompt of the Say answered by the next launch", func() bool {
		return carriedStateOf(t, path, id, "after the withdraw") == store.PromptCompleted
	})
	launched := stdinLines(t, dir)[before:]

	t.Run("with the process dead, Withdraw returns the owed message's text", func(t *testing.T) {
		t.Parallel()
		if want := []string{"withdrawn words"}; !slices.Equal(texts, want) {
			t.Fatalf("Withdraw texts = %q, want %q", texts, want)
		}
	})
	t.Run("the store reads the owed message canceled", func(t *testing.T) {
		t.Parallel()
		if state != store.PromptCancelled {
			t.Fatalf("state of the owed message after Withdraw = %q, want %q", state, store.PromptCancelled)
		}
	})
	t.Run("the next launch does not write the owed message", func(t *testing.T) {
		t.Parallel()
		for _, line := range launched {
			if strings.Contains(line, "withdrawn words") {
				t.Fatalf("the next launch read the withdrawn message: %q", line)
			}
		}
	})
}

// TestWithdrawOwedNotLiveAnsweredMessageReturnsNothing has the owner's line answered by its turn, and then the process
// is killed. The line is no longer owed, so Withdraw returns no texts and no error, and the store still reads the line
// completed, with no cancel recorded over it.
func TestWithdrawOwedNotLiveAnsweredMessageReturnsNothing(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "first"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err = m.Say(t.Context(), SayRequest{ID: id, Text: "answered words", PromptID: "p-answered"}); err != nil {
		t.Fatalf("Say: %v", err)
	}
	waitUntil(t, engineOf(m), "the answered line to be completed", func() bool {
		return carriedStateOf(t, path, id, "answered words") == store.PromptCompleted
	})

	pid := fakePID(t, dir)
	if err = syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)
	waitUntil(t, engineOf(m), "the killed process's session to end", func() bool {
		return !slices.Contains(m.Live(), id)
	})

	texts, err := m.Withdraw(t.Context(), id, "p-answered")
	if err != nil {
		t.Fatalf("Withdraw of an answered line with the process dead: %v", err)
	}
	if len(texts) != 0 {
		t.Fatalf("Withdraw texts = %q, want none", texts)
	}
	if state := carriedStateOf(t, path, id, "answered words"); state != store.PromptCompleted {
		t.Fatalf("state of the answered line after Withdraw = %q, want %q", state, store.PromptCompleted)
	}
}

package enginehost

import (
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// carriedStateOf returns the newest state of the prompt whose text is text in session id, or "" when the store holds no such
// prompt or the read fails, so a caller waiting on it reads again.
func carriedStateOf(t *testing.T, path, id, text string) string {
	t.Helper()
	states, err := store.NewReader(path).PromptStates(t.Context(), id)
	if err != nil {
		return ""
	}
	for _, state := range states {
		if state.Text == text {
			return state.State
		}
	}
	return ""
}

// indexesWith returns the indexes of the lines that contain text, in order.
func indexesWith(lines []string, text string) []int {
	var found []int
	for i, line := range lines {
		if strings.Contains(line, text) {
			found = append(found, i)
		}
	}
	return found
}

// TestCarriedToNextProcess has the owner's messages to a session whose process is killed while its turn hangs carried to the
// process the next Say launches. Each queued message is written to that process once, oldest first, before the Say's own
// prompt. The prompt the dead process started is not written again.
func TestCarriedToNextProcess(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HANG first"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, engineOf(m), "the hanging turn to start", func() bool {
		return carriedStateOf(t, path, id, "HANG first") == store.PromptStarted
	})
	for _, say := range []SayRequest{
		{ID: id, Text: "owed one", PromptID: "p-owed-1"},
		{ID: id, Text: "owed two", PromptID: "p-owed-2"},
	} {
		if err := m.Say(t.Context(), say); err != nil {
			t.Fatalf("Say %q during the hanging turn: %v", say.Text, err)
		}
	}
	// The fake reads each queued message while its turn hangs, so each is in its stdin log before the process is killed.
	waitUntil(t, engineOf(m), "the fake to read both queued messages", func() bool {
		return stdinLinesWith(t, dir, "owed one") == 1 && stdinLinesWith(t, dir, "owed two") == 1
	})
	hung := writeIDOf(t, path, id, "HANG first")
	owedOne := writeIDOf(t, path, id, "owed one")
	owedTwo := writeIDOf(t, path, id, "owed two")

	pid := fakePID(t, dir)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)
	waitUntil(t, engineOf(m), "the killed process's session to end", func() bool {
		return !slices.Contains(m.Live(), id)
	})

	before := len(stdinLines(t, dir))
	if err := m.Say(
		t.Context(),
		SayRequest{ID: id, Text: "after the resume", PromptID: "p-resume"},
	); err != nil {
		t.Fatalf("Say that resumes the session: %v", err)
	}
	resume := writeIDOf(t, path, id, "after the resume")
	waitUntil(
		t,
		engineOf(m),
		"the carried messages and the resume prompt to be answered",
		func() bool {
			return carriedStateOf(t, path, id, "owed one") == store.PromptCompleted &&
				carriedStateOf(t, path, id, "owed two") == store.PromptCompleted &&
				carriedStateOf(t, path, id, "after the resume") == store.PromptCompleted
		},
	)

	lines := stdinLines(t, dir)[before:]
	t.Run(
		"each owed message is written once, oldest first, before the resume prompt",
		func(t *testing.T) {
			t.Parallel()
			for name, writeID := range map[string]string{"owed one": owedOne, "owed two": owedTwo, "after the resume": resume} {
				if n := len(indexesWith(lines, writeID)); n != 1 {
					t.Fatalf("the new process read %q %d times, want once", name, n)
				}
			}
			first := indexesWith(lines, owedOne)[0]
			second := indexesWith(lines, owedTwo)[0]
			last := indexesWith(lines, resume)[0]
			if first >= second || second >= last {
				t.Fatalf(
					"owed one at %d, owed two at %d and the resume at %d in the new process, want that order",
					first,
					second,
					last,
				)
			}
		},
	)
	t.Run("a message the dead process started is not written again", func(t *testing.T) {
		t.Parallel()
		if n := len(indexesWith(lines, hung)); n != 0 {
			t.Fatalf(
				"the new process read the prompt its dead process started %d times, want none",
				n,
			)
		}
	})
}

// TestCarriedAcrossReadopt has the owner's message to a session carried to the process the next Say launches, and the
// controller restarted while that process holds the carried message's turn. The restarted controller re-adopts the
// process, which writes the carried message once in total, and the session reads done only after the turn that answers it.
func TestCarriedAcrossReadopt(t *testing.T) {
	t.Parallel()
	rig := newCrashRig(t, nil, false)
	dir := t.TempDir()
	id, err := rig.manager.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HANG first"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, engineOf(rig.manager), "the hanging turn to start", func() bool {
		return carriedStateOf(t, rig.path, id, "HANG first") == store.PromptStarted
	})
	if err := rig.manager.Say(
		t.Context(),
		SayRequest{ID: id, Text: "WAITOPEN owed", PromptID: "p-owed"},
	); err != nil {
		t.Fatalf("Say during the hanging turn: %v", err)
	}
	waitUntil(t, engineOf(rig.manager), "the fake to read the queued message", func() bool {
		return stdinLinesWith(t, dir, "WAITOPEN owed") == 1
	})
	owed := writeIDOf(t, rig.path, id, "WAITOPEN owed")

	pid := fakePID(t, dir)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)
	waitUntil(t, engineOf(rig.manager), "the killed process's session to end", func() bool {
		return !slices.Contains(rig.manager.Live(), id)
	})

	before := len(stdinLines(t, dir))
	if err := rig.manager.Say(
		t.Context(),
		SayRequest{ID: id, Text: "after the resume", PromptID: "p-resume"},
	); err != nil {
		t.Fatalf("Say that resumes the session: %v", err)
	}
	// The new process reads the carried message, and its turn holds until fakeclaude.open exists.
	waitUntil(t, engineOf(rig.manager), "the new process to read the carried message", func() bool {
		return stdinLinesWith(t, dir, "WAITOPEN owed") == 2
	})
	newPID := fakePID(t, dir)

	restarted, _ := restartAfterCrash(t, rig)
	requireProcessRunning(t, newPID)
	if !slices.Contains(restarted.Live(), id) {
		t.Fatalf("session %s is not live after the restart: live %v", id, restarted.Live())
	}
	// The session's state is read while the carried message's turn is held, then after that turn is answered.
	doneWhileHeld := historyOf(t, rig.path, id).State == "done"
	openHeldTurn(t, dir)
	waitUntil(t, engineOf(restarted), "the carried message to be answered", func() bool {
		return carriedStateOf(t, rig.path, id, "WAITOPEN owed") == store.PromptCompleted
	})
	waitHistory(
		t,
		engineOf(restarted),
		rig.path,
		id,
		"the session done",
		func(h store.EngineHistory) bool {
			return h.State == "done"
		},
	)
	doneAfterAnswer := historyOf(t, rig.path, id).State == "done"
	written := len(indexesWith(stdinLines(t, dir)[before:], owed))

	t.Run("the session reads done only after the turn that answers it", func(t *testing.T) {
		t.Parallel()
		if doneWhileHeld || !doneAfterAnswer {
			t.Fatalf(
				"done while the carried message's turn is held = %t, after its answer = %t, want false then true",
				doneWhileHeld,
				doneAfterAnswer,
			)
		}
	})
	t.Run("the carried message is written once across a restart", func(t *testing.T) {
		t.Parallel()
		if written != 1 {
			t.Fatalf(
				"the carried message was written %d times across the restart, want once",
				written,
			)
		}
	})
}

package enginehost

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The owner message the OnlyStopDiscards tests send, and the message that launches the process a test checks. Their texts hold
// no keyword the fake claude reads as a mode, so each is read as a plain turn.
const (
	onlyStopSayPrompt  = "p-only-stop"
	onlyStopSayText    = "only stop words"
	onlyStopLaunchText = "launch words"
	onlyStopLastText   = "after the stop words"
)

// onlyStopHost is the store and configuration the managers of one OnlyStopDiscards test share. A manager made over the same store
// runs the same claude in the same home, so it resumes the sessions an earlier manager left. Its clock and idle timers are the
// test's, and the test fires none of them, so no idle deadline runs on a real clock.
type onlyStopHost struct {
	path   string
	cfg    Config
	clock  *idleClock
	timers *deadlineTimers
}

// newOnlyStopHost returns the host of a test: a store in a temp dir, and the shell and fake claude its managers run.
func newOnlyStopHost(t *testing.T) onlyStopHost {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	_, path := openStore(t)
	clock := newIdleClock()
	return onlyStopHost{
		path: path,
		cfg: Config{
			Shell:   sh,
			Claude:  fakeClaudePath(t),
			Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
			Now:     fixedClock,
		},
		clock:  clock,
		timers: &deadlineTimers{clock: clock},
	}
}

// manager returns a manager over the host's store, with a writer running, which Close ends at the end of the test.
func (h onlyStopHost) manager(t *testing.T) *Manager {
	t.Helper()
	s := storeAt(t, h.path)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	cfg := h.cfg
	cfg.Writer = writer
	cfg.Store = s
	m := newHostedManager(t, cfg)
	m.now = h.clock.now
	m.afterFunc = h.timers.afterFunc
	t.Cleanup(m.Close)
	return m
}

// promptStateNow returns the newest state of the prompt promptID of session id in the store at path, "" when it has none or the
// read fails, so a caller waiting on it reads again.
func promptStateNow(t *testing.T, path, id, promptID string) string {
	t.Helper()
	states, err := store.NewReader(path).PromptStates(t.Context(), id)
	if err != nil {
		return ""
	}
	for _, state := range states {
		if state.PromptID == promptID {
			return state.State
		}
	}
	return ""
}

// clearStdinLog removes the log of the lines the fake claude in dir has read, so the next process's log holds its own lines.
func clearStdinLog(t *testing.T, dir string) {
	t.Helper()
	err := os.Remove(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("clear fake claude stdin log: %v", err)
	}
}

// sendOnlyStopSay sends the owner message of the tests to session id, while its turn runs.
func sendOnlyStopSay(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.Say(t.Context(), SayRequest{ID: id, Text: onlyStopSayText, PromptID: onlyStopSayPrompt}); err != nil {
		t.Fatalf("Say during the turn: %v", err)
	}
}

// owedSay returns the owner message of session id under promptID, as the store owes it, and fails the test when the store does
// not list it.
func owedSay(t *testing.T, path, id, promptID string) store.OwedPrompt {
	t.Helper()
	for _, owed := range owedOf(t, path, id) {
		if owed.PromptID == promptID {
			return owed
		}
	}
	t.Fatalf("OwedPrompts of session %s do not list prompt %s", id, promptID)
	return store.OwedPrompt{}
}

// requireLaterLaunchDelivers sends the owner's Say to session id, which launches its process in dir with the owner message say
// carried into it, then waits until that process has answered say. The process reads say once, under its write id, and the store
// reads say completed: the launch started it and a turn answered it.
func requireLaterLaunchDelivers(t *testing.T, m *Manager, path, id, dir string, say store.OwedPrompt) {
	t.Helper()
	clearStdinLog(t, dir)
	if err := m.Say(t.Context(), SayRequest{ID: id, Text: onlyStopLaunchText}); err != nil {
		t.Fatalf("Say to session %s: %v", id, err)
	}
	waitUntil(t, engineOf(m), "the later launch to answer the owner message", func() bool {
		return promptStateNow(t, path, id, say.PromptID) == store.PromptCompleted
	})
	if n := stdinLinesWith(t, dir, say.WriteID); n != 1 {
		t.Fatalf("stdin lines with the owner message %s of session %s = %d, want it read once", say.WriteID, id, n)
	}
}

// TestOnlyStopDiscardsLaterLaunchDeliversTheOwedSay leaves an owner message owed by each end of a session that is not the owner's
// Stop, then checks that a later launch of the session delivers it.
func TestOnlyStopDiscardsLaterLaunchDeliversTheOwedSay(t *testing.T) {
	t.Parallel()

	t.Run("after a process's own exit a later launch delivers the Say", func(t *testing.T) {
		t.Parallel()
		host := newOnlyStopHost(t)
		m := host.manager(t)
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "DIEQUEUED"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the first block", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake diequeued 1")
		})
		sendOnlyStopSay(t, m, id)
		waitHistory(t, engineOf(m), host.path, id, "the process's exit", func(h store.EngineHistory) bool {
			return h.State == "stopped"
		})
		requireLaterLaunchDelivers(t, m, host.path, id, dir, owedSay(t, host.path, id, onlyStopSayPrompt))
	})

	t.Run("after an idle stop a later launch delivers the Say", func(t *testing.T) {
		t.Parallel()
		host := newOnlyStopHost(t)
		m := host.manager(t)
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the turn's end", func(h store.EngineHistory) bool {
			return h.State == string(protocol.StateDone)
		})
		// The session is idle with an owner message owed to it. The message is seeded in the store, as a Say to an idle
		// session cannot be left queued at its idle stop.
		const idlePrompt, idleWrite = "p-idle-owed", "w-idle-owed"
		seed := []store.EngineOp{
			store.EnginePrompt{
				ID:       id,
				Text:     onlyStopSayText,
				PromptID: idlePrompt,
				Sender:   store.PromptSenderOwner,
				WriteID:  idleWrite,
			},
			store.EnginePromptState{ID: id, WriteID: idleWrite, State: store.PromptQueued},
		}
		if err = m.writer.Commit(t.Context(), id, seed...); err != nil {
			t.Fatalf("seed the owner message of session %s: %v", id, err)
		}

		pid := fakePID(t, dir)
		host.clock.advance(defaultIdleAfter)
		m.checkIdle(t.Context())
		requireGone(t, pid)
		if _, err := m.live(id); !errors.Is(err, ErrNoSession) {
			t.Fatalf("live after the idle stop: err = %v, want ErrNoSession", err)
		}
		requireLaterLaunchDelivers(t, m, host.path, id, dir, owedSay(t, host.path, id, idlePrompt))
	})

	t.Run("after Close a later launch delivers the Say", func(t *testing.T) {
		t.Parallel()
		host := newOnlyStopHost(t)
		first := host.manager(t)
		dir := t.TempDir()
		id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HANG"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(first), host.path, id, "the hanging reply block", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake hanging 1")
		})
		sendOnlyStopSay(t, first, id)
		waitUntil(t, engineOf(first), "the Say queued", func() bool {
			return promptStateNow(t, host.path, id, onlyStopSayPrompt) == store.PromptQueued
		})
		first.Close()

		later := host.manager(t)
		requireLaterLaunchDelivers(t, later, host.path, id, dir, owedSay(t, host.path, id, onlyStopSayPrompt))
	})

	t.Run("after a Claude discarded report on a queued Say a later launch delivers the Say", func(t *testing.T) {
		t.Parallel()
		host := newOnlyStopHost(t)
		m := host.manager(t)
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "DISCARDQUEUED"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the first block", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake discardqueued 1")
		})
		sendOnlyStopSay(t, m, id)
		exited := func(h store.EngineHistory) bool { return h.State == "stopped" }
		waitHistory(t, engineOf(m), host.path, id, "the exit after its report", exited)
		requireLaterLaunchDelivers(t, m, host.path, id, dir, owedSay(t, host.path, id, onlyStopSayPrompt))
	})
}

// TestOnlyStopDiscardsStopDiscardsTheOwedSay checks that the owner's Stop is what discards an owner message that is owed: a message
// carried into the stopped process, queued behind its turn, reads discarded and a later launch writes nothing of it.
func TestOnlyStopDiscardsStopDiscardsTheOwedSay(t *testing.T) {
	t.Parallel()

	t.Run("after Stop a later launch writes nothing of the Say and it reads discarded", func(t *testing.T) {
		t.Parallel()
		host := newOnlyStopHost(t)
		m := host.manager(t)
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HANG"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the hanging reply block", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake hanging 1")
		})
		// Two owner messages queue behind the held turn of this process. The first holds the next process's turn open, so the
		// second is owed to that process and is queued below the prompts it sends after its launch.
		if err = m.Say(t.Context(), SayRequest{ID: id, Text: "HANG", PromptID: "p-carried-hang"}); err != nil {
			t.Fatalf("Say of the carried message: %v", err)
		}
		sendOnlyStopSay(t, m, id)
		waitUntil(t, engineOf(m), "both messages queued", func() bool {
			return promptStateNow(t, host.path, id, "p-carried-hang") == store.PromptQueued &&
				promptStateNow(t, host.path, id, onlyStopSayPrompt) == store.PromptQueued
		})
		pid := fakePID(t, dir)
		if err = syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatalf("kill fake claude %d: %v", pid, err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the exit of the killed process", func(h store.EngineHistory) bool {
			return h.State != string(protocol.StateWorking)
		})
		requireGone(t, pid)
		carried := owedSay(t, host.path, id, "p-carried-hang")
		say := owedSay(t, host.path, id, onlyStopSayPrompt)

		// The next launch carries both messages, holds its turn on the first, and reads the second and the launch's own message
		// queued behind it.
		clearStdinLog(t, dir)
		if err = m.Say(t.Context(), SayRequest{ID: id, Text: onlyStopLaunchText}); err != nil {
			t.Fatalf("Say of the launch: %v", err)
		}
		waitUntil(t, engineOf(m), "the launch to read both queued messages", func() bool {
			return stdinLinesWith(t, dir, say.WriteID) == 1 && stdinLinesWith(t, dir, onlyStopLaunchText) == 1
		})
		if n := stdinLinesWith(t, dir, carried.WriteID); n != 1 {
			t.Fatalf("stdin lines with the carried message %s = %d, want it read once", carried.WriteID, n)
		}

		if err = m.Stop(t.Context(), id); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if got := promptStateNow(t, host.path, id, onlyStopSayPrompt); got != store.PromptDiscarded {
			t.Fatalf("state of the Say after Stop = %q, want %q", got, store.PromptDiscarded)
		}
		if owed := owedOf(t, host.path, id); len(owed) != 0 {
			t.Fatalf("OwedPrompts after Stop = %+v, want none", owed)
		}

		// The later launch writes nothing of the stopped Say: the Say is not carried, and it is not read.
		clearStdinLog(t, dir)
		if err = m.Say(t.Context(), SayRequest{ID: id, Text: onlyStopLastText}); err != nil {
			t.Fatalf("Say of the later launch: %v", err)
		}
		waitHistory(t, engineOf(m), host.path, id, "the later launch's reply", func(h store.EngineHistory) bool {
			return h.State == string(protocol.StateDone) && stdinLinesWith(t, dir, onlyStopLastText) == 1
		})
		if n := stdinLinesWith(t, dir, say.WriteID); n != 0 {
			t.Fatalf("stdin lines with the stopped Say %s = %d, want none", say.WriteID, n)
		}
		if got := promptStateNow(t, host.path, id, onlyStopSayPrompt); got != store.PromptDiscarded {
			t.Fatalf("state of the Say after the later launch = %q, want %q", got, store.PromptDiscarded)
		}
	})
}

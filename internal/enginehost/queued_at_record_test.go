package enginehost

import (
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestQueuedAtRecord checks that each prompt a headless session that is not a step is sent is stored queued in the write
// that records it, whatever its sender or path. Each subtest holds the fake claude before it writes any lifecycle line for
// the prompt: a WAITOPEN prompt writes nothing until fakeclaude.open exists in its directory (see fakeclaude.sh), and a
// holder withheld from its answer reads nothing. So the queued state the store reads is the engine's own, and claude has
// reported nothing about the prompt.
func TestQueuedAtRecord(t *testing.T) {
	t.Parallel()

	t.Run("start_first_prompt", func(t *testing.T) {
		t.Parallel()
		m, path := newTestManager(t, fakeClaudePath(t))
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "WAITOPEN"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		// The first prompt is the only prompt the store holds, with its empty sender and id, and it reads queued.
		want := []store.PromptState{{Text: "WAITOPEN", State: store.PromptQueued}}
		if got := promptStatesOf(t, path, id); !reflect.DeepEqual(got, want) {
			t.Fatalf("PromptStates while the first prompt is held = %+v, want %+v", got, want)
		}

		openHeldTurn(t, dir)
		waitHistory(t, engineOf(m), path, id, "the reply to the first prompt", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
	})

	t.Run("say", func(t *testing.T) {
		t.Parallel()
		m, path := newTestManager(t, fakeClaudePath(t))
		dir := t.TempDir()
		id := startFinishedSession(t, m, path, dir)

		if err := m.Say(t.Context(), SayRequest{ID: id, Text: "WAITOPEN say", PromptID: "say-held"}); err != nil {
			t.Fatalf("Say: %v", err)
		}
		requireQueuedInStore(t, path, id, "WAITOPEN say")

		openHeldTurn(t, dir)
		waitHistory(t, engineOf(m), path, id, "the reply to the say", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 2")
		})
	})

	t.Run("caller_event", func(t *testing.T) {
		t.Parallel()
		m, path := newTestManager(t, fakeClaudePath(t))
		dir := t.TempDir()
		id := startFinishedSession(t, m, path, dir)

		event := DeliverRequest{ID: id, Text: "WAITOPEN event", PromptID: "event-held"}
		if err := m.Deliver(t.Context(), event); err != nil {
			t.Fatalf("Deliver: %v", err)
		}
		requireQueuedInStore(t, path, id, "WAITOPEN event")

		openHeldTurn(t, dir)
		waitHistory(t, engineOf(m), path, id, "the reply to the caller event", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 2")
		})
	})

	t.Run("cron_fire", func(t *testing.T) {
		t.Parallel()
		m, path := newTestManager(t, fakeClaudePath(t))
		dir := t.TempDir()
		id := startFinishedSession(t, m, path, dir)

		fire := DeliverRequest{ID: id, Text: "WAITOPEN cron", PromptID: "cron-held"}
		if err := m.DeliverCron(t.Context(), fire); err != nil {
			t.Fatalf("DeliverCron: %v", err)
		}
		requireQueuedInStore(t, path, id, "WAITOPEN cron")

		openHeldTurn(t, dir)
		waitHistory(t, engineOf(m), path, id, "the reply to the cron fire", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 2")
		})
	})

	t.Run("message_during_attach_wait", func(t *testing.T) {
		t.Parallel()
		rig := newUnreachableRig(t)
		id, dir := startIdleSession(t, rig)
		// The holder of id is withheld, so the second manager's re-adoption of it waits for the holder's answer.
		pids := withholdAllOnRestart(t, rig, id)
		second := rig.manager(t, nil)
		reconcileWhileWithheld(t, rig, second)
		requireWaiting(t, second, id, false)

		// A caller event, not an owner's Say, since a Say to a waiting session is queued already.
		event := DeliverRequest{ID: id, Text: "EVENT-WAIT", PromptID: "event-wait"}
		if err := second.Deliver(t.Context(), event); err != nil {
			t.Fatalf("Deliver to waiting session %s: %v", id, err)
		}
		requireQueuedInStore(t, rig.path, id, "EVENT-WAIT")
		if n := stdinLinesWith(t, dir, "EVENT-WAIT"); n != 0 {
			t.Fatalf("fake claude read the queued message %d times while its holder withholds, want none", n)
		}

		// Released, the holder reads the queued message and answers it.
		if err := syscall.Kill(pids[id], syscall.SIGCONT); err != nil {
			t.Fatalf("resume holder of %s: %v", id, err)
		}
		awaitHoldersLive(t, rig, second, id)
		waitHistory(
			t,
			engineOf(second),
			rig.path,
			id,
			"the reply to the queued message",
			func(h store.EngineHistory) bool {
				return hasBlock(t, h, "fake reply 2")
			},
		)
	})

	t.Run("resume", func(t *testing.T) {
		t.Parallel()
		s, path := openStore(t)
		dir := t.TempDir()
		seedClaudeRow(t, s, "interrupted", dir, "interrupted", store.KindEngine)
		holdNextPrompt(t, dir)
		writer := NewWriter(WriterConfig{Applier: s})
		startRun(t, writer)
		m := newReconcileManager(t, s, writer, &fakeSink{})

		if err := m.Resume(t.Context(), "interrupted"); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		requireQueuedInStore(t, path, "interrupted", resumePrompt)

		openHeldTurn(t, dir)
		waitHistory(t, engineOf(m), path, "interrupted", "the reply to the resume", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
	})
}

// startFinishedSession starts a session in dir whose first prompt the fake claude answers, and waits until that turn has
// ended, so the session is idle. It returns the session's id.
func startFinishedSession(t *testing.T, m *Manager, path, dir string) string {
	t.Helper()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "first"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the end of the first turn", func(h store.EngineHistory) bool {
		return turnEndCount(h) == 1 && h.State == "done"
	})
	return id
}

// requireQueuedInStore fails unless the store reads the prompt with text in session id with its newest state queued.
func requireQueuedInStore(t *testing.T, path, id, text string) {
	t.Helper()
	states := promptStatesOf(t, path, id)
	for _, state := range states {
		if state.Text != text {
			continue
		}
		if state.State != store.PromptQueued {
			t.Fatalf("state of prompt %q of session %s = %q while claude holds it, want %q",
				text, id, state.State, store.PromptQueued)
		}
		return
	}
	t.Fatalf("prompt %q of session %s has no state in the store, want %q: %+v", text, id, store.PromptQueued, states)
}

// openHeldTurn makes fakeclaude.open in dir, so the WAITOPEN turn the fake claude there holds opens and is answered.
func openHeldTurn(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "fakeclaude.open"), nil, 0o600); err != nil {
		t.Fatalf("open the held turn: %v", err)
	}
}

// holdNextPrompt makes the fake claude in dir play WAITOPEN in place of the next prompt it reads, so that the resumed turn
// holds before its first lifecycle line.
func holdNextPrompt(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "fakeclaude.next"), []byte("WAITOPEN"), 0o600); err != nil {
		t.Fatalf("write fake claude next prompt: %v", err)
	}
}

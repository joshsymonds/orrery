package enginehost

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// plantFailingTransmit stops session id, then plants its stopped entry back in the live set. The next Say to id claims that
// entry, so its record stores the prompt and its transmit fails on the closed transport. The caller removes the entry with
// unplant.
func plantFailingTransmit(t *testing.T, m *Manager, id string) {
	t.Helper()
	stopped, err := m.live(id)
	if err != nil {
		t.Fatalf("live session %s: %v", id, err)
	}
	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// Stop waits for the pump, which removes the session, so the planted entry is the only one.
	m.mu.Lock()
	m.sessions[id] = stopped
	m.mu.Unlock()
}

// unplant removes the entry plantFailingTransmit planted for session id, so a later Say starts the session as it does for
// any row.
func unplant(m *Manager, id string) {
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()
}

// TestSaySucceedsWhenRecorded checks that a Say whose message is recorded succeeds even when the transmit that follows the
// record fails. The session is recorded failed with its notice, the message stays queued and owed, and the next launch of the
// session writes it. A client message carried through the ClientCarrier for the same case reads delivered.
func TestSaySucceedsWhenRecorded(t *testing.T) {
	t.Parallel()

	t.Run("failed_transmit_after_record_returns_nil_records_failed_with_notice_leaves_queued_next_launch_writes_it",
		func(t *testing.T) {
			t.Parallel()
			s, path := openStore(t)
			writer := NewWriter(WriterConfig{Applier: s})
			startRun(t, writer)
			sh, err := exec.LookPath("sh")
			if err != nil {
				t.Fatalf("find sh: %v", err)
			}
			sink := &fakeSink{}
			m := newHostedManager(t, Config{
				Shell:    sh,
				Claude:   fakeClaudePath(t),
				Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
				Writer:   writer,
				Now:      fixedClock,
				Notifier: sink,
				Store:    s,
			})
			t.Cleanup(m.Close)
			dir := t.TempDir()
			id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			waitHistory(t, engineOf(m), path, id, "the first reply block", func(h store.EngineHistory) bool {
				return hasBlock(t, h, "fake reply 1")
			})
			plantFailingTransmit(t, m, id)

			// The record stores the prompt before the transmit fails, so the Say succeeds.
			if err := m.Say(t.Context(), SayRequest{ID: id, Text: "again", PromptID: "p1"}); err != nil {
				t.Fatalf("Say whose transmit fails after the record: got %v, want nil", err)
			}
			unplant(m, id)

			row, err := s.EngineSession(t.Context(), id)
			if err != nil {
				t.Fatalf("read engine row %s: %v", id, err)
			}
			if row.State != stateFailed || row.Reason == "" {
				t.Fatalf("row after the failed transmit: state %q reason %q, want %q with a reason",
					row.State, row.Reason, stateFailed)
			}
			notices := sink.got()
			if !slices.ContainsFunc(notices, func(n Notice) bool {
				return n.Session == id && n.State == stateFailed
			}) {
				t.Fatalf("notices = %+v, want a failed notice for session %s", notices, id)
			}

			states, err := s.PromptStates(t.Context(), id)
			if err != nil {
				t.Fatalf("PromptStates %s: %v", id, err)
			}
			if !slices.ContainsFunc(states, func(p store.PromptState) bool {
				return p.PromptID == "p1" && p.State == store.PromptQueued
			}) {
				t.Fatalf("prompt states of %s = %+v, want p1 queued", id, states)
			}
			owed, err := s.OwedPrompts(t.Context(), id)
			if err != nil {
				t.Fatalf("OwedPrompts %s: %v", id, err)
			}
			if len(owed) != 1 || owed[0].PromptID != "p1" || owed[0].Text != "again" {
				t.Fatalf("owed prompts of %s = %+v, want the message p1 again", id, owed)
			}
			if _, marked, err := s.EnginePromptFailure(t.Context(), id, "p1"); err != nil || marked {
				t.Fatalf("failure marker of p1 = %v, %v, want none", marked, err)
			}

			// The next launch, a Say with a new prompt id, starts the process, which writes the owed message first.
			if err := m.Say(t.Context(), SayRequest{ID: id, Text: "third", PromptID: "p2"}); err != nil {
				t.Fatalf("Say with a new prompt id: %v", err)
			}
			history := waitHistory(
				t,
				engineOf(m),
				path,
				id,
				"the reply to the prompt sent after the owed message",
				func(h store.EngineHistory) bool {
					return hasBlock(t, h, "fake reply 3")
				},
			)
			// The reply can only come from the process the launch started, so the fake claude has logged that launch.
			if got := fakeArgs(t, dir); len(got) != 2 {
				t.Fatalf("fake claude starts = %d, want 2 (the first launch and the next one): %q", len(got), got)
			}
			// The prompts are written in order, the owed message first. A reply may land before the next prompt is recorded, so
			// the prompts and the replies are compared apart.
			var prompts, replies []string
			for _, line := range conversationOf(t, history) {
				if prompt, ok := strings.CutPrefix(line, "prompt: "); ok {
					prompts = append(prompts, prompt)
				} else if reply, ok := strings.CutPrefix(line, "reply: "); ok {
					replies = append(replies, reply)
				}
			}
			if want := []string{"hi", "again", "third"}; !slices.Equal(prompts, want) {
				t.Fatalf("prompts = %q, want %q", prompts, want)
			}
			if want := []string{"fake reply 1", "fake reply 2", "fake reply 3"}; !slices.Equal(replies, want) {
				t.Fatalf("replies = %q, want %q", replies, want)
			}
		})

	t.Run("carried_say_failed_transmit_after_record_receipt_reads_delivered", func(t *testing.T) {
		t.Parallel()
		rig := newCarrierRig(t, true)
		session, err := rig.manager.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "first"})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		waitHistory(t, engineOf(rig.manager), rig.path, session, "the first reply", func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
		rig.openTake(t, testHostName)
		plantFailingTransmit(t, rig.manager, session)

		rig.send(t, carrierPhone, sayMessage("say-unsent", rig.nextSeq(), session, "second"))
		wantReceipt(t, "say whose transmit fails after it is recorded", rig.settled(t, "say-unsent"),
			orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, "", "", false)
		if got := rig.promptStates(t, session)["say-unsent"]; got != store.PromptQueued {
			t.Fatalf("state of the message say-unsent = %q, want %q", got, store.PromptQueued)
		}
		unplant(rig.manager, session)
	})
}

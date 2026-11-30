package enginehost

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestCleanExitStops checks that a session whose process exits on its own with status 0, after its turn, and whose
// stdout closes at a line boundary is recorded stopped, with no failed notice. DIEQUEUED ends its turn and exits once
// the Say that follows it is read, so the exit reaches the session through the real transport.
func TestCleanExitStops(t *testing.T) {
	t.Parallel()
	sink := &fakeSink{}
	_, path := openStore(t)
	m := newManagerOn(t, path, fakeClaudePath(t), sink)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "DIEQUEUED"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake diequeued 1")
	})
	if err = m.Say(t.Context(), SayRequest{ID: id, Text: "dying words", PromptID: "p-dying"}); err != nil {
		t.Fatalf("Say during the turn: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the clean exit's stopped state", func(h store.EngineHistory) bool {
		return h.State == "stopped"
	})
	for _, notice := range sink.got() {
		if notice.Session == id && notice.State == stateFailed {
			t.Fatalf("notice %+v for a clean exit, want no failed notice", notice)
		}
	}
}

// TestCleanExitStopsErrorStillFails checks that a session whose process exits with status 3 is recorded failed, with
// its exit status and the last line of its stderr as the reason, and that the owner gets a failed notice of it.
func TestCleanExitStopsErrorStillFails(t *testing.T) {
	t.Parallel()
	sink := &fakeSink{}
	_, path := openStore(t)
	m := newManagerOn(t, path, fakeClaudePath(t), sink)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "DIE"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	history := waitHistory(t, engineOf(m), path, id, "the failed state", func(h store.EngineHistory) bool {
		return h.State == "failed"
	})
	reason := ""
	for _, fields := range changedFields(t, history) {
		if fields["reason"] != "" {
			reason = fields["reason"]
		}
	}
	if !strings.Contains(reason, "exit status 3") || !strings.HasSuffix(reason, "fake died") {
		t.Fatalf("failed reason = %q, want the exit status 3 and a suffix fake died", reason)
	}
	waitUntil(t, engineOf(m), "the failed notice of the session", func() bool {
		return failedNoticeOf(sink.got(), id, reason)
	})
}

package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/conversation"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// orderQueueLine is a queue-operation record that enqueues a message, which makes it wait in the transcript's queue.
const orderQueueLine = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-02T03:04:05Z",` +
	`"sessionId":"s","content":"synthetic queued message"}` + "\n"

// TestWatchStepSendsNoStateAheadOfItsSeq appends a queue record between the two reads of one step, the transcript
// state's and the delta's. Whichever step sends the waiting message, its seq must cover the queue record: a client that
// resumes at that seq must not be told again of a line whose state it already holds.
func TestWatchStepSendsNoStateAheadOfItsSeq(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	base := `{"type":"user","message":{"role":"user","content":"synthetic prompt"}}` + "\n"
	if err := os.WriteFile(path, []byte(base), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	w := &conversationWatch{
		panes: panesServer{queues: conversation.NewQueues()},
		limit: 10,
	}
	pane := &v1.Pane{State: string(protocol.StateWorking)}
	if _, _, err := w.stepAt(pane, path); err != nil {
		t.Fatalf("first step: %v", err)
	}

	queueEnd := int64(len(base) + len(orderQueueLine))
	w.betweenReads = func() {
		w.betweenReads = nil
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open transcript: %v", err)
		}
		if _, err = file.WriteString(orderQueueLine); err != nil {
			t.Fatalf("append queue record: %v", err)
		}
		if err = file.Close(); err != nil {
			t.Fatalf("close transcript: %v", err)
		}
	}
	sentWaiting := false
	for step := range 2 {
		msg, send, err := w.stepAt(pane, path)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if !send || len(msg.GetState().GetWaiting()) == 0 {
			continue
		}
		sentWaiting = true
		if msg.GetSeq() < queueEnd {
			t.Fatalf("step %d sent waiting %v at seq %d, want a seq that covers the queue record, at least %d",
				step, msg.GetState().GetWaiting(), msg.GetSeq(), queueEnd)
		}
	}
	if !sentWaiting {
		t.Fatal("no step sent the queue record's message")
	}
}

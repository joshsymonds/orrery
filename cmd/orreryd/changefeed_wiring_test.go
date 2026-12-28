package main

import (
	"context"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The session and its task are invented.
const (
	changeFeedWiringSession = "changes-wiring-session"
	changeFeedWiringTask    = "changes-wiring-task"
	changeFeedWiringStamp   = 1_700_000_000
)

// changeFeedWiringClient returns a Changes client that dials the session socket at path.
func changeFeedWiringClient(t *testing.T, path string) enginev1connect.ChangesClient {
	t.Helper()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", path)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return enginev1connect.NewChangesClient(&http.Client{Transport: transport}, "http://changes.invalid")
}

// TestOrrerydStreamFeedRelaysAppendedSessions checks that a --sessions orreryd relays a store write that appends an
// event for a session to the Changes.Watch streams on its session socket. The stream opens with the opened message,
// then receives a Scheduler refresh and the appended event, separately or coalesced.
func TestOrrerydStreamFeedRelaysAppendedSessions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, getenv := openSessionStore(t)
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	host, socket := startSessionsHost(t, st, getenv, nil)

	stream, err := changeFeedWiringClient(t, socket).Watch(ctx, connect.NewRequest(&enginev1.ChangesWatchRequest{}))
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("Receive opened change: %v", stream.Err())
	}
	if !stream.Msg().GetOpened() {
		t.Fatalf("first watched change = %v, want the opened message", stream.Msg())
	}

	// The first placement round can publish its labels after Watch opens.
	// Exercise that ordering even when the daemon completed startup early.
	scheduler := protocol.ServiceID("scheduler")
	host.delivery.ThreadChanges(0, []string{scheduler})
	reader := store.NewReader(path)
	before, err := reader.Events(ctx, 0, 1)
	if err != nil {
		t.Fatalf("read newest event seq: %v", err)
	}
	if err := st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineTask{ID: changeFeedWiringSession, TaskID: changeFeedWiringTask},
	}, time.Unix(changeFeedWiringStamp, 0)); err != nil {
		t.Fatalf("append event for %s: %v", changeFeedWiringSession, err)
	}

	after, err := reader.Events(ctx, before.Newest, 10)
	if err != nil {
		t.Fatalf("read events after seq %d: %v", before.Newest, err)
	}
	var refreshed bool
	for {
		if !stream.Receive() {
			t.Fatalf("Receive change: %v", stream.Err())
		}
		msg := stream.Msg()
		if msg.GetOpened() {
			t.Fatalf("duplicate opened: %v", msg)
		}
		if msg.GetSeq() == 0 && slices.Equal(msg.GetSessions(), []string{scheduler}) {
			refreshed = true
			continue
		}
		if msg.GetSeq() != after.Newest || after.Newest <= before.Newest {
			t.Errorf("watched change seq = %d, want %d, the seq of the appended event", msg.GetSeq(), after.Newest)
		}
		want := []string{changeFeedWiringSession}
		if slices.Contains(msg.GetSessions(), scheduler) {
			refreshed = true
			want = append(want, scheduler)
			slices.Sort(want)
		}
		if !refreshed || !slices.Equal(msg.GetSessions(), want) {
			t.Errorf("watched sessions = %q, want %q and a Scheduler refresh", msg.GetSessions(), want)
		}
		break
	}

	// The watch ends before the host stops, so the session socket does not wait out its shutdown on it.
	cancel()
	if err := host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
}

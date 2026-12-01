package server_test

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const (
	// pushTimerBuffer is how many keepalive timers a push test's host may arm before the test fires one.
	pushTimerBuffer = 16
	// pushWatchKind is the inbox kind of the item that a WatchConversation queues for its host.
	pushWatchKind = "watch_conversation"
	// pushLimit is the limit of each push test's watch, so a reset sends the two newest replies of its transcript.
	pushLimit = 2
)

// startPushHost starts a conversation pane on the tmux server of routingHost, whose pane is routingPane, with a
// transcript that holds the synthetic prompt and replies 1 and 2. It runs routingHost's host loop over that server,
// whose streams arm their keepalive timers through newTimer, and returns the rig and the transcript's path.
func startPushHost(t *testing.T, newTimer func(time.Duration) (<-chan time.Time, func() bool)) (*paneWorkRig, string) {
	t.Helper()
	hostTmux := newTmuxServer(t)
	for i := range 3 {
		startSession(t, hostTmux, fmt.Sprintf("f%d", i), longCommand)
	}
	path := writeConversation(t, 2)
	pane := conversationPane(t, hostTmux, liveOptions(path))
	if pane != routingPane {
		t.Fatalf("the conversation pane on host %s is %s, want %s", routingHost, pane, routingPane)
	}
	rig := newPaneWorkRig(t)
	rig.startHostWith(t, hostTmux, newTimer)
	rig.awaitTake(t)
	return rig, path
}

// pushController returns the Panes client of a controller that serves routingHost through the rig's Hosts client. Its
// serve shuts down when shutdown closes. Its own tmux server runs one session, so the server is up while the test runs.
func pushController(t *testing.T, rig *paneWorkRig, shutdown <-chan struct{}) orreryv1connect.PanesClient {
	t.Helper()
	tmux := newTmuxServer(t)
	startSession(t, tmux, "c", longCommand)
	return routingClient(t, tmux, server.Config{
		Hosts: []*node.Client{rig.agent}, Fleet: rig.fleet, Shutdown: shutdown,
	})
}

// pushRequest is the WatchConversation request that watches routingPane on routingHost from its newest items.
func pushRequest() *orreryv1.WatchConversationRequest {
	return &orreryv1.WatchConversationRequest{Pane: routingPane, Host: routingHost, Limit: pushLimit}
}

// openPushWatch starts WatchConversation with req on its own goroutine, as openConversation does, and returns the
// stream and the function that cancels the call. The call is waited for at cleanup.
func openPushWatch(
	t *testing.T, client orreryv1connect.PanesClient, req *orreryv1.WatchConversationRequest,
) (*convStream, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s := &convStream{msgs: make(chan *orreryv1.WatchConversationResponse), done: make(chan struct{})}
	go s.run(ctx, client, req)
	t.Cleanup(func() {
		cancel()
		<-s.done
	})
	return s, cancel
}

// itemDelta returns the next delta of stream that carries items. A delta with no items, such as a state change, is
// passed over.
func itemDelta(t *testing.T, stream *convStream) *orreryv1.WatchConversationResponse {
	t.Helper()
	for {
		if msg := stream.nextDelta(t); len(msg.GetItems()) > 0 {
			return msg
		}
	}
}

// fireKeepalive fires the keepalive timer that the host's stream armed after its last message, and returns the
// keepalive the stream sends. A message before the keepalive that is not one is a change the pane made, and it arms
// the timer that the next fire needs.
func fireKeepalive(
	t *testing.T, armed <-chan chan time.Time, stream *convStream,
) *orreryv1.WatchConversationResponse {
	t.Helper()
	for {
		fire := <-armed
		fire <- time.Time{}
		if msg := stream.next(t); isKeepalive(msg) {
			return msg
		}
	}
}

// TestPaneWatchPushQueuesOneWatchItem watches routingPane on routingHost through a controller. The watch queues one
// watch_conversation item in the host's inbox, which stays open while the stream runs, and the first delta names the
// pane with its host.
func TestPaneWatchPushQueuesOneWatchItem(t *testing.T) {
	t.Parallel()

	rig, _ := startPushHost(t, neverTimer)
	before := rig.inboxKinds(t, routingHost)
	stream, _ := openPushWatch(t, pushController(t, rig, nil), pushRequest())
	first := stream.next(t)

	gained := inboxQueued(before, rig.inboxKinds(t, routingHost))
	if !maps.Equal(gained, map[string]int{pushWatchKind: 1}) {
		t.Fatalf("the watch queued %v in the inbox of %s, want one %s", gained, routingHost, pushWatchKind)
	}
	if open := rig.openWatches(t); len(open) != 1 {
		t.Fatalf("open watches of %s = %v, want one while the stream runs", routingHost, open)
	}
	if got := first.GetState().GetPane().GetHost(); got != routingHost {
		t.Fatalf("pane of the first delta has host %q, want %q", got, routingHost)
	}
}

// TestPaneWatchPushStreamsAppendedDeltas appends transcript lines to the pane's transcript on the host. Each line
// reaches the client as a delta of the controller's stream, which carries the line's items and the seq past it.
func TestPaneWatchPushStreamsAppendedDeltas(t *testing.T) {
	t.Parallel()

	rig, path := startPushHost(t, neverTimer)
	stream, _ := openPushWatch(t, pushController(t, rig, nil), pushRequest())
	id := filepath.Base(path)
	first := stream.next(t)
	if !first.GetReset_() || first.GetTranscript() != id || first.GetSeq() != fileSize(t, path) {
		t.Fatalf("first delta reset=%v transcript=%q seq=%d, want a reset of %q at seq %d",
			first.GetReset_(), first.GetTranscript(), first.GetSeq(), id, fileSize(t, path))
	}
	assertTexts(t, first.GetItems(), "synthetic reply 1", "synthetic reply 2")

	appendTranscript(t, path, replyLine(3))
	delta := itemDelta(t, stream)
	if delta.GetReset_() || delta.GetTranscript() != id {
		t.Fatalf("appended delta reset=%v transcript=%q, want a plain delta of %q",
			delta.GetReset_(), delta.GetTranscript(), id)
	}
	assertTexts(t, delta.GetItems(), "synthetic reply 3")

	appendTranscript(t, path, replyLine(4)+replyLine(5))
	var texts []string
	for len(texts) < 2 {
		delta = itemDelta(t, stream)
		if delta.GetReset_() {
			t.Fatal("an appended transcript sent a reset")
		}
		texts = append(texts, itemTexts(delta.GetItems())...)
	}
	if want := []string{"synthetic reply 4", "synthetic reply 5"}; !slices.Equal(texts, want) {
		t.Fatalf("appended items = %q, want %q", texts, want)
	}
	if delta.GetSeq() != fileSize(t, path) {
		t.Fatalf("seq after the appended lines = %d, want %d", delta.GetSeq(), fileSize(t, path))
	}
}

// TestPaneWatchPushResetAndResume resumes a watch from the transcript and seq a client holds, through the host. A
// resume at the held seq sends the lines after it, with the whole state, and no reset. A seq the transcript refuses
// resets the stream to the newest items, as it does for a local pane.
func TestPaneWatchPushResetAndResume(t *testing.T) {
	t.Parallel()

	rig, path := startPushHost(t, neverTimer)
	client := pushController(t, rig, nil)
	id := filepath.Base(path)
	watch, _ := openPushWatch(t, client, pushRequest())
	held := watch.next(t).GetSeq()
	appendTranscript(t, path, replyLine(3))

	resumed, _ := openPushWatch(t, client, &orreryv1.WatchConversationRequest{
		Pane: routingPane, Host: routingHost, Limit: pushLimit, Transcript: id, After: held,
	})
	resume := resumed.next(t)
	if resume.GetReset_() || resume.GetTranscript() != id || resume.GetSeq() != fileSize(t, path) {
		t.Fatalf("resume reset=%v transcript=%q seq=%d, want no reset of %q at seq %d",
			resume.GetReset_(), resume.GetTranscript(), resume.GetSeq(), id, fileSize(t, path))
	}
	assertTexts(t, resume.GetItems(), "synthetic reply 3")
	if resume.GetState() == nil {
		t.Fatal("resume carries no state, want the whole state on its first delta")
	}

	refused, _ := openPushWatch(t, client, &orreryv1.WatchConversationRequest{
		Pane: routingPane, Host: routingHost, Limit: pushLimit, Transcript: id, After: held + 1,
	})
	reset := refused.next(t)
	if !reset.GetReset_() || reset.GetSeq() != fileSize(t, path) {
		t.Fatalf("refused seq reset=%v seq=%d, want a reset at seq %d",
			reset.GetReset_(), reset.GetSeq(), fileSize(t, path))
	}
	assertTexts(t, reset.GetItems(), "synthetic reply 2", "synthetic reply 3")
}

// TestPaneWatchPushKeepaliveOnFakeClock holds a quiet watch open with the host's keepalive timers under the test's
// control. Each keepalive the host sends on a fired timer reaches the client as a delta with the stream's transcript
// and seq and nothing else.
func TestPaneWatchPushKeepaliveOnFakeClock(t *testing.T) {
	t.Parallel()

	armed := make(chan chan time.Time, pushTimerBuffer)
	newTimer := func(time.Duration) (<-chan time.Time, func() bool) {
		fire := make(chan time.Time, 1)
		armed <- fire
		return fire, func() bool { return true }
	}
	rig, path := startPushHost(t, newTimer)
	stream, _ := openPushWatch(t, pushController(t, rig, nil), pushRequest())
	first := stream.next(t)

	for range 2 {
		msg := fireKeepalive(t, armed, stream)
		if msg.GetTranscript() != filepath.Base(path) || msg.GetSeq() != first.GetSeq() || msg.GetReset_() ||
			len(msg.GetItems()) != 0 || msg.GetState() != nil {
			t.Fatalf("keepalive transcript=%q seq=%d reset=%v items=%d state=%v, want a keepalive at seq %d",
				msg.GetTranscript(), msg.GetSeq(), msg.GetReset_(), len(msg.GetItems()), msg.GetState(),
				first.GetSeq())
		}
	}
}

// TestPaneWatchPushEndsWatchWhenClientGoes cancels the client's stream. Its watch item is settled on the controller.
// A transcript line appended after that makes the host push its next delta for the watch, which the controller
// refuses, so the host's watch ends.
func TestPaneWatchPushEndsWatchWhenClientGoes(t *testing.T) {
	t.Parallel()

	rig, path := startPushHost(t, neverTimer)
	stream, cancel := openPushWatch(t, pushController(t, rig, nil), pushRequest())
	stream.next(t)
	open := rig.openWatches(t)
	if len(open) != 1 || rig.hostWatches() != 1 {
		t.Fatalf("open watches of %s = %v and %d running on the host, want one of each while the stream runs",
			routingHost, open, rig.hostWatches())
	}

	cancel()
	waittest.Until(t, nil, "the watch item of "+routingHost+" is settled", func() bool {
		return len(rig.openWatches(t)) == 0
	})
	appendTranscript(t, path, replyLine(3))
	waittest.Until(t, nil, "the host ends its watch", func() bool {
		return rig.hostWatches() == 0
	})
	requireRoutedError(t, "a delta of the ended watch", rig.pushDelta(t, open[0]), connect.CodeNotFound,
		"no open watch")
}

// TestPaneWatchPushNewServeLeavesNoWatch stops the serve that holds a watch. The watch item is settled, and once a
// transcript line is appended the host's watch pushes its delta, which is refused, so the host ends its watch. A new
// serve over the same orreryd then holds the only watch on the host.
func TestPaneWatchPushNewServeLeavesNoWatch(t *testing.T) {
	t.Parallel()

	rig, path := startPushHost(t, neverTimer)
	shutdown := make(chan struct{})
	stream, _ := openPushWatch(t, pushController(t, rig, shutdown), pushRequest())
	stream.next(t)
	old := rig.openWatches(t)
	if len(old) != 1 {
		t.Fatalf("open watches of %s = %v, want one while the stream runs", routingHost, old)
	}

	close(shutdown)
	if code := connect.CodeOf(stream.end(t)); code != connect.CodeUnavailable {
		t.Fatalf("the stream of the stopped serve ended with code %v, want unavailable", code)
	}
	waittest.Until(t, nil, "the watch item of "+routingHost+" is settled", func() bool {
		return len(rig.openWatches(t)) == 0
	})
	appendTranscript(t, path, replyLine(3))
	waittest.Until(t, nil, "the host ends the watch of the stopped serve", func() bool {
		return rig.hostWatches() == 0
	})

	second, _ := openPushWatch(t, pushController(t, rig, nil), pushRequest())
	second.next(t)
	if n := rig.hostWatches(); n != 1 {
		t.Fatalf("the host runs %d watches under the new serve, want its own only", n)
	}
	if open := rig.openWatches(t); len(open) != 1 || open[0] == old[0] {
		t.Fatalf("open watches of %s = %v after the new serve, want its own only", routingHost, open)
	}
}

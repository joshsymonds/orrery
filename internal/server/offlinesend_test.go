package server_test

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// landedTitle is the title the offline sends test renames the pane to, which shows that its Rename has landed.
const landedTitle = "landed title"

// TestOfflineSendQueuesReadsAnswerUnavailable checks that while routingHost holds no Take, each read of a pane of the host
// answers unavailable at once, naming the host and when the controller last heard it, and queues nothing in the host's
// inbox. The reads are Screen, Conversation, Older and PullQueued.
func TestOfflineSendQueuesReadsAnswerUnavailable(t *testing.T) {
	t.Parallel()
	a := newTmuxServer(t)
	b := newTmuxServer(t)
	startRoutingPane(t, a, routingController)
	side := startPaneWorkSide(t, b)
	rig := newPaneWorkRig(t)
	rig.reportHeard(t)
	panes := routingClient(t, a, server.Config{Hosts: []*node.Client{rig.agent}, Fleet: rig.fleet})

	reads := []string{"Screen", "Conversation", "Older", "PullQueued"}
	want := (&fleetctl.UnavailableError{Host: routingHost, Heard: paneWorkHeard()}).Error()
	for _, call := range paneWorkCalls() {
		if !slices.Contains(reads, call.name) {
			continue
		}
		_, err := answerAtOnce(t, rig.armed, call.name+" of "+routingPane+" on "+routingHost,
			func() (proto.Message, error) { return call.call(t, panes, routingHost, routingPane, side) })
		requireRoutedError(t, call.name+" of "+routingPane+" on "+routingHost, err, connect.CodeUnavailable, want)
	}
	if queued := rig.inboxKinds(t, routingHost); len(queued) != 0 {
		t.Fatalf("the reads queued %v in the inbox of %s, want none", queued, routingHost)
	}
}

// TestOfflineSendQueuesSendsAnswerQueuedAndLandInOrder checks that while routingHost holds no Take, each send to a pane
// of the host answers queued at once, and queues one item of its kind. Once the host takes, the sends land in the order
// they were queued: the text, then the key, then the seen time, then the title.
func TestOfflineSendQueuesSendsAnswerQueuedAndLandInOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := newTmuxServer(t)
	b := newTmuxServer(t)
	local := startPaneWorkSide(t, a)
	remote := startPaneWorkSide(t, b)
	rig := newPaneWorkRig(t)
	panes := routingClient(t, a, server.Config{Hosts: []*node.Client{rig.agent}, Fleet: rig.fleet})

	readUpTo := int64(routedSeen)
	sends := []struct {
		name string
		kind string
		send func() (bool, error)
	}{
		{"SendText", "send_text", func() (bool, error) {
			resp, err := panes.SendText(ctx, connect.NewRequest(&orreryv1.SendTextRequest{
				Pane: routingPane, Text: routedText, Host: routingHost,
			}))
			if err != nil {
				return false, err
			}
			return resp.Msg.GetQueued(), nil
		}},
		{"SendKeys", "send_keys", func() (bool, error) {
			resp, err := panes.SendKeys(ctx, connect.NewRequest(&orreryv1.SendKeysRequest{
				Pane: routingPane, Keys: []string{"Escape"}, Host: routingHost,
			}))
			if err != nil {
				return false, err
			}
			return resp.Msg.GetQueued(), nil
		}},
		{"MarkSeen", "mark_seen", func() (bool, error) {
			resp, err := panes.MarkSeen(ctx, connect.NewRequest(&orreryv1.MarkSeenRequest{
				Pane: routingPane, ReadUpTo: &readUpTo, Host: routingHost,
			}))
			if err != nil {
				return false, err
			}
			return resp.Msg.GetQueued(), nil
		}},
		{"Rename", "rename", func() (bool, error) {
			resp, err := panes.Rename(ctx, connect.NewRequest(&orreryv1.PanesRenameRequest{
				Pane: routingPane, Title: landedTitle, Host: routingHost,
			}))
			if err != nil {
				return false, err
			}
			return resp.Msg.GetQueued(), nil
		}},
	}
	kinds := make(map[string]int, len(sends))
	for _, send := range sends {
		queued, err := answerAtOnce(t, rig.armed, send.name+" to "+routingPane+" on "+routingHost, send.send)
		if err != nil {
			t.Fatalf("%s to %s on %s: %v", send.name, routingPane, routingHost, err)
		}
		if !queued {
			t.Fatalf("%s to %s on %s answered queued false, want queued true", send.name, routingPane, routingHost)
		}
		kinds[send.kind] = 1
	}
	if queued := rig.inboxKinds(t, routingHost); !maps.Equal(queued, kinds) {
		t.Fatalf("the sends queued %v in the inbox of %s, want %v", queued, routingHost, kinds)
	}
	if got := routedOption(t, b, routingPane, protocol.OptionSeen); got != "" {
		t.Fatalf("seen of %s on %s = %q before the host takes, want unset", routingPane, routingHost, got)
	}

	rig.startHost(t, b)
	// The pane is working, so the text is typed and then Enter is pressed, rather than pasted: the text, Enter, then Escape.
	awaitInput(t, paneExited(t, b, routingPane), remote.file, routedText+"\r\x1b")
	waittest.Until(t, nil, "the rename of "+routingPane+" on "+routingHost+" lands", func() bool {
		return routedOption(t, b, routingPane, protocol.OptionLabel) == landedTitle
	})
	if got := routedOption(t, b, routingPane, protocol.OptionSeen); got != fmt.Sprint(routedSeen) {
		t.Fatalf("seen of %s on %s = %q, want %d", routingPane, routingHost, got, routedSeen)
	}
	pqAssertQuiet(t, a, routingPane, local.file)
}

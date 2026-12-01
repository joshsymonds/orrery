package server_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// absentPane is a pane ID that no tmux server of a test has.
const absentPane = "%999999"

// paneWorkSide is one pane a pane work test calls: routingPane on its own tmux server, set up as startPaneWorkSide sets
// it up. file is the file the pane records its input in, and transcript is the transcript its options name.
type paneWorkSide struct {
	tmux       *tmuxctl.Client
	file       string
	transcript string
}

// startPaneWorkSide starts routingPane on tmux as a live Claude session with an orrery ID, and returns it as a
// paneWorkSide. Its screen is the same whichever server it is on, so a local and a remote call read the same answer.
func startPaneWorkSide(t *testing.T, tmux *tmuxctl.Client) paneWorkSide {
	t.Helper()
	pane, file := startRoutingPane(t, tmux, "shared")
	transcript := writeNewestTranscript(t,
		routedPrompt("older prompt"), routedPrompt("newer prompt"), pqLine(t, "enqueue", "alpha line", ""),
	)
	setRoutedOptions(t, tmux, pane, liveOptions(transcript))
	setRoutedOptions(t, tmux, pane, map[string]string{protocol.OptionID: "shared-1"})
	return paneWorkSide{tmux: tmux, file: file, transcript: transcript}
}

// pullWhenInput runs PullQueued of pane on host through panes, and returns the answer as a PullQueuedResponse. A live pull
// waits for the Up key that the pane records in side's input file, and the test then appends a popAll line to side's
// transcript, so the pull takes the queued line. A pull that answers before the key was sent was refused, and its error is
// returned as it came.
func pullWhenInput(
	t *testing.T, panes orreryv1connect.PanesClient, host, pane string, side paneWorkSide,
) (proto.Message, error) {
	t.Helper()
	pulled := make(chan pqResult, 1)
	go func() {
		resp, err := panes.PullQueued(t.Context(), connect.NewRequest(&orreryv1.PullQueuedRequest{
			Pane: pane, Host: host,
		}))
		if err != nil {
			pulled <- pqResult{err: err}
			return
		}
		pulled <- pqResult{text: resp.Msg.GetText()}
	}()
	waittest.UntilIdle(t, nil, "the Up key of the pull in "+side.file, func() bool {
		return len(pulled) > 0 || strings.Contains(inputOf(t, side.file), pqUp)
	})
	if len(pulled) == 0 {
		pqAppend(t, side.transcript, pqLine(t, "popAll", "alpha line", ""))
	}
	got := <-pulled
	if got.err != nil {
		return nil, got.err
	}
	return &orreryv1.PullQueuedResponse{Text: got.text}, nil
}

// inputOf returns what the pane whose input file is file has recorded so far, or "" when it has recorded nothing.
func inputOf(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read input: %v", err)
	}
	return string(data)
}

// paneWorkCall is one Panes call that acts on a pane of a host. call runs it on pane through panes, naming host as its
// host, and returns the message it answered with, or the error. kind is the inbox kind that a remote call queues.
type paneWorkCall struct {
	name string
	kind string
	call func(t *testing.T, panes orreryv1connect.PanesClient, host, pane string, side paneWorkSide) (proto.Message, error)
}

// paneWorkCalls returns the eight Panes calls that act on a pane of a host, each with the inbox kind it queues remotely.
func paneWorkCalls() []paneWorkCall {
	return []paneWorkCall{
		{"Screen", "screen", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.Screen(t.Context(), connect.NewRequest(&orreryv1.ScreenRequest{Pane: pane, Host: host}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"Conversation", "conversation", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.Conversation(t.Context(), connect.NewRequest(&orreryv1.ConversationRequest{
				Pane: pane, Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"SendText", "send_text", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.SendText(t.Context(), connect.NewRequest(&orreryv1.SendTextRequest{
				Pane: pane, Text: routedText, Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"SendKeys", "send_keys", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.SendKeys(t.Context(), connect.NewRequest(&orreryv1.SendKeysRequest{
				Pane: pane, Keys: []string{"Escape"}, Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"MarkSeen", "mark_seen", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			readUpTo := int64(routedSeen)
			resp, err := panes.MarkSeen(t.Context(), connect.NewRequest(&orreryv1.MarkSeenRequest{
				Pane: pane, ReadUpTo: &readUpTo, Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"Rename", "rename", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, _ paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.Rename(t.Context(), connect.NewRequest(&orreryv1.PanesRenameRequest{
				Pane: pane, Title: "renamed pane", Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
		{"PullQueued", "pull_queued", pullWhenInput},
		{"Older", "older", func(
			t *testing.T, panes orreryv1connect.PanesClient, host, pane string, side paneWorkSide,
		) (proto.Message, error) {
			t.Helper()
			resp, err := panes.Older(t.Context(), connect.NewRequest(&orreryv1.OlderRequest{
				Pane: pane, Transcript: filepath.Base(side.transcript),
				Before: int64(len(routedPrompt("older prompt")) + 1), Host: host,
			}))
			if err != nil {
				return nil, err
			}
			return resp.Msg, nil
		}},
	}
}

// requireSameAnswer requires the answer of a call on a remote pane to be the answer of the same call on the local pane.
// Two messages must be equal. Two errors must read the same, which carries the Connect code and the message of each. A
// call that answers on one side only is a failure.
func requireSameAnswer(
	t *testing.T,
	what string,
	local proto.Message,
	localErr error,
	remote proto.Message,
	remoteErr error,
) {
	t.Helper()
	if (localErr == nil) != (remoteErr == nil) {
		t.Fatalf("%s: the local call answered %v, the remote call %v", what, localErr, remoteErr)
	}
	if localErr != nil {
		if remoteErr.Error() != localErr.Error() {
			t.Fatalf("%s: the remote call failed %q, want the local failure %q", what, remoteErr, localErr)
		}
		return
	}
	if !proto.Equal(remote, local) {
		t.Fatalf("%s: the remote call answered %v, want the local answer %v", what, remote, local)
	}
}

// pairedPaneWork starts the two sides of a pane work test: routingPane on a controller's own tmux server, and the same
// pane on routingHost's server, whose host loop runs. It returns the controller's Panes client, which names the
// controller's host for a local call and routingHost for a remote one, the rig, and both sides.
func pairedPaneWork(t *testing.T) (orreryv1connect.PanesClient, *paneWorkRig, paneWorkSide, paneWorkSide) {
	t.Helper()
	a := newTmuxServer(t)
	b := newTmuxServer(t)
	local := startPaneWorkSide(t, a)
	remote := startPaneWorkSide(t, b)
	rig := newPaneWorkRig(t)
	rig.startHost(t, b)
	rig.awaitHost(t)
	panes := routingClient(t, a, server.Config{Hosts: []*node.Client{rig.agent}, Fleet: rig.fleet})
	return panes, rig, local, remote
}

// TestPaneWorkEachCallQueuesOneItem runs each of the eight Panes calls that act on a pane, on the pane of routingHost
// and on the same pane of the controller, which a local call names as its own host. Each remote call queues exactly one
// item of its kind in the host's inbox, answers what the local call answers, and dials the fake agent not at all.
func TestPaneWorkEachCallQueuesOneItem(t *testing.T) {
	t.Parallel()
	for _, call := range paneWorkCalls() {
		t.Run(call.name, func(t *testing.T) {
			t.Parallel()
			panes, rig, local, remote := pairedPaneWork(t)
			before := rig.inboxKinds(t, routingHost)
			localMsg, localErr := call.call(t, panes, routingController, routingPane, local)
			remoteMsg, remoteErr := call.call(t, panes, routingHost, routingPane, remote)
			if queued := inboxQueued(before, rig.inboxKinds(t, routingHost)); !maps.Equal(queued, map[string]int{
				call.kind: 1,
			}) {
				t.Fatalf("%s on %s queued %v in the inbox, want one %s item", call.name, routingHost, queued, call.kind)
			}
			requireSameAnswer(t, call.name+" on "+routingHost, localMsg, localErr, remoteMsg, remoteErr)
			if dials := rig.dials.Load(); dials != 0 {
				t.Fatalf("the fake agent of %s was dialed %d times, want none", routingHost, dials)
			}
		})
	}
}

// TestPaneWorkEachCallPassesTheHostsErrors runs each of the eight Panes calls on a pane the host does not have, through the
// controller and on the controller's own pane, where the same call fails too. Each remote call queues exactly one item of
// its kind, fails with the same Connect error the local call fails with, and dials the fake agent not at all.
func TestPaneWorkEachCallPassesTheHostsErrors(t *testing.T) {
	t.Parallel()
	for _, call := range paneWorkCalls() {
		t.Run(call.name, func(t *testing.T) {
			t.Parallel()
			panes, rig, local, remote := pairedPaneWork(t)
			before := rig.inboxKinds(t, routingHost)
			localMsg, localErr := call.call(t, panes, routingController, absentPane, local)
			if localErr == nil {
				t.Fatalf("%s of %s on %s answered %v, want the error of an absent pane", call.name, absentPane,
					routingController, localMsg)
			}
			remoteMsg, remoteErr := call.call(t, panes, routingHost, absentPane, remote)
			if queued := inboxQueued(before, rig.inboxKinds(t, routingHost)); !maps.Equal(queued, map[string]int{
				call.kind: 1,
			}) {
				t.Fatalf("%s on %s queued %v in the inbox, want one %s item", call.name, routingHost, queued, call.kind)
			}
			requireSameAnswer(t, call.name+" on "+routingHost, localMsg, localErr, remoteMsg, remoteErr)
			if dials := rig.dials.Load(); dials != 0 {
				t.Fatalf("the fake agent of %s was dialed %d times, want none", routingHost, dials)
			}
		})
	}
}

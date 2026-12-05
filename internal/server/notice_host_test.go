package server_test

import (
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
)

// TestNoticeHostRemoteReads checks that a MarkSeen, a Screen and a Conversation of the pane %3 on host b leave the
// controller's own %3 at its seen time, so the notice that reads that pane is not moved. Each call answers.
func TestNoticeHostRemoteReads(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := newTmuxServer(t)
	b := newTmuxServer(t)
	aPane, _ := startRoutingPane(t, a, routingController)
	bPane, _ := startRoutingPane(t, b, routingHost)
	setRoutedOptions(t, a, aPane, map[string]string{protocol.OptionSeen: routedSeenBefore})
	setRoutedOptions(t, b, bPane, liveOptions(writeNewestTranscript(t, routedPrompt("b newer prompt"))))

	rig := newPaneWorkRig(t)
	rig.startHost(t, b)
	rig.awaitHost(t)
	client := routingClient(t, a, server.Config{Hosts: []string{routingHost}, Fleet: rig.fleet})

	readUpTo := int64(routedSeen)
	if _, err := client.MarkSeen(ctx, connect.NewRequest(&orreryv1.MarkSeenRequest{
		Pane: routingPane, ReadUpTo: &readUpTo, Host: routingHost,
	})); err != nil {
		t.Fatalf("MarkSeen of %s on %s: %v", routingPane, routingHost, err)
	}
	if _, err := client.Screen(ctx, connect.NewRequest(&orreryv1.ScreenRequest{
		Pane: routingPane, Host: routingHost,
	})); err != nil {
		t.Fatalf("Screen of %s on %s: %v", routingPane, routingHost, err)
	}
	if _, err := client.Conversation(ctx, connect.NewRequest(&orreryv1.ConversationRequest{
		Pane: routingPane, Host: routingHost,
	})); err != nil {
		t.Fatalf("Conversation of %s on %s: %v", routingPane, routingHost, err)
	}

	if got := routedOption(t, a, aPane, protocol.OptionSeen); got != routedSeenBefore {
		t.Fatalf("seen of %s on %s = %q, want %q unchanged", aPane, routingController, got, routedSeenBefore)
	}
}

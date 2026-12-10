package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestServePaneSendsReadsTheStore checks that the Fleet service serve runs answers PaneSends from the store serve opens:
// a send recorded in the store at store.Path comes back to a host that asks for its pane over the session socket. Both
// ends of the echo marking are faked elsewhere, so this is the test of serve's own wiring of the sends reader. The
// session socket names its caller the controller's own host, whatever Orrery-Host the call sends, so the controller is
// given the name of the host the send is recorded under.
func TestServePaneSendsReadsTheStore(t *testing.T) {
	const sendsHost = "synthetic-controller"
	t.Parallel()
	getenv := cutoverEnv(t, t.TempDir())
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store.Path: %v", err)
	}
	sentAt := time.Unix(1_796_000_000, 0)
	seeded := openPaneStore(t, path)
	if err := seeded.RecordPaneSend(t.Context(), sendsHost, "%4", "hello", "orrery web", sentAt); err != nil {
		t.Fatalf("RecordPaneSend: %v", err)
	}
	socket := cutoverServeEnv(t, getenv, sendsHost)

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", protocol.SessionSocketPath(socket))
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	client := fleetv1connect.NewFleetClient(&http.Client{Transport: transport}, "http://fleet.invalid")
	req := connect.NewRequest(&fleetv1.PaneSendsRequest{
		Pane: "%4", From: sentAt.Unix() - 1, To: sentAt.Unix() + 1,
	})
	resp, err := client.PaneSends(t.Context(), req)
	if err != nil {
		t.Fatalf("PaneSends: %v", err)
	}
	sends := resp.Msg.GetSends()
	if len(sends) != 1 || sends[0].GetText() != "hello" || sends[0].GetClient() != "orrery web" ||
		sends[0].GetAt() != sentAt.Unix() {
		t.Fatalf("PaneSends = %v, want the one recorded send of %%4", sends)
	}
}

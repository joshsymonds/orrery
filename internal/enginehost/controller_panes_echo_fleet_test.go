package enginehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// echoSend is one send that fakeEchoSends holds: the host and the pane it was sent to, and the send.
type echoSend struct {
	host, pane string
	send       store.PaneSend
}

// fakeEchoSends is the sends reader of the PaneSends tests. It answers each read with the sends it holds to the host
// and pane the read names, whose time is in the read's range, in the order it holds them. It refuses every read with
// err when err is set.
type fakeEchoSends struct {
	sends []echoSend
	err   error
}

// PaneSends answers the sends it holds to pane of host whose time is in [from, to].
func (f fakeEchoSends) PaneSends(_ context.Context, host, pane string, from, to int64) ([]store.PaneSend, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []store.PaneSend
	for _, held := range f.sends {
		if held.host == host && held.pane == pane && held.send.At >= from && held.send.At <= to {
			out = append(out, held.send)
		}
	}
	return out, nil
}

// TestControllerPanesThroughNodeEchoFleetAnswersCallersHost reads the sends to %1 through PaneSends. The store holds
// sends to %1 under two hosts, and a call carrying Orrery-Host names one of them, so it gets only that host's sends in
// the range, oldest first.
func TestControllerPanesThroughNodeEchoFleetAnswersCallersHost(t *testing.T) {
	t.Parallel()
	client := fleetClient(t, &Fleet{Sends: fakeEchoSends{sends: []echoSend{
		{host: "a", pane: "%1", send: store.PaneSend{Text: "before", Client: "phone", At: 40}},
		{host: "a", pane: "%1", send: store.PaneSend{Text: "hello", Client: "phone", At: 100}},
		{host: "b", pane: "%1", send: store.PaneSend{Text: "hello", Client: "web", At: 110}},
		{host: "a", pane: "%1", send: store.PaneSend{Text: "later", Client: "phone", At: 300}},
		{host: "a", pane: "%2", send: store.PaneSend{Text: "other pane", Client: "phone", At: 120}},
	}}})
	cases := []struct {
		host string
		want *fleetv1.PaneSendsResponse
	}{
		{host: "a", want: &fleetv1.PaneSendsResponse{Sends: []*fleetv1.PaneSend{
			{Text: "hello", Client: "phone", At: 100},
		}}},
		{host: "b", want: &fleetv1.PaneSendsResponse{Sends: []*fleetv1.PaneSend{
			{Text: "hello", Client: "web", At: 110},
		}}},
	}
	for _, c := range cases {
		req := connect.NewRequest(&fleetv1.PaneSendsRequest{Pane: "%1", From: 50, To: 200})
		req.Header().Set(protocol.HeaderHost, c.host)
		resp, err := client.PaneSends(t.Context(), req)
		if err != nil {
			t.Fatalf("PaneSends of host %s: %v", c.host, err)
		}
		if !proto.Equal(resp.Msg, c.want) {
			t.Errorf("PaneSends of host %s = %v, want %v", c.host, resp.Msg, c.want)
		}
	}
}

// TestControllerPanesThroughNodeEchoFleetRefusals refuses a PaneSends call that names no host as invalid argument, and
// refuses one with no sends reader, or with a store that cannot be read, as unavailable.
func TestControllerPanesThroughNodeEchoFleetRefusals(t *testing.T) {
	t.Parallel()
	t.Run("no host invalid argument", func(t *testing.T) {
		t.Parallel()
		client := fleetClient(t, &Fleet{Sends: fakeEchoSends{}})
		req := connect.NewRequest(&fleetv1.PaneSendsRequest{Pane: "%1", From: 0, To: 1})
		_, err := client.PaneSends(t.Context(), req)
		wantConnectError(t, err, connect.CodeInvalidArgument, "the Orrery-Host header names no host")
	})
	t.Run("nil sends unavailable", func(t *testing.T) {
		t.Parallel()
		client := fleetClient(t, &Fleet{})
		req := connect.NewRequest(&fleetv1.PaneSendsRequest{Pane: "%1", From: 0, To: 1})
		req.Header().Set(protocol.HeaderHost, "a")
		_, err := client.PaneSends(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "pane sends unavailable")
	})
	t.Run("unreadable store unavailable", func(t *testing.T) {
		t.Parallel()
		sends := fakeEchoSends{err: fmt.Errorf("%w: database busy", store.ErrUnavailable)}
		client := fleetClient(t, &Fleet{Sends: sends})
		req := connect.NewRequest(&fleetv1.PaneSendsRequest{Pane: "%1", From: 0, To: 1})
		req.Header().Set(protocol.HeaderHost, "a")
		_, err := client.PaneSends(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "store unavailable: database busy")
	})
	t.Run("store read failure unavailable and logged", func(t *testing.T) {
		t.Parallel()
		var logged bytes.Buffer
		sends := fakeEchoSends{err: errors.New("begin store read: file is not a database")}
		client := fleetClient(t, &Fleet{Sends: sends, Logger: slog.New(slog.NewTextHandler(&logged, nil))})
		req := connect.NewRequest(&fleetv1.PaneSendsRequest{Pane: "%1", From: 0, To: 1})
		req.Header().Set(protocol.HeaderHost, "a")
		_, err := client.PaneSends(t.Context(), req)
		wantConnectError(t, err, connect.CodeUnavailable, "begin store read: file is not a database")
		if line := logged.String(); !strings.Contains(line, "level=ERROR") ||
			!strings.Contains(line, "file is not a database") || !strings.Contains(line, "host=a") {
			t.Errorf("log = %q, want an error line naming the host and the cause", line)
		}
	})
}

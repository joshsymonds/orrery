package server_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// sendClient is the client header the SendText requests of these tests carry.
const sendClient = "orrery-android"

// sendLog is the order in which a send test's record and forward calls happen. Each call appends one entry.
type sendLog struct {
	mu      sync.Mutex
	entries []string
}

// add appends entry to the log.
func (l *sendLog) add(entry string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, entry)
}

// all returns the entries in the order they were added.
func (l *sendLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

// fakePaneSends is a PaneSends client that keeps each request it is sent, calls mark on each Record, and answers err.
type fakePaneSends struct {
	mark func()
	err  error
	mu   sync.Mutex
	reqs []*enginev1.PaneSendsRecordRequest
}

// Record keeps the request, marks the call, and answers the fake's err.
func (f *fakePaneSends) Record(
	_ context.Context,
	req *connect.Request[enginev1.PaneSendsRecordRequest],
) (*connect.Response[enginev1.PaneSendsRecordResponse], error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req.Msg)
	f.mu.Unlock()
	f.mark()
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&enginev1.PaneSendsRecordResponse{}), nil
}

// recorded returns the requests the fake has been sent, in the order they arrived.
func (f *fakePaneSends) recorded() []*enginev1.PaneSendsRecordRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

// sendHosts is the Hosts service of the send tests. Its Send logs each forward of a SendText Work to log, as the host
// and the pane it names, and it answers each send queued.
type sendHosts struct {
	fleetv1connect.UnimplementedHostsHandler
	log *sendLog
}

// Send logs the forward of the SendText Work req carries to the host req names.
func (h *sendHosts) Send(
	_ context.Context,
	req *connect.Request[fleetv1.HostsSendRequest],
) (*connect.Response[fleetv1.HostsSendResponse], error) {
	h.log.add("forward " + req.Msg.GetHost() + " " + req.Msg.GetWork().GetSendText().GetPane())
	return connect.NewResponse(&fleetv1.HostsSendResponse{}), nil
}

// clientHeader is a RoundTripper that sets the client header of each request to sendClient. It runs under
// headerTransport, which sets the header to its own value first.
type clientHeader struct {
	base http.RoundTripper
}

// RoundTrip sends a copy of req with the client header set to sendClient.
func (h clientHeader) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(server.HeaderClient, sendClient)
	return h.base.RoundTrip(clone)
}

// sendClientPanes returns a Panes client, served by handler, whose requests carry allowedLogin and the sendClient
// header.
func sendClientPanes(t *testing.T, handler http.Handler) orreryv1connect.PanesClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{
		Transport: headerTransport{base: clientHeader{base: http.DefaultTransport}, login: allowedLogin},
	}
	return orreryv1connect.NewPanesClient(httpClient, srv.URL)
}

// sendTextHandler builds the guarded handler of the controller, which routes each send to routingHost through fleet,
// with paneSends as its PaneSends client and errs as the writer its failed records go to.
func sendTextHandler(
	t *testing.T, fleet fleetv1connect.HostsClient, paneSends enginev1connect.PaneSendsClient, errs io.Writer,
) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:       []string{allowedLogin},
		Tmux:         newTmuxClient(t),
		Push:         newPushStore(t),
		HostName:     routingController,
		Hosts:        []string{routingHost},
		Fleet:        fleet,
		PaneSends:    paneSends,
		PaneSendErrs: errs,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// TestPromptClientSendTextRecordsBeforeTyping checks that a SendText from orrery-android records its pane, text and
// client through the PaneSends client before the send is forwarded to the pane's host, and that the record logs
// nothing.
func TestPromptClientSendTextRecordsBeforeTyping(t *testing.T) {
	log := &sendLog{}
	errs := filepath.Join(t.TempDir(), "stderr")
	capture, err := os.Create(errs)
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() {
		if err := capture.Close(); err != nil {
			t.Errorf("close stderr capture: %v", err)
		}
	})
	fake := &fakePaneSends{mark: func() { log.add("record") }}
	fleet := hostsFleet(t, &sendHosts{log: log})
	panes := sendClientPanes(t, sendTextHandler(t, fleet, fake, capture))
	const pane = "%3"

	_, err = panes.SendText(t.Context(), connect.NewRequest(&orreryv1.SendTextRequest{
		Pane: pane, Text: synthText, Host: routingHost,
	}))
	if err != nil {
		t.Fatalf("Panes.SendText: %v", err)
	}

	got := fake.recorded()
	if len(got) != 1 {
		t.Fatalf("PaneSends saw %d records, want 1", len(got))
	}
	if got[0].GetPane() != pane || got[0].GetText() != synthText || got[0].GetClient() != sendClient {
		t.Fatalf("record = pane %q text %q client %q, want pane %q text %q client %q",
			got[0].GetPane(), got[0].GetText(), got[0].GetClient(), pane, synthText, sendClient)
	}
	if want := []string{"record", "forward " + routingHost + " " + pane}; !slices.Equal(log.all(), want) {
		t.Fatalf("calls = %q, want the record before the forward %q", log.all(), want)
	}
	logged, err := os.ReadFile(errs)
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	if len(logged) != 0 {
		t.Fatalf("a successful record wrote %q to stderr, want nothing", logged)
	}
}

// TestPromptClientSendTextSendsWhenRecordFails checks that a SendText still forwards its text when the PaneSends client
// fails, answers the SendText as before, and writes the failure to the stderr writer as one line.
func TestPromptClientSendTextSendsWhenRecordFails(t *testing.T) {
	t.Parallel()
	log := &sendLog{}
	errs := filepath.Join(t.TempDir(), "stderr")
	capture, err := os.Create(errs)
	if err != nil {
		t.Fatalf("create stderr capture: %v", err)
	}
	t.Cleanup(func() {
		if err := capture.Close(); err != nil {
			t.Errorf("close stderr capture: %v", err)
		}
	})
	fake := &fakePaneSends{
		mark: func() {},
		err:  connect.NewError(connect.CodeUnavailable, errors.New("orreryd is down")),
	}
	fleet := hostsFleet(t, &sendHosts{log: log})
	panes := sendClientPanes(t, sendTextHandler(t, fleet, fake, capture))
	const pane = "%3"

	if _, err = panes.SendText(t.Context(), connect.NewRequest(&orreryv1.SendTextRequest{
		Pane: pane, Text: synthText, Host: routingHost,
	})); err != nil {
		t.Fatalf("Panes.SendText after a failed record: %v", err)
	}
	if want := []string{"forward " + routingHost + " " + pane}; !slices.Equal(log.all(), want) {
		t.Fatalf("calls = %q, want the send forwarded %q", log.all(), want)
	}
	if got := fake.recorded(); len(got) != 1 {
		t.Fatalf("PaneSends saw %d records, want 1", len(got))
	}
	logged, err := os.ReadFile(errs)
	if err != nil {
		t.Fatalf("read stderr capture: %v", err)
	}
	const prefix = "orrery serve: record pane send: "
	if !strings.HasPrefix(string(logged), prefix) || !strings.HasSuffix(string(logged), "\n") ||
		!strings.Contains(string(logged), "orreryd is down") {
		t.Fatalf("stderr = %q, want one line starting %q that names the failure", logged, prefix)
	}
}

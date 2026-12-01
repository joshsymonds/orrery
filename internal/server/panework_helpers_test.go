package server_test

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// paneWorkHeard returns the time the controller last heard routingHost's heartbeat at, which the pane work tests' keeper
// dates each report and each inbox item at.
func paneWorkHeard() time.Time {
	return time.Unix(1794300000, 0)
}

// paneWorkRig is the controller side of the pane work tests. It is a real fleetctl.Keeper over a new store in a
// temporary directory, served through enginehost's Hosts and Fleet handlers on a test server. fleet is the Hosts client
// that a controller's Config.Fleet is set to. agent is the fake agent of routingHost that a controller's Config.Hosts
// holds: a node.Client whose address is a listener that counts each connection it accepts, in dials. A call that reached
// the agent would dial it, so a test that counts zero dials has sent no call to the agent.
type paneWorkRig struct {
	fleet  fleetv1connect.HostsClient
	url    string
	path   string
	keeper *fleetctl.Keeper
	agent  *node.Client
	dials  *atomic.Int64
	// armed receives a signal each time the keeper arms a timer, which a call does only when it waits on a host.
	armed chan struct{}
}

// newPaneWorkRig returns a paneWorkRig whose keeper never fires a timer. No host loop runs for routingHost until
// startHost, so until then the host holds no Take.
func newPaneWorkRig(t *testing.T) *paneWorkRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	})
	armed := make(chan struct{}, 1)
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    paneWorkHeard,
		Logger: slog.New(slog.DiscardHandler),
		After: func(time.Duration) <-chan time.Time {
			select {
			case armed <- struct{}{}:
			default:
			}
			return make(chan time.Time)
		},
	})
	srv := httptest.NewServer(enginehost.NewHandler(enginehost.ServeConfig{
		Fleet: &enginehost.Fleet{Keeper: keeper, Work: keeper},
	}))
	t.Cleanup(srv.Close)
	agent, dials := dialCountingAgent(t)
	return &paneWorkRig{
		fleet:  fleetv1connect.NewHostsClient(srv.Client(), srv.URL),
		url:    srv.URL,
		path:   path,
		keeper: keeper,
		agent:  agent,
		dials:  dials,
		armed:  armed,
	}
}

// startHost runs the host loop of routingHost until the test ends: fleetagent.Take for routingHost, with its Panes
// over the tmux server tmux, as the agent of a host serves its panes. Each Work the rig queues for the host is carried
// out there, and its Result is reported back to the rig.
func (r *paneWorkRig) startHost(t *testing.T, tmux *tmuxctl.Client) {
	t.Helper()
	_, handler := server.HostPanesHandler(server.HostPanesConfig{Tmux: tmux, Host: routingHost, NewTimer: neverTimer})
	cfg := fleetagent.Config{
		Host: routingHost,
		Fleet: fleetv1connect.NewFleetClient(
			&http.Client{Transport: hostTransport{base: http.DefaultTransport, host: routingHost}}, r.url,
		),
		Panes:    routingPanes{handler: handler},
		Folders:  func() ([]string, []string) { return nil, nil },
		StateDir: t.TempDir(),
		Clock:    quietClock{},
		Logger:   slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- fleetagent.Take(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("take of %s: %v", routingHost, err)
		}
	})
}

// awaitHost waits until the open Take of routingHost takes the rig's calls: until a call of the host is no longer
// refused as unavailable. A call refused that way queues nothing, so the probe leaves an item in the rig's inbox only
// once the host takes it. A test takes its counts of the inbox after awaitHost returns.
func (r *paneWorkRig) awaitHost(t *testing.T) {
	t.Helper()
	probe := &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &orreryv1.ScreenRequest{Pane: routingPane}}}
	waittest.Until(t, nil, "host "+routingHost+" takes its work", func() bool {
		_, err := r.fleet.Call(t.Context(), connect.NewRequest(&fleetv1.HostsCallRequest{
			Host: routingHost, Work: probe,
		}))
		if connect.CodeOf(err) == connect.CodeUnavailable {
			return false
		}
		if err != nil {
			t.Fatalf("probe of host %s: %v", routingHost, err)
		}
		return true
	})
}

// reportHeard stores a heartbeat from routingHost, which the controller hears at paneWorkHeard.
func (r *paneWorkRig) reportHeard(t *testing.T) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: &fleetv1.Heartbeat{}}}
	if err := r.keeper.Report(t.Context(), routingHost, req); err != nil {
		t.Fatalf("Report of the heartbeat of %s: %v", routingHost, err)
	}
}

// inboxKinds returns how many items of each kind host has queued in the rig's inbox, settled or not. A kind with none is
// absent. It reads the store's file, since the store offers no count of settled items.
func (r *paneWorkRig) inboxKinds(t *testing.T, host string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite3", r.path)
	if err != nil {
		t.Fatalf("open store for the inbox: %v", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close store for the inbox: %v", closeErr)
		}
	}()
	rows, err := db.QueryContext(
		t.Context(), "SELECT kind, COUNT(*) FROM host_inbox WHERE host = ? GROUP BY kind", host,
	)
	if err != nil {
		t.Fatalf("count the inbox of %s: %v", host, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			t.Errorf("close the inbox rows: %v", closeErr)
		}
	}()
	counts := make(map[string]int)
	for rows.Next() {
		var kind string
		var n int
		if err = rows.Scan(&kind, &n); err != nil {
			t.Fatalf("read the inbox of %s: %v", host, err)
		}
		counts[kind] = n
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read the inbox of %s: %v", host, err)
	}
	return counts
}

// inboxQueued returns the items each kind gained between the inbox counts before and after, and a kind that gained none is
// absent.
func inboxQueued(before, after map[string]int) map[string]int {
	gained := make(map[string]int)
	for kind, n := range after {
		if d := n - before[kind]; d != 0 {
			gained[kind] = d
		}
	}
	return gained
}

// dialCountingAgent serves a listener that counts and closes each connection it accepts, and returns the node.Client of
// routingHost that dials it, with the count of the connections it accepted. The listener is closed at the test's end.
func dialCountingAgent(t *testing.T) (*node.Client, *atomic.Int64) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dials := &atomic.Int64{}
	served := make(chan struct{})
	go func() {
		defer close(served)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			dials.Add(1)
			if closeErr := conn.Close(); closeErr != nil {
				t.Errorf("close a dialed connection: %v", closeErr)
			}
		}
	}()
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close the fake agent: %v", closeErr)
		}
		<-served
	})
	agent := node.NewClient(node.ClientConfig{
		Name:    routingHost,
		Address: ln.Addr().String(),
		Dial:    (&net.Dialer{}).DialContext,
		Clock:   quietClock{},
		Secret:  routingSecret,
	})
	return agent, dials
}

// hostTransport is the http.RoundTripper of a host loop's client. It sets Orrery-Host to host on each request, as the
// relay sets it for the calls of a host.
type hostTransport struct {
	base http.RoundTripper
	host string
}

// RoundTrip sends a copy of req with Orrery-Host set to the host.
func (h hostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(protocol.HeaderHost, h.host)
	return h.base.RoundTrip(clone)
}

// answerAtOnce runs call and returns its answer. It fails the test when the call waits on a timer instead, since a call
// that waits arms the rig's keeper first, and the arming is seen before the call can answer. Any arming from before the
// call is cleared first.
func answerAtOnce[T any](t *testing.T, armed <-chan struct{}, what string, call func() (T, error)) (T, error) {
	t.Helper()
	select {
	case <-armed:
	default:
	}
	type answer struct {
		value T
		err   error
	}
	done := make(chan answer, 1)
	go func() {
		value, err := call()
		done <- answer{value: value, err: err}
	}()
	select {
	case got := <-done:
		return got.value, got.err
	case <-armed:
		t.Fatalf("%s waits on a timer, want an answer at once", what)
	}
	var zero T
	return zero, nil
}

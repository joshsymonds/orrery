package server_test

import (
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// unreachableLoad and unreachableMemory are the load and memory host b last reported before it went silent.
const (
	unreachableLoad   = 88.5
	unreachableMemory = 17.25
)

// unreachableHeartbeat is the heartbeat host b last reported: its two panes, whose tmux pane ids differ from the
// controller's, so a listed pane of b is never mistaken for one of the controller's.
func unreachableHeartbeat() *fleetv1.Heartbeat {
	return &fleetv1.Heartbeat{
		Panes: []*fleetv1.HostPane{
			{Server: "-L b", Pane: &orreryv1.Pane{
				Id: "%7", OrreryId: "b-1", State: "waiting", Changed: 1700000100, Seen: 1700000200,
				Question: "b question", Summary: "b summary", Label: "b label", Context: "b context", Tool: "b tool",
				ClaudeSession: "b-claude-session",
			}},
			{Server: "-L b", Pane: &orreryv1.Pane{Id: "%8", OrreryId: "b-2", State: "idle"}},
		},
		LoadPercent:   unreachableLoad,
		MemoryPercent: unreachableMemory,
	}
}

// unreachablePanes returns the Panes that unreachableHeartbeat lists as: each pane as host b reported it, naming b, and
// unreachable, since b was last heard 61 s before the controller's clock.
func unreachablePanes() []*orreryv1.Pane {
	return []*orreryv1.Pane{
		{
			Id: "%7", Host: routingHost, OrreryId: "b-1", State: "waiting", Summary: "b summary", Label: "b label",
			Changed: 1700000100, Seen: 1700000200, Question: "b question", Context: "b context", Tool: "b tool",
			ClaudeSession: "b-claude-session", Unreachable: true,
		},
		{Id: "%8", Host: routingHost, OrreryId: "b-2", State: "idle", Unreachable: true},
	}
}

// unreachableEntry returns the entry Host.Status gives host b: unreachable, heard at reportStaleUnix, with the percents
// b last reported.
func unreachableEntry() *orreryv1.HostEntry {
	return &orreryv1.HostEntry{
		Name: routingHost, LoadPercent: unreachableLoad, MemoryPercent: unreachableMemory, Heard: reportStaleUnix,
	}
}

// seedUnreachableStore writes a store at a temporary path with host b's report, heard 61 s before the controller's
// clock, and returns the path.
func seedUnreachableStore(t *testing.T) string {
	t.Helper()
	return seedReports(t, storedReport{
		host: routingHost, heard: time.Unix(reportStaleUnix, 0), heartbeat: unreachableHeartbeat(),
	})
}

// startHungAddress listens on a loopback address, accepts each connection to it and holds it open without answering,
// until the test ends. It returns the address.
func startHungAddress(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	held := make(chan []net.Conn, 1)
	go func() {
		var conns []net.Conn
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				held <- conns
				return
			}
			conns = append(conns, conn)
		}
	}()
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Errorf("close the listener: %v", closeErr)
		}
		for _, conn := range <-held {
			if closeErr := conn.Close(); closeErr != nil {
				t.Errorf("close a held connection: %v", closeErr)
			}
		}
	})
	return ln.Addr().String()
}

// unreachableHandler serves a controller over the tmux server tmux, whose hosts are clients, whose store is at
// storePath, and whose clock is reportNow, and returns its handler.
func unreachableHandler(t *testing.T, tmux *tmuxctl.Client, storePath string, clients []*node.Client) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:     []string{allowedLogin},
		HostName:   routingController,
		Tmux:       tmux,
		Push:       newPushStore(t),
		HostStatus: hoststatus.New(writeHostStatusScript(t, "[]", 0), statusNow, time.Minute),
		LocalLoad: func() (node.Load, error) {
			return node.Load{LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory}, nil
		},
		Sessions: store.NewReader(storePath),
		Hosts:    clients,
		NewTimer: neverTimer,
		Now:      reportNow,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// listResult is the answer of one Panes.List call: its panes, or the error it answered with.
type listResult struct {
	panes []*orreryv1.Pane
	err   error
}

// startList calls Panes.List through handler on a goroutine, and returns the channel its answer arrives on. The call
// runs apart from the test, so the test can move the clock while the call waits on it.
func startList(t *testing.T, handler http.Handler) <-chan listResult {
	t.Helper()
	panes := panesClient(t, handler)
	done := make(chan listResult, 1)
	go func() {
		got, err := panes.List(t.Context(), connect.NewRequest(&orreryv1.PanesListRequest{}))
		if err != nil {
			done <- listResult{err: err}
			return
		}
		done <- listResult{panes: got.Msg.GetPanes()}
	}()
	return done
}

// startSendText calls Panes.SendText of routingPane on routingHost through handler on a goroutine, and returns the
// channel its error arrives on.
func startSendText(t *testing.T, handler http.Handler) <-chan error {
	t.Helper()
	panes := panesClient(t, handler)
	done := make(chan error, 1)
	go func() {
		_, err := panes.SendText(t.Context(), connect.NewRequest(&orreryv1.SendTextRequest{
			Pane: routingPane, Text: routedText, Host: routingHost,
		}))
		done <- err
	}()
	return done
}

// awaitBound waits until the clock has armed a timer of the client bound, so a call waiting on the clock is waiting on
// its bound. A timer of another duration, such as a refused dial's retry, is read past.
func awaitBound(clock *statusClock) {
	for d := range clock.armed {
		if d == node.DefaultBound {
			return
		}
	}
}

// requireListedPanes requires listed to hold the controller's panes, each naming the controller and reachable, with
// aPane among them, and then exactly wantRemote, in order, as the panes of the other hosts.
func requireListedPanes(t *testing.T, listed []*orreryv1.Pane, aPane string, wantRemote []*orreryv1.Pane) {
	t.Helper()
	own := make([]*orreryv1.Pane, 0, len(listed))
	remote := make([]*orreryv1.Pane, 0, len(listed))
	for _, pane := range listed {
		if pane.GetHost() == routingController {
			own = append(own, pane)
		} else {
			remote = append(remote, pane)
		}
	}
	if !slices.ContainsFunc(own, func(pane *orreryv1.Pane) bool { return pane.GetId() == aPane }) {
		t.Fatalf("Panes.List lists no pane %s of %s among %v", aPane, routingController, own)
	}
	for _, pane := range own {
		if pane.GetUnreachable() {
			t.Fatalf("Panes.List marks %v of %s unreachable", pane, routingController)
		}
	}
	if len(remote) != len(wantRemote) {
		t.Fatalf("Panes.List lists the panes of other hosts %v, want %v", remote, wantRemote)
	}
	for index := range wantRemote {
		if !proto.Equal(wantRemote[index], remote[index]) {
			t.Errorf("pane %d of the other hosts = %v, want %v", index, remote[index], wantRemote[index])
		}
	}
}

// requireUnreachableAnswers runs a controller whose host b is at addr and whose store is at storePath. Panes.List and
// Host.Status answer at once from b's stored report, and neither waits on b: the clock is never moved for them, and a
// timer armed for b fails the test. b's panes list as wantRemote says, and b's entry is wantHost. A SendText of a b
// pane still goes to b, so it fails unavailable once the clock passes b's bound.
func requireUnreachableAnswers(
	t *testing.T, addr, storePath string, wantRemote []*orreryv1.Pane, wantHost *orreryv1.HostEntry,
) {
	t.Helper()
	tmux := newTmuxServer(t)
	aPane, _ := startRoutingPane(t, tmux, routingController)
	file := loadHostsFile(t, routingController, []hosts.Host{{Name: routingHost, Address: addr}})
	clock := newStatusClock()
	handler := unreachableHandler(t, tmux, storePath, statusClients(file, func(string) holder.Clock { return clock }))

	listed := startList(t, handler)
	select {
	case got := <-listed:
		if got.err != nil {
			t.Fatalf("Panes.List: %v", got.err)
		}
		requireListedPanes(t, got.panes, aPane, wantRemote)
	case <-clock.armed:
		t.Fatalf("Panes.List waits on host %s", routingHost)
	}

	status := startStatus(t, handler)
	select {
	case answer := <-status:
		if answer.err != nil {
			t.Fatalf("Host.Status: %v", answer.err)
		}
		requireHostEntries(t, []*orreryv1.HostEntry{
			{Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Reachable: true},
			wantHost,
		}, answer.entries)
	case <-clock.armed:
		t.Fatalf("Host.Status waits on host %s", routingHost)
	}

	sent := startSendText(t, handler)
	awaitBound(clock)
	clock.Advance(node.DefaultBound)
	requireRoutedError(t, "SendText to "+routingPane+" on "+routingHost, <-sent, connect.CodeUnavailable,
		"host unreachable")
}

// TestUnreachablePanesRefused answers over a controller whose host b refuses connections, with b's report stored 61 s
// before the controller's clock. Panes.List and Host.Status answer at once for the controller and b: b's panes list
// from its stored report as unreachable, and b reads offline with the percents it last reported. A SendText for a b
// pane fails unavailable once the clock passes b's bound.
func TestUnreachablePanesRefused(t *testing.T) {
	t.Parallel()
	requireUnreachableAnswers(t, refusedAddress(t), seedUnreachableStore(t), unreachablePanes(), unreachableEntry())
}

// TestUnreachablePanesHung answers over a controller whose host b accepts connections and never answers, with b's
// report stored as TestUnreachablePanesRefused stores it. The answers are those of TestUnreachablePanesRefused.
func TestUnreachablePanesHung(t *testing.T) {
	t.Parallel()
	requireUnreachableAnswers(t, startHungAddress(t), seedUnreachableStore(t), unreachablePanes(), unreachableEntry())
}

// TestUnreachablePanesUnreadableStore answers over a controller whose host b refuses connections and whose store cannot
// be read. b lists no panes and reads never heard, and the controller's panes and Host.Status still answer.
func TestUnreachablePanesUnreadableStore(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing.db")
	requireUnreachableAnswers(t, refusedAddress(t), missing, nil, &orreryv1.HostEntry{Name: routingHost})
}

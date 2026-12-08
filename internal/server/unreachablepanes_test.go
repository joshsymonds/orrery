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
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// unreachableLoad and unreachableMemory are the load and memory host b last reported before it went silent.
const (
	unreachableLoad   = 88.5
	unreachableMemory = 17.25
)

// unreachableTitle is the title the unreachable tests rename a b pane to, which is queued in b's inbox.
const unreachableTitle = "unreachable title"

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

// storedControllerEntry returns the entry Host.Status gives the controller when its stored report is
// controllerReport(): reachable, heard at reportUnix, with the percents its health reported.
func storedControllerEntry() *orreryv1.HostEntry {
	return &orreryv1.HostEntry{
		Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
		Reachable: true,
	}
}

// seedUnreachableStore writes a store at a temporary path with the controller's report and host b's report, heard 61 s
// before the controller's clock, and returns the path.
func seedUnreachableStore(t *testing.T) string {
	t.Helper()
	return seedReports(t, controllerReport(), storedReport{
		host: routingHost, heard: time.Unix(reportStaleUnix, 0), heartbeat: unreachableHeartbeat(),
		load: unreachableLoad, memory: unreachableMemory,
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

// unreachableHandler serves a controller over the tmux server tmux, whose hosts.toml hosts are named by names, whose
// Hosts client is fleet, whose store is at storePath, and whose clock is reportNow, and returns its handler.
func unreachableHandler(
	t *testing.T, tmux *tmuxctl.Client, storePath string, names []string, fleet fleetv1connect.HostsClient,
) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		HostName: routingController,
		Tmux:     tmux,
		Push:     newPushStore(t),
		Sessions: store.NewReader(storePath),
		Hosts:    names,
		Fleet:    fleet,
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
// timer armed for b fails the test. b's panes list as wantRemote says, the controller's entry is wantController, and
// b's entry is wantHost. A Rename of a b pane is queued in b's inbox, since no host loop runs for b, and answers
// queued at once without waiting on b.
func requireUnreachableAnswers(
	t *testing.T, addr, storePath string, wantRemote []*orreryv1.Pane,
	wantController, wantHost *orreryv1.HostEntry,
) {
	t.Helper()
	tmux := newTmuxServer(t)
	aPane, _ := startRoutingPane(t, tmux, routingController)
	// The controller's node reports its own panes, as it lists them over its tmux, so the store holds them as its report.
	saveReport(t, openEventStore(t, storePath), storedReport{
		host:      routingController,
		heard:     time.Unix(reportUnix, 0),
		heartbeat: heartbeatWithPanes(hostPanesList(t, tmux)...),
	})
	file := loadHostsFile(t, routingController, []hosts.Host{{Name: routingHost, Address: addr}})
	clock := newStatusClock()
	rig := newPaneWorkRig(t)
	handler := unreachableHandler(t, tmux, storePath, statusHostNames(file), rig.fleet)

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
		requireHostEntries(t, []*orreryv1.HostEntry{wantController, wantHost}, answer.entries)
	case <-clock.armed:
		t.Fatalf("Host.Status waits on host %s", routingHost)
	}

	panes := panesClient(t, handler)
	queued, err := answerAtOnce(t, rig.armed, "Rename of "+routingPane+" on "+routingHost,
		func() (bool, error) {
			resp, renameErr := panes.Rename(t.Context(), connect.NewRequest(&orreryv1.PanesRenameRequest{
				Pane: routingPane, Title: unreachableTitle, Host: routingHost,
			}))
			if renameErr != nil {
				return false, renameErr
			}
			return resp.Msg.GetQueued(), nil
		})
	if err != nil {
		t.Fatalf("Rename of %s on %s: %v", routingPane, routingHost, err)
	}
	if !queued {
		t.Fatalf("Rename of %s on %s answered queued false, want queued true", routingPane, routingHost)
	}
}

// TestUnreachablePanesRefused answers over a controller whose host b refuses connections, with b's report stored 61 s
// before the controller's clock. Panes.List and Host.Status answer at once for the controller and b: b's panes list
// from its stored report as unreachable, and b reads offline with the percents it last reported. A Rename of a b pane
// answers queued at once.
func TestUnreachablePanesRefused(t *testing.T) {
	t.Parallel()
	requireUnreachableAnswers(
		t, refusedAddress(t), seedUnreachableStore(t), unreachablePanes(), storedControllerEntry(), unreachableEntry(),
	)
}

// TestUnreachablePanesHung answers over a controller whose host b accepts connections and never answers, with b's
// report stored as TestUnreachablePanesRefused stores it. The answers are those of TestUnreachablePanesRefused.
func TestUnreachablePanesHung(t *testing.T) {
	t.Parallel()
	requireUnreachableAnswers(
		t,
		startHungAddress(t),
		seedUnreachableStore(t),
		unreachablePanes(),
		storedControllerEntry(),
		unreachableEntry(),
	)
}

// TestUnreachablePanesUnreadableStore answers over a controller whose host b refuses connections and whose store cannot
// be read. b lists no panes and reads never heard, with no stats and the reason that no health was received, and the
// controller's panes and Host.Status still answer.
func TestUnreachablePanesUnreadableStore(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing.db")
	requireUnreachableAnswers(t, refusedAddress(t), missing, nil,
		&orreryv1.HostEntry{Name: routingController, StatsUnread: "no health received"},
		&orreryv1.HostEntry{Name: routingHost, StatsUnread: "no health received"},
	)
}

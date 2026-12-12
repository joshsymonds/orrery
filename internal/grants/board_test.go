package grants

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
)

// boardRequest asks for one member of def for admitProject, as a capture whose holder is named name. Its epic and
// unit are named after name, and its command is the argv a run of it has.
func boardRequest(def pools.Pool, name string) Request {
	req := admitRequest(def, name)
	req.Epic = "epic " + name
	req.Ref = "unit " + name
	req.Command = []string{"orrery", "capture", name}
	return req
}

// queuedIDs returns the ids of the requests queued on b, in queue order.
func queuedIDs(b *Broker) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.waiting))
	for _, entry := range b.waiting {
		ids = append(ids, entry.id)
	}
	return ids
}

// projectsOf returns the project of each waiting request of waits, in order.
func projectsOf(waits []BoardWait) []string {
	projects := make([]string, 0, len(waits))
	for _, w := range waits {
		projects = append(projects, w.Project)
	}
	return projects
}

// requestOf returns the id of the waiting request of waits that project made, and fails the test when there is none.
func requestOf(t *testing.T, waits []BoardWait, project string) string {
	t.Helper()
	i := slices.IndexFunc(waits, func(w BoardWait) bool { return w.Project == project })
	if i < 0 {
		t.Fatalf("waiting requests %+v have none of project %s", waits, project)
	}
	return waits[i].Request
}

// positioned fails the test unless the call's first event is the queue position want.
func positioned(t *testing.T, c *call, want int) {
	t.Helper()
	if e := c.next(t); e.Position != want {
		t.Fatalf("first event = %+v, want position %d", e, want)
	}
}

// TestBrokerBoard checks the board of a host. The host has room for one request's peak, so a is granted and b waits for
// memory. The sample of the host reads 150 bytes of memory in a's scope, so a's run is shown with that memory now. The
// board lists a running with its epic, unit, kind, argv, expected cost, memory now and the time it was granted, and b
// waiting with its wait reason, the machine that reason was judged on and the time it queued, and it shows the host's last sample. A request granted on
// another host is on that host's board alone.
func TestBrokerBoard(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	state := admitState(400, 0)
	state.Scopes[scopeOf("a")] = 150
	hosts.set(testHost, state)
	timers := &retryTimers{}
	clock := newStepClock()
	b, ends := queueShownBroker(t, s, clock, hosts, timers, map[string]HostProcesses{otherHost: nil})
	fleet := awakePool(t, "fleet", 2, "m1", "m2")
	remote := onHost(awakePool(t, "remote", 1, "d1"), otherHost)
	ctx := t.Context()

	a := start(ctx, b, boardRequest(fleet, "a"))
	positioned(t, a, 1)
	granted := a.next(t).Grant
	if granted == nil {
		t.Fatalf("a got no grant")
	}
	awaitQuiet(b, ends)

	clock.advance(5)
	bCall := start(ctx, b, boardRequest(fleet, "b"))
	positioned(t, bCall, 1)
	awaitQuiet(b, ends)

	d := start(ctx, b, fromHost("d", remote, otherHost))
	positioned(t, d, 2)
	dGrant := d.next(t).Grant
	if dGrant == nil {
		t.Fatalf("d got no grant on %s", otherHost)
	}
	awaitQuiet(b, ends)

	ids := queuedIDs(b)
	if len(ids) != 1 {
		t.Fatalf("queue = %v, want only b", ids)
	}
	board := b.Board(testHost)
	wantRun := BoardRun{
		Grant: granted.ID, Epic: "epic a", Ref: "unit a", Project: admitProject, Kind: KindCapture,
		Command: []string{"orrery", "capture", "a"}, Expected: queueShownExpected(), Current: 150, CurrentSeen: true,
		Since: at(0), RepositoryHost: testHost,
	}
	if !reflect.DeepEqual(board.Running, []BoardRun{wantRun}) {
		t.Fatalf("running on %s = %+v, want only %+v", testHost, board.Running, wantRun)
	}
	wantWait := BoardWait{
		Request: ids[0], Epic: "epic b", Ref: "unit b", Project: admitProject, Kind: KindCapture,
		Command: []string{"orrery", "capture", "b"}, Expected: queueShownExpected(), Since: at(5), Reason: WaitMemory,
		ReasonOn: testHost, RepositoryHost: testHost,
	}
	if !reflect.DeepEqual(board.Waiting, []BoardWait{wantWait}) {
		t.Fatalf("waiting on %s = %+v, want only %+v", testHost, board.Waiting, wantWait)
	}
	wantHostSample(t, []HostSample{board.Sample}, HostSample{
		At: at(0), Read: true, State: state, Host: testHost,
	})

	desk := b.Board(otherHost)
	if len(desk.Running) != 1 || desk.Running[0].Grant != dGrant.ID || desk.Running[0].Project != "d" {
		t.Fatalf("running on %s = %+v, want only d's grant %s", otherHost, desk.Running, dGrant.ID)
	}
	if len(desk.Waiting) != 0 {
		t.Fatalf("waiting on %s = %+v, want none", otherHost, desk.Waiting)
	}
}

// TestWardenChoiceCarriedOutReorder checks that a warden's reorder of a host's queue is carried out. a holds the only
// member of the fleet pool, so b, x, c and d queue behind it in that order. x needs desk, whose state is never read, so
// x waits there and is on desk's board alone. Reorder puts d and c first, in that order, and keeps the rest in order. A
// reorder that names a request waiting on another host is refused whole, and moves nothing. Once a ends, the first
// request of the queue is granted, which is d.
func TestWardenChoiceCarriedOutReorder(t *testing.T) {
	s := openStore(t)
	timers := &retryTimers{}
	clock := newStepClock()
	b, ends := queueShownBroker(t, s, clock, newAdmitHosts(), timers, map[string]HostProcesses{otherHost: nil})
	fleet := awakePool(t, "fleet", 1, "m1")
	remote := onHost(awakePool(t, "remote", 1, "d1"), otherHost)
	ctx := t.Context()

	aCtx, cancelA := context.WithCancel(ctx)
	a := start(aCtx, b, request("a", fleet, 1))
	positioned(t, a, 1)
	if a.next(t).Grant == nil {
		t.Fatalf("a got no grant")
	}

	bCall := start(ctx, b, request("b", fleet, 1))
	positioned(t, bCall, 1)
	x := fromHost("x", remote, otherHost)
	x.Kind = KindCapture
	xCall := start(ctx, b, x)
	positioned(t, xCall, 2)
	cCall := start(ctx, b, request("c", fleet, 1))
	positioned(t, cCall, 3)
	dCall := start(ctx, b, request("d", fleet, 1))
	positioned(t, dCall, 4)
	awaitQuiet(b, ends)

	fleetWaits := b.Board(testHost).Waiting
	if got := projectsOf(fleetWaits); !slices.Equal(got, []string{"b", "c", "d"}) {
		t.Fatalf("waiting on %s = %v, want b, c, d in queue order", testHost, got)
	}
	bID := requestOf(t, fleetWaits, "b")
	cID := requestOf(t, fleetWaits, "c")
	dID := requestOf(t, fleetWaits, "d")
	xID := requestOf(t, b.Board(otherHost).Waiting, "x")
	if got := queuedIDs(b); !slices.Equal(got, []string{bID, xID, cID, dID}) {
		t.Fatalf("queue = %v, want b, x, c, d", got)
	}

	if err := b.Reorder(testHost, []string{dID, cID}); err != nil {
		t.Fatalf("Reorder of d and c = %v, want nil", err)
	}
	if got := queuedIDs(b); !slices.Equal(got, []string{dID, cID, bID, xID}) {
		t.Fatalf("queue after Reorder = %v, want d, c, b, x", got)
	}
	if got := projectsOf(b.Board(testHost).Waiting); !slices.Equal(got, []string{"d", "c", "b"}) {
		t.Fatalf("waiting on %s after Reorder = %v, want d, c, b", testHost, got)
	}

	err := b.Reorder(testHost, []string{bID, xID})
	if !errors.Is(err, ErrNotWaiting) || !strings.Contains(err.Error(), xID) {
		t.Fatalf("Reorder naming x, which waits on %s = %v, want ErrNotWaiting naming %s", otherHost, err, xID)
	}
	if got := queuedIDs(b); !slices.Equal(got, []string{dID, cID, bID, xID}) {
		t.Fatalf("queue after refused Reorder = %v, want it unchanged", got)
	}

	cancelA()
	if err := a.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("a Acquire = %v, want context.Canceled", err)
	}
	grant := dCall.next(t).Grant
	if grant == nil {
		t.Fatalf("d got no grant once a ended, want the reordered queue to grant it first")
	}
	board := b.Board(testHost)
	if len(board.Running) != 1 || board.Running[0].Grant != grant.ID || board.Running[0].Project != "d" {
		t.Fatalf("running on %s = %+v, want only d's grant %s", testHost, board.Running, grant.ID)
	}
	if got := projectsOf(board.Waiting); !slices.Equal(got, []string{"c", "b"}) {
		t.Fatalf("waiting on %s = %v, want c, b", testHost, got)
	}
}

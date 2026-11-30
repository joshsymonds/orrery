package grants

import (
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// otherHost is a host the test broker follows besides its own, testHost: a request from it may use the pools that name
// it. Its processes are not asked, so a grant of it is kept.
const otherHost = "desk"

// hostsBroker returns a broker on s whose host is testHost and which follows otherHost, closed when the test ends.
func hostsBroker(t *testing.T, s *store.Store) *Broker {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: nil}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(b.Close)
	return b
}

// onHost returns def as host's file defines it: the same pool, owned by host.
func onHost(def pools.Pool, host string) pools.Pool {
	def.Host = host
	return def
}

// fromHost returns a request of project for count members of def, sent from host.
func fromHost(project string, def pools.Pool, count int, host string) Request {
	req := request(project, def, count)
	req.Host = host
	return req
}

// grantOf runs req on b and returns its grant and its call, failing the test unless the request is queued and then
// granted.
func grantOf(t *testing.T, b *Broker, req Request) (*Grant, *call) {
	t.Helper()
	c := start(t.Context(), b, req)
	if e := c.next(t); e.Position == 0 {
		t.Fatalf("first event = %+v, want the request's position", e)
	}
	e := c.next(t)
	if e.Grant == nil {
		t.Fatalf("second event = %+v, want the grant", e)
	}
	return e.Grant, c
}

// TestControllersPoolIsGrantedWhileAnotherHostsPoolOfItsNameIsInUse is the release case: each host's machine file
// defines pool gate on that host, over the same member names. With the other host's gate in use by a running grant, a
// request from the broker's own host that carries its own gate is a request for another pool, and is granted, not
// refused as a pool defined differently from the one in use.
func TestControllersPoolIsGrantedWhileAnotherHostsPoolOfItsNameIsInUse(t *testing.T) {
	s := openStore(t)
	b := hostsBroker(t, s)
	gate := awakePool(t, "gate", 1, "gate-1")
	epicGate, _ := grantOf(t, b, fromHost("epic", onHost(gate, otherHost), 1, otherHost))
	release, _ := grantOf(t, b, fromHost("release", onHost(gate, testHost), 1, ""))
	if want := []Member{{Host: otherHost, Pool: "gate", Name: "gate-1"}}; !slices.Equal(epicGate.Members, want) {
		t.Fatalf("epic gate's grant = %+v, want %+v", epicGate.Members, want)
	}
	if want := []Member{{Host: testHost, Pool: "gate", Name: "gate-1"}}; !slices.Equal(release.Members, want) {
		t.Fatalf("release's grant = %+v, want the member of that name on its own host %+v", release.Members, want)
	}
	stored := map[string][]store.GrantMember{}
	for _, row := range storedGrants(t, s) {
		stored[row.ID] = row.Members
	}
	want := map[string][]store.GrantMember{
		epicGate.ID: {{Host: otherHost, Pool: "gate", Member: "gate-1"}},
		release.ID:  {{Host: testHost, Pool: "gate", Member: "gate-1"}},
	}
	if !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored grant members = %+v, want %+v", stored, want)
	}
	st := b.Status()
	hosts := make([]string, 0, len(st.Pools))
	for _, pool := range st.Pools {
		hosts = append(hosts, pool.Name+"@"+pool.Host)
	}
	if want := []string{"gate@" + testHost, "gate@" + otherHost}; !slices.Equal(hosts, want) {
		t.Fatalf("pools in use = %v, want each host's gate, by name then host, %v", hosts, want)
	}
}

// TestSecondDefinitionOfOneHostsPoolIsRefused checks that the defined-differently refusal still holds within one host:
// with each host's gate in use, a request carrying another definition of one host's gate is refused, from either host.
func TestSecondDefinitionOfOneHostsPoolIsRefused(t *testing.T) {
	b := hostsBroker(t, openStore(t))
	gate := awakePool(t, "gate", 2, "gate-1", "gate-2")
	grantOf(t, b, fromHost("epic", onHost(gate, otherHost), 1, otherHost))
	grantOf(t, b, fromHost("release", onHost(gate, testHost), 1, ""))
	resized := gate
	resized.Cap = 1
	cases := []struct {
		name string
		req  Request
	}{
		{"other host's gate", fromHost("b", onHost(resized, otherHost), 1, otherHost)},
		{"own host's gate", fromHost("b", onHost(resized, testHost), 1, "")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := b.Acquire(t.Context(), tc.req, func(e Event) error {
				t.Errorf("refused request sent %+v", e)
				return nil
			})
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "defined differently") {
				t.Fatalf("Acquire = %v, want ErrRefused for a pool defined differently", err)
			}
		})
	}
}

// TestMembersOfOneNameOnTwoHostsAreTwoMembers checks that a member is named by its host: with pool builds of the other
// host in use over member m1, a pool of the broker's own host over a member m1 is granted, while a second pool of the
// other host over m1 is refused as sharing a member with a pool in use.
func TestMembersOfOneNameOnTwoHostsAreTwoMembers(t *testing.T) {
	b := hostsBroker(t, openStore(t))
	builds := onHost(awakePool(t, "builds", 1, "m1"), otherHost)
	grantOf(t, b, fromHost("a", builds, 1, otherHost))
	lint := awakePool(t, "lint", 1, "m1")
	own, _ := grantOf(t, b, fromHost("b", onHost(lint, testHost), 1, ""))
	if want := []Member{{Host: testHost, Pool: "lint", Name: "m1"}}; !slices.Equal(own.Members, want) {
		t.Fatalf("grant of the own host's lint = %+v, want %+v", own.Members, want)
	}
	err := b.Acquire(t.Context(), fromHost("c", onHost(lint, otherHost), 1, otherHost), func(e Event) error {
		t.Errorf("refused request sent %+v", e)
		return nil
	})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `is in pool "builds"`) {
		t.Fatalf("Acquire of the other host's lint over its builds' m1 = %v, want ErrRefused naming builds", err)
	}
}

// TestHoldStopsTheGrantOfItsHostsMemberAlone checks that a hold names its member's host. With each host's gate-1
// granted, a hold on the other host's gate-1 stops that host's grant and leaves the own host's grant of gate-1 running.
// The store and Status keep the hold with its host, and a Free names the host too.
func TestHoldStopsTheGrantOfItsHostsMemberAlone(t *testing.T) {
	s := openStore(t)
	b := hostsBroker(t, s)
	gate := awakePool(t, "gate", 1, "gate-1")
	_, deskCall := grantOf(t, b, fromHost("epic", onHost(gate, otherHost), 1, otherHost))
	boxGrant, _ := grantOf(t, b, fromHost("release", onHost(gate, testHost), 1, ""))

	if err := b.Hold(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	assertStop(t, deskCall.next(t), Member{Host: otherHost, Pool: "gate", Name: "gate-1"})
	b.mu.Lock()
	boxStopping := b.holderLocked(boxGrant.ID).stopping
	b.mu.Unlock()
	if boxStopping {
		t.Fatalf("own host's grant %s of gate-1 is stopping after a hold on %s's gate-1", boxGrant.ID, otherHost)
	}
	if rows := storedHolds(t, s); len(rows) != 1 || rows[0].Host != otherHost || rows[0].Member != "gate-1" {
		t.Fatalf("stored holds = %+v, want the hold on %s's gate-1 alone", rows, otherHost)
	}
	if holds := b.Status().Holds; len(holds) != 1 || holds[0].Host != otherHost || holds[0].Member != "gate-1" {
		t.Fatalf("status holds = %+v, want the hold on %s's gate-1", holds, otherHost)
	}

	if err := b.Free(t.Context(), "", "gate-1"); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("Free of the own host's gate-1 = %v, want ErrNotHeld: only %s's gate-1 is held", err, otherHost)
	}
	if err := b.Free(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Free of %s's gate-1: %v", otherHost, err)
	}
	if rows := storedHolds(t, s); len(rows) != 0 {
		t.Fatalf("stored holds after Free = %+v, want none", rows)
	}
}

// TestMemberHeldOnOneHostIsGrantedOnAnother checks that a hold on the other host's gate-1 keeps a request of that host
// waiting once gate-1 is awake, while a request of the broker's own host is granted its own gate-1, and that Free of the
// other host's hold grants the waiting request.
func TestMemberHeldOnOneHostIsGrantedOnAnother(t *testing.T) {
	b := hostsBroker(t, openStore(t))
	gate := awakePool(t, "gate", 1, "gate-1")
	if err := b.Hold(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	own, _ := grantOf(t, b, fromHost("release", onHost(gate, testHost), 1, ""))
	if want := []Member{{Host: testHost, Pool: "gate", Name: "gate-1"}}; !slices.Equal(own.Members, want) {
		t.Fatalf("own host's grant = %+v, want %+v", own.Members, want)
	}

	waiter := start(t.Context(), b, fromHost("epic", onHost(gate, otherHost), 1, otherHost))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("other host's request event = %+v, want position 1", e)
	}
	await(t, b, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		use, ok := b.pools[poolKey{host: otherHost, name: "gate"}]
		return ok && use.members["gate-1"].state == Awake
	})
	if got := queuedProjects(b); !slices.Equal(got, []string{"epic"}) {
		t.Fatalf("queued = %v once %s's gate-1 is awake, want its request waiting on the held member", got, otherHost)
	}
	if err := b.Free(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Free: %v", err)
	}
	granted := waiter.next(t).Grant
	if want := []Member{{Host: otherHost, Pool: "gate", Name: "gate-1"}}; granted == nil ||
		!slices.Equal(granted.Members, want) {
		t.Fatalf("other host's request got %+v, want %+v once freed", granted, want)
	}
}

// TestHoldOfNoHostIsTheBrokersOwnAndAnUnknownHostIsRefused checks that a hold naming no host holds the member of the
// broker's own host, and that a hold on a host the broker neither is nor follows is refused, storing nothing.
func TestHoldOfNoHostIsTheBrokersOwnAndAnUnknownHostIsRefused(t *testing.T) {
	s := openStore(t)
	b := hostsBroker(t, s)
	if err := b.Hold(t.Context(), "", "gate-1"); err != nil {
		t.Fatalf("Hold of no host: %v", err)
	}
	if err := b.Hold(t.Context(), "elsewhere", "gate-1"); !errors.Is(err, ErrBadHost) {
		t.Fatalf("Hold on an unknown host = %v, want ErrBadHost", err)
	}
	rows := storedHolds(t, s)
	if len(rows) != 1 || rows[0].Host != testHost || rows[0].Member != "gate-1" {
		t.Fatalf("stored holds = %+v, want the hold on %s's gate-1 alone", rows, testHost)
	}
}

// TestRestoreHoldsAnUnhostedHoldOnEachHost checks that a hold stored before holds named a host, which held its member in
// every host's pool, holds it on the broker's own host and on each host it follows once restored, both in the store and
// in the grants each host's requests get.
func TestRestoreHoldsAnUnhostedHoldOnEachHost(t *testing.T) {
	s := openStore(t)
	// The store keeps whole unix seconds and reads them back in the local zone, so the want is built the same way.
	since := time.Unix(fixedNow().Add(-time.Hour).Unix(), 0)
	if err := s.AddHold(t.Context(), store.HoldRow{Host: "", Member: "gate-1", Since: since}); err != nil {
		t.Fatalf("AddHold: %v", err)
	}
	b := hostsBroker(t, s)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := []store.HoldRow{
		{Host: testHost, Member: "gate-1", Since: since},
		{Host: otherHost, Member: "gate-1", Since: since},
	}
	if rows := storedHolds(t, s); !reflect.DeepEqual(rows, want) {
		t.Fatalf("stored holds after Restore = %+v, want %+v", rows, want)
	}
	gate := awakePool(t, "gate", 2, "gate-1", "gate-2")
	for _, host := range []string{testHost, otherHost} {
		granted, _ := grantOf(t, b, fromHost("p-"+host, onHost(gate, host), 1, host))
		if want := []Member{{Host: host, Pool: "gate", Name: "gate-2"}}; !slices.Equal(granted.Members, want) {
			t.Fatalf("grant on %s = %+v, want %+v around the held gate-1", host, granted.Members, want)
		}
	}
}

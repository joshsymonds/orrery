package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// A verified peer is handed to publish while another peer is still silent, and a late answer from the silent peer after
// cancellation publishes nothing.
func TestFleetPublication_VerifiedPeerPublishedBeforeSilentPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "silent" {
			<-call.Done()
			return peerDiscovery{name: host.Name}
		}
		return peerDiscovery{name: host.Name}
	}
	rounds := make(chan []peerDiscovery, 4)
	done := make(chan error, 1)
	go func() {
		_, err := progressivePeers(
			ctx,
			[]hosts.Host{{Name: "reachable"}, {Name: "silent"}},
			probe,
			func(answers []peerDiscovery, _ bool) error {
				rounds <- answers
				return nil
			},
			nil,
		)
		done <- err
	}()

	var first []peerDiscovery
	select {
	case first = <-rounds:
	case <-time.After(10 * time.Second):
		t.Fatal("verified peer was not published while the other was silent")
	}
	if len(first) != 1 || first[0].name != "reachable" || first[0].index != 0 {
		t.Fatalf("first publication = %+v, want only the reachable peer", first)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("progressive pass after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("progressive pass ignored cancellation")
	}
	select {
	case extra := <-rounds:
		t.Fatalf("publication after cancellation: %+v", extra)
	default:
	}
}

// Cancelling a finite pass returns only after its silent probe has ended, and the silent peer's late answer is not
// published, while the verified peer's publication made before cancellation stands.
func TestFleetPublication_CancelWaitsForSilentProbeInFinitePass(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	silentEnded := make(chan struct{})
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "silent" {
			defer close(silentEnded)
			<-call.Done()
			return peerDiscovery{name: host.Name, err: errors.New("late")}
		}
		return peerDiscovery{name: host.Name}
	}
	rounds := make(chan []peerDiscovery, 4)
	done := make(chan error, 1)
	go func() {
		_, err := progressivePeers(
			ctx,
			[]hosts.Host{{Name: "reachable"}, {Name: "silent"}},
			probe,
			func(answers []peerDiscovery, _ bool) error {
				rounds <- answers
				return nil
			},
			nil,
		)
		done <- err
	}()
	select {
	case <-rounds:
	case <-time.After(10 * time.Second):
		t.Fatal("verified peer was not published while the other was silent")
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("finite pass after cancel = %v, want context.Canceled", err)
		}
		select {
		case <-silentEnded:
		default:
			t.Fatal("finite pass returned while its silent probe was still running")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("finite pass ignored cancellation")
	}
	select {
	case extra := <-rounds:
		t.Fatalf("publication after cancellation: %+v", extra)
	default:
	}
}

// Each publication lists the answers received so far in target order, and the last one is complete.
func TestFleetPublication_RoundsFollowTargetOrder(t *testing.T) {
	second := make(chan struct{})
	probe := func(_ context.Context, host hosts.Host) peerDiscovery {
		if host.Name == "first" {
			<-second
		} else {
			close(second)
		}
		return peerDiscovery{name: host.Name}
	}
	type round struct {
		names    []string
		complete bool
	}
	var rounds []round
	answers, err := progressivePeers(
		t.Context(),
		[]hosts.Host{{Name: "first"}, {Name: "second"}},
		probe,
		func(answers []peerDiscovery, complete bool) error {
			var names []string
			for _, answer := range answers {
				names = append(names, answer.name)
			}
			rounds = append(rounds, round{names, complete})
			return nil
		},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []round{{[]string{"second"}, false}, {[]string{"first", "second"}, true}}
	if len(rounds) != len(want) {
		t.Fatalf("rounds = %+v, want %+v", rounds, want)
	}
	for i := range want {
		if rounds[i].complete != want[i].complete || len(rounds[i].names) != len(want[i].names) {
			t.Fatalf("round %d = %+v, want %+v", i, rounds[i], want[i])
		}
		for j := range want[i].names {
			if rounds[i].names[j] != want[i].names[j] {
				t.Fatalf("round %d = %+v, want %+v", i, rounds[i], want[i])
			}
		}
	}
	if len(answers) != 2 || answers[0].name != "first" || answers[1].name != "second" {
		t.Fatalf("answers = %+v, want both in target order", answers)
	}
}

// A publish that fails stops the pass: no later publication is made and its error is returned.
func TestFleetPublication_FailedRoundStopsPass(t *testing.T) {
	failure := errors.New("publish failed")
	calls := 0
	probe := func(_ context.Context, host hosts.Host) peerDiscovery { return peerDiscovery{name: host.Name} }
	_, err := progressivePeers(
		t.Context(),
		[]hosts.Host{{Name: "a"}, {Name: "b"}},
		probe,
		func([]peerDiscovery, bool) error {
			calls++
			return failure
		},
		nil,
	)
	if !errors.Is(err, failure) {
		t.Fatalf("pass error = %v, want the publish failure", err)
	}
	if calls != 1 {
		t.Fatalf("publish called %d times after failing, want 1", calls)
	}
}

// With no targets there is nothing to probe, so the pass still publishes one complete round.
func TestFleetPublication_NoTargetsPublishesComplete(t *testing.T) {
	var complete []bool
	_, err := progressivePeers(
		t.Context(),
		nil,
		func(context.Context, hosts.Host) peerDiscovery { return peerDiscovery{} },
		func(answers []peerDiscovery, done bool) error {
			if len(answers) != 0 {
				t.Errorf("answers = %+v, want none", answers)
			}
			complete = append(complete, done)
			return nil
		},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(complete) != 1 || !complete[0] {
		t.Fatalf("publications complete = %v, want one complete publication", complete)
	}
}

// A wake for a configured peer re-probes that peer and publishes its new answer, while the silent peer is neither
// re-probed nor waited for. The silent peer is probed once, by the initial round only.
func TestFleetPublication_WakeReprobesNamedPeerBeforeSilentPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wakes := newPeerWakes([]string{"lab", "silent"})
	var mu sync.Mutex
	calls := map[string]int{}
	silentEntered := make(chan struct{}, 4)
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		mu.Lock()
		calls[host.Name]++
		n := calls[host.Name]
		mu.Unlock()
		if host.Name == "silent" {
			silentEntered <- struct{}{}
			<-call.Done()
			return peerDiscovery{name: host.Name}
		}
		if n == 2 {
			return peerDiscovery{name: host.Name, err: errors.New("lab dropped")}
		}
		return peerDiscovery{name: host.Name}
	}
	rounds := make(chan []peerDiscovery, 8)
	done := make(chan error, 1)
	go func() {
		_, err := progressivePeers(
			ctx,
			[]hosts.Host{{Name: "lab"}, {Name: "silent"}},
			probe,
			func(answers []peerDiscovery, _ bool) error {
				rounds <- answers
				return nil
			},
			wakes,
		)
		done <- err
	}()

	select {
	case <-rounds:
	case <-time.After(10 * time.Second):
		t.Fatal("verified peer was not published while the other was silent")
	}
	select {
	case <-silentEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("the silent peer was never probed")
	}
	wakes.notify("lab")
	var second []peerDiscovery
	select {
	case second = <-rounds:
	case <-time.After(10 * time.Second):
		t.Fatal("a wake did not publish a re-probe of its named peer")
	}
	if len(second) != 1 || second[0].name != "lab" || second[0].err == nil {
		t.Fatalf("re-probe publication = %+v, want the lab peer's new failed answer", second)
	}
	mu.Lock()
	silent := calls["silent"]
	mu.Unlock()
	if silent != 1 {
		t.Fatalf("silent peer probed %d times, want once", silent)
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("pass after cancel = %v, want context.Canceled", err)
	}
}

// Wakes that arrive while a re-probe is in flight coalesce into one more probe, once the in-flight one ends.
func TestFleetPublication_WakesCoalesceWhileReprobeRuns(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wakes := newPeerWakes([]string{"lab"})
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 2 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-call.Done():
			}
		}
		return peerDiscovery{name: host.Name}
	}
	rounds := make(chan []peerDiscovery, 8)
	go func() {
		_, _ = progressivePeers(
			ctx,
			[]hosts.Host{{Name: "lab"}},
			probe,
			func(answers []peerDiscovery, _ bool) error {
				rounds <- answers
				return nil
			},
			wakes,
		)
	}()
	<-rounds

	wakes.notify("lab")
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the wake did not start a re-probe")
	}
	for range 5 {
		wakes.notify("lab")
	}
	close(release)
	<-rounds
	<-rounds
	select {
	case extra := <-rounds:
		t.Fatalf("a publication beyond the coalesced re-probe: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Fatalf("probes = %d, want the initial, the wake's and one coalesced re-probe", calls)
	}
}

// Cancellation waits for an in-flight re-probe to end, and a late answer that arrives after cancellation is never
// published.
func TestFleetPublication_CancelWaitsForReprobeWithoutPublishing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wakes := newPeerWakes([]string{"lab"})
	var mu sync.Mutex
	calls := 0
	probeEnded := make(chan struct{})
	probe := func(call context.Context, host hosts.Host) peerDiscovery {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 2 {
			defer close(probeEnded)
			<-call.Done()
			return peerDiscovery{name: host.Name, err: errors.New("late")}
		}
		return peerDiscovery{name: host.Name}
	}
	rounds := make(chan []peerDiscovery, 8)
	done := make(chan error, 1)
	go func() {
		_, err := progressivePeers(
			ctx,
			[]hosts.Host{{Name: "lab"}},
			probe,
			func(answers []peerDiscovery, _ bool) error {
				rounds <- answers
				return nil
			},
			wakes,
		)
		done <- err
	}()
	<-rounds
	wakes.notify("lab")
	// Wait until the re-probe has started: the second probe call is what cancels below.
	for {
		mu.Lock()
		started := calls == 2
		mu.Unlock()
		if started {
			break
		}
		select {
		case <-time.After(time.Millisecond):
		case <-t.Context().Done():
			t.Fatal("re-probe never started")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pass after cancel = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pass returned before its in-flight re-probe ended, or ignored cancellation")
	}
	select {
	case <-probeEnded:
	default:
		t.Fatal("pass ended while its re-probe was still running")
	}
	select {
	case extra := <-rounds:
		t.Fatalf("publication after cancellation: %+v", extra)
	default:
	}
}

// A wake names only a configured peer, and wakes never block the caller even when nothing takes them.
func TestPeerWakes_NamesConfiguredPeersAndCoalesces(t *testing.T) {
	wakes := newPeerWakes([]string{"lab", "desk"})
	finished := make(chan struct{})
	go func() {
		for range 3 {
			wakes.notify("lab")
		}
		wakes.notify("stranger")
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("notify blocked with nothing taking the wakes")
	}
	got := wakes.take()
	if len(got) != 1 || got[0] != "lab" {
		t.Fatalf("take = %v, want the one configured peer", got)
	}
	if again := wakes.take(); len(again) != 0 {
		t.Fatalf("second take = %v, want none", again)
	}
}

// pinnedSite is an answer for a fixed peer whose identity is pinned, under the owner identity owner.
func pinnedSite(machine string) deployedSite {
	var site deployedSite
	site.Endpoint.Host.Name = "lab"
	site.Endpoint.Host.Mapping = "mapping"
	site.Endpoint.Host.BootID = "boot-" + machine
	site.Endpoint.Host.Machine = &fleetv1.FleetMachine{MachineId: machine, Incarnation: "inc"}
	site.Measurement.Expected.ServiceIdentity = fi.ServiceIdentity{Principal: "owner"}
	return site
}

// The ledger reuses a registration the relay already holds for an unchanged identity, so a re-probe never registers a
// second time, and a fresh object from the re-probe is dropped.
func TestRegistrationLedger_ReusesRegistrationForUnchangedIdentity(t *testing.T) {
	ledger := newRegistrationLedger()
	first := &fixedRegistration{}
	site := pinnedSite("lab-id")
	answers := []peerDiscovery{{name: "lab", site: site, registration: first}}
	ledger.carry(answers)
	ledger.remember(answers, map[string]error{"lab": nil})

	next := []peerDiscovery{{name: "lab", site: site, registration: &fixedRegistration{}}}
	ledger.carry(next)
	if next[0].registration != first {
		t.Fatal("an unchanged identity did not reuse the registration the relay holds")
	}
}

// A failed answer invalidates the held registration's readiness. When the peer answers again with the same identity, the
// held registration comes back, still unready until the worker's handshake completes.
func TestRegistrationLedger_FailedPeerInvalidatesThenReusesHeldRegistration(t *testing.T) {
	ledger := newRegistrationLedger()
	held := &fixedRegistration{}
	held.ready.Store(true)
	site := pinnedSite("lab-id")
	ledger.remember([]peerDiscovery{{name: "lab", site: site, registration: held}}, map[string]error{"lab": nil})

	failed := []peerDiscovery{{name: "lab", err: errors.New("silent")}}
	ledger.carry(failed)
	if held.ready.Load() {
		t.Fatal("a failed peer left its registration ready")
	}

	recovered := []peerDiscovery{{name: "lab", site: site, registration: &fixedRegistration{}}}
	ledger.carry(recovered)
	if recovered[0].registration != held {
		t.Fatal("a recovered peer with the same identity did not reuse the held registration")
	}
	if held.ready.Load() {
		t.Fatal("recovery marked the registration ready before the worker's handshake")
	}
}

// An identity change invalidates the held registration and fails the answer: the relay holds one registration per name,
// so the changed identity is not registered beside it.
func TestRegistrationLedger_IdentityChangeInvalidatesAndFails(t *testing.T) {
	ledger := newRegistrationLedger()
	held := &fixedRegistration{}
	held.ready.Store(true)
	site := pinnedSite("lab-id")
	ledger.remember([]peerDiscovery{{name: "lab", site: site, registration: held}}, map[string]error{"lab": nil})

	changed := []peerDiscovery{
		{name: "lab", site: pinnedSite("other-id"), registration: &fixedRegistration{}},
	}
	ledger.carry(changed)
	if held.ready.Load() {
		t.Fatal("an identity change left the held registration ready")
	}
	if !errors.Is(changed[0].err, fi.ErrApprovalStale) || changed[0].registration != nil {
		t.Fatalf("changed identity answer = err %v registration %v, want a stale failure without a registration",
			changed[0].err, changed[0].registration)
	}
}

// A registration the relay did not take is never remembered, so a later answer's object is used as it is.
func TestRegistrationLedger_RefusedRegistrationNotRemembered(t *testing.T) {
	ledger := newRegistrationLedger()
	refused := &fixedRegistration{}
	site := pinnedSite("lab-id")
	ledger.remember(
		[]peerDiscovery{{name: "lab", site: site, registration: refused}},
		map[string]error{"lab": errors.New("duplicate")},
	)

	next := &fixedRegistration{}
	answers := []peerDiscovery{{name: "lab", site: site, registration: next}}
	ledger.carry(answers)
	if answers[0].registration != next {
		t.Fatal("a registration the relay refused was reused")
	}
}

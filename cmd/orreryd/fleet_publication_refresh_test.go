package main

import (
	"context"
	"errors"
	"testing"
	"time"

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
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(complete) != 1 || !complete[0] {
		t.Fatalf("publications complete = %v, want one complete publication", complete)
	}
}

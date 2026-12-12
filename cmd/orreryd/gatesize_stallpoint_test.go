package main

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStallPointGrantsRequestWithRecordedStalls checks that a broker wired as main wires it grants a request whose
// command has recorded stalls with that command's stall point: the largest stall of its newest passing runs, and the
// count of those runs. The command has no measured run, so the request is unsized, and the broker reads no machine for
// it here, so it waits as admission holds an unsized request with no reading; it is admitted as the warden's admit
// admits it, and its grant then carries the point it was queued with.
func TestStallPointGrantsRequestWithRecordedStalls(t *testing.T) {
	t.Parallel()
	st := gateSizeStore(t)
	argv := []string{"go", "test", "./..."}
	const workspace = "/work/orrery"
	const host = "box"
	exit := 0
	first, second := int64(3_000_000), int64(6_000_000)
	gateSizeRun(t, st, store.ProcessRun{
		Argv: argv, Workspace: workspace, Exit: &exit, LongestStallUsec: &first,
	}, 100)
	gateSizeRun(t, st, store.ProcessRun{
		Argv: argv, Workspace: workspace, Exit: &exit, LongestStallUsec: &second,
	}, 200)

	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	h := &sessionHost{}
	h.startBroker(ctx, host, st, slog.New(slog.DiscardHandler))
	t.Cleanup(h.stopBroker)

	noop := []string{"sh", "-c", "exit 0"}
	pool := pools.Pool{
		Name: "p", Host: host, Cap: 1, Members: []string{"m1"},
		Status: noop, StatusLimit: time.Minute,
		Wake: noop, WakeLimit: time.Minute,
		Admit: noop, AdmitLimit: time.Minute,
	}
	queued := make(chan struct{}, 1)
	granted := make(chan *grants.Grant, 1)
	result := make(chan error, 1)
	go func() {
		result <- h.broker.Acquire(ctx, grants.Request{
			Project: gateSizeProject, Pools: []pools.Pool{pool}, Needs: []grants.Need{{Pool: "p", Count: 1}},
			ClientPID: os.Getpid(), Kind: grants.KindStepGate, Command: argv, Workspace: workspace,
		}, func(e grants.Event) error {
			switch {
			case e.Grant != nil:
				granted <- e.Grant
			case e.Position > 0:
				select {
				case queued <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()

	var grant *grants.Grant
	select {
	case grant = <-granted:
	case <-queued:
		grant = admitStallPointRequest(t, h.broker, host, granted, result)
	case err := <-result:
		t.Fatalf("Acquire returned %v before it granted a member", err)
	}
	if grant.Expected.StallPointUsec != second || grant.Expected.StallPointRuns != 2 {
		t.Errorf("grant expected stall point %d µs over %d runs, want %d µs over 2",
			grant.Expected.StallPointUsec, grant.Expected.StallPointRuns, second)
	}
}

// admitStallPointRequest admits the one request waiting on host, as the warden's admit does, and returns the grant it
// then takes from granted. It fails the test when no request waits, when the admit is refused, or when the Acquire
// returns, with result, before it grants.
func admitStallPointRequest(
	t *testing.T, broker *grants.Broker, host string, granted <-chan *grants.Grant, result <-chan error,
) *grants.Grant {
	t.Helper()
	waiting := broker.Board(host).Waiting
	if len(waiting) != 1 {
		t.Fatalf("board of %s has %d waiting requests once the request queued, want 1: %+v",
			host, len(waiting), waiting)
	}
	if err := broker.Admit([]grants.AdmitRuling{{
		Request: waiting[0].Request, Maker: "warden", Reason: "the test admits the unsized gate",
	}}); err != nil {
		t.Fatalf("admit request %s, waiting on %s: %v", waiting[0].Request, waiting[0].Reason, err)
	}
	select {
	case grant := <-granted:
		return grant
	case err := <-result:
		t.Fatalf("Acquire returned %v before it granted a member", err)
	}
	return nil
}

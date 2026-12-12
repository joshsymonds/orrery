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
// count of those runs.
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
	granted := make(chan *grants.Grant, 1)
	result := make(chan error, 1)
	go func() {
		result <- h.broker.Acquire(ctx, grants.Request{
			Project: gateSizeProject, Pools: []pools.Pool{pool}, Needs: []grants.Need{{Pool: "p", Count: 1}},
			ClientPID: os.Getpid(), Kind: grants.KindStepGate, Command: argv, Workspace: workspace,
		}, func(e grants.Event) error {
			if e.Grant != nil {
				granted <- e.Grant
			}
			return nil
		})
	}()

	var grant *grants.Grant
	select {
	case grant = <-granted:
	case err := <-result:
		t.Fatalf("Acquire returned %v before it granted a member", err)
	}
	if grant.Expected.StallPointUsec != second || grant.Expected.StallPointRuns != 2 {
		t.Errorf("grant expected stall point %d µs over %d runs, want %d µs over 2",
			grant.Expected.StallPointUsec, grant.Expected.StallPointRuns, second)
	}
}

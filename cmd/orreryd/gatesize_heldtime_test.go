package main

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// heldHost is the machine the held-time admission test runs its gate on and judges it on.
const heldHost = "vermissian"

// heldClock is the clock of the held-time admission test's broker. It reads a fixed time and fires no timer, so nothing
// the broker waits on runs on the wall clock.
type heldClock struct{ at time.Time }

// Now returns the fixed time.
func (c heldClock) Now() time.Time { return c.at }

// After returns a channel that never receives.
func (heldClock) After(time.Duration) <-chan time.Time { return make(chan time.Time) }

// AfterFunc arms no timer: f never runs, and stop reports that it stopped f.
func (heldClock) AfterFunc(time.Duration, func()) func() bool {
	return func() bool { return true }
}

// heldAcquire starts an Acquire of req on broker. queued receives when the request's position in the queue is sent,
// granted receives its grant, and result receives what Acquire returns.
func heldAcquire(
	ctx context.Context, broker *grants.Broker, req grants.Request,
) (queued <-chan struct{}, granted <-chan *grants.Grant, result <-chan error) {
	q := make(chan struct{}, 1)
	g := make(chan *grants.Grant, 1)
	r := make(chan error, 1)
	go func() {
		r <- broker.Acquire(ctx, req, func(e grants.Event) error {
			switch {
			case e.Grant != nil:
				g <- e.Grant
			case e.Position > 0:
				select {
				case q <- struct{}{}:
				default:
				}
			}
			return nil
		})
	}()
	return q, g, r
}

// heldGranted returns the grant the request on granted and result receives, and fails the test when Acquire returns
// without one.
func heldGranted(t *testing.T, granted <-chan *grants.Grant, result <-chan error) *grants.Grant {
	t.Helper()
	select {
	case grant := <-granted:
		return grant
	case err := <-result:
		t.Fatalf("Acquire returned %v before it granted a member", err)
	}
	return nil
}

// TestHeldTimeAdmittedBySameArithmetic checks that a gate sized from its held runs is admitted by the arithmetic
// admission always used: a request fits a machine when its cores are at most the machine's CPUs less the larger of its
// busy CPUs and its granted cores, and its memory fits. The gate's one held run is 712 CPU seconds over 95 seconds of
// work, 2 of them held, so it is sized at 7.7 cores. On a 16-CPU machine with 2 busy, two such gates are granted, since
// 14 and then 8.3 cores are free, and a third waits for cores, which Board names.
func TestHeldTimeAdmittedBySameArithmetic(t *testing.T) {
	t.Parallel()
	st := gateSizeStore(t)
	argv := []string{"just", "check-changed"}
	gateSizeRun(t, st, store.ProcessRun{
		Epic: gateSizeEpic, Task: "T1", Argv: argv, RunUsec: 120_000_000, WorkUsec: 95_000_000,
		HeldUsec: gateSizePtr[int64](2_000_000), Cost: &store.GateCost{CPUUsec: 712_000_000, PeakBytes: 1 << 20},
	}, 100)

	fixed := time.Unix(1_800_000_000, 0)
	state := grants.HostState{
		PressureRead: true, MemTotal: 64 << 30, MemAvailable: 64 << 30, CPUs: 16, BusyCPUs: 2,
		Scopes: map[string]uint64{},
	}
	broker := grants.NewBroker(grants.Config{
		Host: heldHost, Store: st, Environ: os.Environ(), Now: func() time.Time { return fixed },
		Clock: heldClock{at: fixed}, AfterFunc: nohostNoTimer{}.After, Logger: slog.New(slog.DiscardHandler),
		Expect: gateExpect(st),
		Sample: func(context.Context, string) (grants.HostState, error) { return state, nil },
	})
	t.Cleanup(broker.Close)

	ctx, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	noop := []string{"sh", "-c", "exit 0"}
	pool := pools.Pool{
		Name: "p", Host: heldHost, Cap: 3, Members: []string{"m1", "m2", "m3"},
		Status: noop, StatusLimit: time.Minute, Wake: noop, WakeLimit: time.Minute,
		Admit: noop, AdmitLimit: time.Minute,
	}
	request := func() grants.Request {
		return grants.Request{
			Project: gateSizeProject, Pools: []pools.Pool{pool}, Needs: []grants.Need{{Pool: "p", Count: 1}},
			ClientPID: os.Getpid(), Kind: grants.KindStepGate, Command: argv,
		}
	}

	// A member is admitted only once its status, wake and admit commands have run, and a pool that no request uses is
	// forgotten, its members unknown again. So a warm-up with no kind takes all three members once they are admitted,
	// the first gate queues while the warm-up holds them, and then the warm-up ends. The first gate takes an admitted
	// member as the warm-up lets go, and the pool stays in use through it, so each gate below finds its member admitted
	// as it queues.
	warmCtx, warmDone := context.WithCancel(ctx)
	_, warmGranted, warmResult := heldAcquire(warmCtx, broker, grants.Request{
		Project: gateSizeProject, Pools: []pools.Pool{pool}, Needs: []grants.Need{{Pool: "p", Count: 3}},
		ClientPID: os.Getpid(),
	})
	heldGranted(t, warmGranted, warmResult)

	firstQueued, firstGranted, firstResult := heldAcquire(ctx, broker, request())
	select {
	case <-firstQueued:
	case err := <-firstResult:
		t.Fatalf("first Acquire returned %v before it queued", err)
	}
	warmDone()
	if err := <-warmResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("warm-up Acquire returned %v after it ended, want context.Canceled", err)
	}
	first := heldGranted(t, firstGranted, firstResult)

	_, secondGranted, secondResult := heldAcquire(ctx, broker, request())
	second := heldGranted(t, secondGranted, secondResult)

	want := grants.Expectation{
		PeakBytes: 1 << 20, CPUUsec: 712_000_000, RunUsec: 118_000_000, WorkUsec: 93_000_000, Measured: true,
		Machine: heldHost,
	}
	for i, grant := range []*grants.Grant{first, second} {
		if grant.Expected != want {
			t.Fatalf("grant %d expected %+v, want %+v", i+1, grant.Expected, want)
		}
	}
	if cores := want.Cores(); math.Round(cores*10) != 77 {
		t.Fatalf("cores of %+v = %v, want 7.7", want, cores)
	}

	queued, thirdGranted, thirdResult := heldAcquire(ctx, broker, request())
	select {
	case <-queued:
	case grant := <-thirdGranted:
		t.Fatalf("third gate granted %+v with 15.3 cores granted on a 16-CPU machine, 2 busy: want it to wait", grant)
	case err := <-thirdResult:
		t.Fatalf("third Acquire returned %v before it queued", err)
	}
	waiting := broker.Board(heldHost).Waiting
	if len(waiting) != 1 || waiting[0].Reason != grants.WaitCores {
		t.Fatalf("board waits %+v, want one request waiting for cores", waiting)
	}
}

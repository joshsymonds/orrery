package fleethost_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// readyHost is the name of the host of these tests.
const readyHost = "h1"

// behindProtocol is a fleet protocol that the controller does not speak, so a host that reports it is behind.
const behindProtocol = fleetctl.ProtocolVersion + 1

// readyClock is the clock of the Keeper and the Host of these tests. It moves only when a test advances it, and a timer that
// it starts fires once it has moved to the timer's time, so no wait of a test runs on the wall clock.
type readyClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []readyTimer
}

// readyTimer is a timer that is set and not yet fired: the time it fires at, and the channel it fires on.
type readyTimer struct {
	at    time.Time
	fired chan time.Time
}

// newReadyClock returns a readyClock at a fixed time, with no timers set.
func newReadyClock() *readyClock {
	return &readyClock{now: time.Date(2026, time.December, 2, 9, 0, 0, 0, time.UTC)}
}

// Now returns the clock's time.
func (c *readyClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After sets a timer that fires d after the clock's time, and returns the channel it fires on.
func (c *readyClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	fired := make(chan time.Time, 1)
	c.timers = append(c.timers, readyTimer{at: c.now.Add(d), fired: fired})
	return fired
}

// advance moves the clock on by d, and fires each timer whose time has passed.
func (c *readyClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	var pending []readyTimer
	for _, timer := range c.timers {
		if timer.at.After(c.now) {
			pending = append(pending, timer)
			continue
		}
		timer.fired <- c.now
	}
	c.timers = pending
}

// watchedKeeper is the fleetctl Keeper of these tests. It tells the test each time a host op's CallHost is refused, and each
// time that op waits on the host's readiness, so the test knows a call is waiting before it moves on.
type watchedKeeper struct {
	*fleetctl.Keeper
	refused chan struct{}
	waiting chan struct{}
}

// Compile-time check that *watchedKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*watchedKeeper)(nil)

// newReadyKeeper returns a watchedKeeper over a new store, whose clock and timers are clock.
func newReadyKeeper(t *testing.T, clock *readyClock) *watchedKeeper {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "orrery.db"), storetest.NoSync())
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    clock.Now,
		After:  clock.After,
		Logger: slog.New(slog.DiscardHandler),
	})
	return &watchedKeeper{Keeper: keeper, refused: make(chan struct{}, 8), waiting: make(chan struct{}, 8)}
}

// CallHost runs the Keeper's CallHost, and signals refused when it refuses the call.
func (k *watchedKeeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := k.Keeper.CallHost(ctx, host, work)
	if err != nil {
		k.refused <- struct{}{}
	}
	return res, err
}

// Ready runs the Keeper's Ready, and signals waiting once it has answered.
func (k *watchedKeeper) Ready(host string) (bool, <-chan struct{}) {
	ready, changed := k.Keeper.Ready(host)
	k.waiting <- struct{}{}
	return ready, changed
}

// reportHeartbeat reports a heartbeat of readyHost that speaks protocol, so the Keeper hears the host at the clock's time.
func reportHeartbeat(t *testing.T, keeper *watchedKeeper, protocol uint32) {
	t.Helper()
	req := &fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: &fleetv1.Heartbeat{Protocol: protocol}},
	}
	if err := keeper.Report(t.Context(), readyHost, req); err != nil {
		t.Fatalf("report the heartbeat of %s: %v", readyHost, err)
	}
}

// openReadyTake runs a Take of readyHost on keeper in its own goroutine. It returns the channel that each Work the Take sends
// comes on, the cancel that ends the Take, and the channel that the Take's return value comes on.
func openReadyTake(t *testing.T, keeper *watchedKeeper) (<-chan *fleetv1.Work, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	works := make(chan *fleetv1.Work)
	done := make(chan error, 1)
	go func() {
		done <- keeper.Take(ctx, readyHost, func(resp *fleetv1.TakeResponse) error {
			select {
			case works <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return works, cancel, done
}

// endReadyTake ends the Take that cancel stops, and fails the test unless the Take returned nil.
func endReadyTake(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take returned %v, want nil", err)
	}
}

// reportResult reports res from readyHost to keeper, and fails the test when the report is refused.
func reportResult(t *testing.T, keeper *watchedKeeper, res *fleetv1.Result) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: res}}
	if err := keeper.Report(t.Context(), readyHost, req); err != nil {
		t.Fatalf("report the Result of %s: %v", res.GetId(), err)
	}
}

// aliveAnswer is what a ProcessAlive answered with.
type aliveAnswer struct {
	alive bool
	err   error
}

// startProcessAlive runs ProcessAlive of process 1 on host in its own goroutine, and returns the channel its answer comes on.
func startProcessAlive(ctx context.Context, host *fleethost.Host) <-chan aliveAnswer {
	answers := make(chan aliveAnswer, 1)
	go func() {
		alive, err := host.ProcessAlive(ctx, 1, 1)
		answers <- aliveAnswer{alive: alive, err: err}
	}()
	return answers
}

// gitAnswer is what a git call answered with: the stdout that git wrote, and the error.
type gitAnswer struct {
	stdout []byte
	err    error
}

// startGit runs git status on host in its own goroutine, and returns the channel its answer comes on.
func startGit(ctx context.Context, host *fleethost.Host) <-chan gitAnswer {
	answers := make(chan gitAnswer, 1)
	go func() {
		stdout, err := host.Exec().Git(ctx, hostexec.GitCall{Dir: "/", Args: []string{"status"}})
		answers <- gitAnswer{stdout: stdout, err: err}
	}()
	return answers
}

// TestPassMakesNoHostCallHostWaitsReady checks that a host op the Keeper refuses, for a host with no open Take or a host that is
// behind, waits for the host to be ready and asks again. It does not ask on a timer or give up on a host that reads offline: a
// host op ends only when the host answers or its ctx ends, so a slow git holds only its own call.
func TestPassMakesNoHostCallHostWaitsReady(t *testing.T) {
	t.Parallel()
	t.Run("no_take_waits_until_take_opens", func(t *testing.T) {
		t.Parallel()
		clock := newReadyClock()
		keeper := newReadyKeeper(t, clock)
		reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
		host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
		answers := startProcessAlive(t.Context(), host)
		<-keeper.refused
		<-keeper.waiting

		clock.advance(fleetctl.OfflineAfter + time.Second)
		if reachable, _ := keeper.Reach(readyHost); reachable {
			t.Fatalf("the host reads reachable %v after OfflineAfter of silence, want offline", fleetctl.OfflineAfter)
		}
		select {
		case answer := <-answers:
			t.Fatalf("ProcessAlive ended with %v while the host had no open Take, want it to wait", answer.err)
		default:
		}

		works, cancelTake, takeDone := openReadyTake(t, keeper)
		work := <-works
		if work.GetProcessAlive() == nil {
			t.Fatalf("the Take sent %v, want the ProcessAlive Work", work)
		}
		reportResult(t, keeper, &fleetv1.Result{Id: work.GetId(), Ok: true,
			Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: true}}})
		if answer := <-answers; answer.err != nil || !answer.alive {
			t.Fatalf("ProcessAlive = %v, %v, want the host's answer true", answer.alive, answer.err)
		}
		endReadyTake(t, cancelTake, takeDone)
	})
	t.Run("behind_waits_until_protocol_matches", func(t *testing.T) {
		t.Parallel()
		clock := newReadyClock()
		keeper := newReadyKeeper(t, clock)
		reportHeartbeat(t, keeper, behindProtocol)
		host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
		works, cancelTake, takeDone := openReadyTake(t, keeper)
		answers := startProcessAlive(t.Context(), host)
		<-keeper.refused
		<-keeper.waiting

		select {
		case work := <-works:
			t.Fatalf("the behind host was sent %v, want no host work until it reports the controller's protocol", work)
		default:
		}
		reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
		work := <-works
		if work.GetProcessAlive() == nil {
			t.Fatalf("the Take sent %v, want the ProcessAlive Work", work)
		}
		reportResult(t, keeper, &fleetv1.Result{Id: work.GetId(), Ok: true,
			Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: true}}})
		if answer := <-answers; answer.err != nil || !answer.alive {
			t.Fatalf("ProcessAlive = %v, %v, want the host's answer true", answer.alive, answer.err)
		}
		endReadyTake(t, cancelTake, takeDone)
	})
	t.Run("slow_git_holds_only_its_call", func(t *testing.T) {
		t.Parallel()
		clock := newReadyClock()
		keeper := newReadyKeeper(t, clock)
		reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
		host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
		works, cancelTake, takeDone := openReadyTake(t, keeper)
		answers := startGit(t.Context(), host)
		work := <-works
		if work.GetGit() == nil {
			t.Fatalf("the Take sent %v, want the git Work", work)
		}

		clock.advance(fleetctl.CallTimeout + time.Hour)
		select {
		case answer := <-answers:
			t.Fatalf("git ended with %v while its Take has not answered, want it to hold its call", answer.err)
		default:
		}
		select {
		case sent := <-works:
			t.Fatalf("the Take was sent %v after the clock passed CallTimeout, want no withdraw", sent)
		default:
		}

		reportResult(t, keeper, &fleetv1.Result{Id: work.GetId(), Ok: true,
			Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: []byte("ok\n")}}})
		if answer := <-answers; answer.err != nil || string(answer.stdout) != "ok\n" {
			t.Fatalf("git = %q, %v, want the stdout the host answered", answer.stdout, answer.err)
		}
		endReadyTake(t, cancelTake, takeDone)
	})
}

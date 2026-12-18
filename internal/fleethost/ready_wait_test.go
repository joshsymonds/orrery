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
// it starts fires once it has moved to the timer's time, so no wait of a test runs on the wall clock. Now signals queued each
// time the Keeper reads it, which it does under its lock as it queues a host op, before the op is stored.
type readyClock struct {
	queued chan struct{}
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
	return &readyClock{queued: make(chan struct{}, 64), now: time.Date(2026, time.December, 2, 9, 0, 0, 0, time.UTC)}
}

// Now returns the clock's time, and signals queued.
func (c *readyClock) Now() time.Time {
	select {
	case c.queued <- struct{}{}:
	default:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// drain drops each signal that queued holds, so that the next one is the Keeper's next queueing.
func (c *readyClock) drain() {
	for {
		select {
		case <-c.queued:
		default:
			return
		}
	}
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

// Compile-time check that the fleetctl Keeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*fleetctl.Keeper)(nil)

// newReadyKeeper returns a fleetctl Keeper over a new store, whose clock and timers are clock.
func newReadyKeeper(t *testing.T, clock *readyClock) *fleetctl.Keeper {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	return fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    clock.Now,
		After:  clock.After,
		Logger: slog.New(slog.DiscardHandler),
	})
}

// reportHeartbeat reports a heartbeat of readyHost that speaks protocol, so the Keeper hears the host at the clock's time.
func reportHeartbeat(t *testing.T, keeper *fleetctl.Keeper, protocol uint32) {
	t.Helper()
	req := &fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_Heartbeat{Heartbeat: &fleetv1.Heartbeat{Protocol: protocol}},
	}
	if _, err := keeper.Report(t.Context(), readyHost, req); err != nil {
		t.Fatalf("report the heartbeat of %s: %v", readyHost, err)
	}
}

// openReadyTake runs a Take of readyHost on keeper in its own goroutine. It returns the channel that each Work the Take sends
// comes on, the cancel that ends the Take, and the channel that the Take's return value comes on.
func openReadyTake(t *testing.T, keeper *fleetctl.Keeper) (<-chan *fleetv1.Work, context.CancelFunc, <-chan error) {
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

// receiveReadyWork returns the next Work the Take sends, and fails the test when the op answers first, since the op then ended
// without its Work being sent.
func receiveReadyWork(t *testing.T, works <-chan *fleetv1.Work, answers <-chan aliveAnswer) *fleetv1.Work {
	t.Helper()
	select {
	case work := <-works:
		return work
	case answer := <-answers:
		t.Fatalf("ProcessAlive answered %v, %v before the host took it", answer.alive, answer.err)
	}
	return nil
}

// reportResult reports res from readyHost to keeper, and fails the test when the report is refused.
func reportResult(t *testing.T, keeper *fleetctl.Keeper, res *fleetv1.Result) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: res}}
	if _, err := keeper.Report(t.Context(), readyHost, req); err != nil {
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

// TestPassMakesNoHostCallHostWaitsReady checks that a host op for a host with no open Take, or for a host that is behind, is stored
// in the host's inbox and waits there, unrefused, until the host can take it, and is then sent. A host op ends only when the host
// answers or its ctx ends: it does not ask on a timer or give up on a host that reads offline, so a slow git holds only its own call.
func TestPassMakesNoHostCallHostWaitsReady(t *testing.T) {
	t.Parallel()
	t.Run("no_take_waits_until_take_opens", func(t *testing.T) {
		t.Parallel()
		clock := newReadyClock()
		keeper := newReadyKeeper(t, clock)
		reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
		clock.drain()
		host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
		answers := startProcessAlive(t.Context(), host)
		// The op is stored while the Keeper's lock is held for the read of the clock, so Ready, which takes that lock, answers
		// once the op is stored, and reports that no Take is open.
		<-clock.queued
		if ready, _ := keeper.Ready(readyHost); ready {
			t.Fatal("Ready = true with no open Take, want false")
		}

		clock.advance(fleetctl.OfflineAfter + time.Second)
		if reachable, _ := keeper.Reach(readyHost); reachable {
			t.Fatalf("the host reads reachable %v after OfflineAfter of silence, want offline", fleetctl.OfflineAfter)
		}
		works, cancelTake, takeDone := openReadyTake(t, keeper)
		work := receiveReadyWork(t, works, answers)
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
		clock.drain()
		host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
		works, cancelTake, takeDone := openReadyTake(t, keeper)
		answers := startProcessAlive(t.Context(), host)
		<-clock.queued
		if ready, _ := keeper.Ready(readyHost); ready {
			t.Fatal("Ready = true for a behind host, want false")
		}

		reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
		work := receiveReadyWork(t, works, answers)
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

// A node reconnect must receive the original cleanup work even after a
// long outage. The gate owner is still waiting for that exact receipt.
func TestFinishGroupResumesOriginalRequest(t *testing.T) {
	t.Parallel()
	clock := newReadyClock()
	keeper := newReadyKeeper(t, clock)
	reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
	remote := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
	guarded, err := hostexec.GuardPass(hostexec.Map{readyHost: remote.Exec()}, nil).Host(readyHost)
	if err != nil {
		t.Fatal(err)
	}
	works, cancel, done := openReadyTake(t, keeper)
	answer := make(chan error, 1)
	go func() { answer <- hostexec.FinishGroup(t.Context(), guarded, "/gate") }()
	first := <-works
	if first.GetKillLeftovers().GetHolderDir() != "/gate" {
		t.Fatalf("cleanup work %v", first)
	}
	endReadyTake(t, cancel, done)
	clock.advance(15 * time.Minute)
	reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
	again, stop, ended := openReadyTake(t, keeper)
	defer endReadyTake(t, stop, ended)
	select {
	case reply := <-answer:
		t.Fatalf("ended without acknowledgement: %v", reply)
	case replay := <-again:
		if replay.GetId() != first.GetId() || replay.GetKillLeftovers() == nil {
			t.Fatalf("replayed %v for %v", replay, first)
		}
	}
	reportResult(t, keeper, &fleetv1.Result{Id: first.GetId(), Ok: true})
	if err = <-answer; err != nil {
		t.Fatal(err)
	}
}

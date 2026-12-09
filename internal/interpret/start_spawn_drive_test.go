package interpret

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// startSpawnHost is the fake host of TestStartSpawnReachesHostPassDrive. Each Git call records whether its context is
// Starting, signals that it arrived, and then waits until the test answers, so a call the test has not answered is
// under way. Every Git call is answered once answerCalls is called.
type startSpawnHost struct {
	hostexec.Host
	arrivedOnce sync.Once
	arrived     chan struct{}
	answerOnce  sync.Once
	answer      chan struct{}

	mu       sync.Mutex
	starting []bool
}

// newStartSpawnHost returns a startSpawnHost over the local host, whose calls wait for answerCalls.
func newStartSpawnHost() *startSpawnHost {
	return &startSpawnHost{Host: hostexec.NewLocal(), arrived: make(chan struct{}), answer: make(chan struct{})}
}

// answerCalls lets every waiting call run, and every later call run at once.
func (h *startSpawnHost) answerCalls() {
	h.answerOnce.Do(func() { close(h.answer) })
}

// startingCalls returns, for each Git call the host received in order, whether its context was Starting.
func (h *startSpawnHost) startingCalls() []bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.starting)
}

// Git records whether ctx is Starting, signals its arrival on the first call, then waits for answerCalls and runs the
// call on the local host.
func (h *startSpawnHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.mu.Lock()
	h.starting = append(h.starting, startctx.Starting(ctx))
	h.mu.Unlock()
	h.arrivedOnce.Do(func() { close(h.arrived) })
	<-h.answer
	return h.Host.Git(ctx, call)
}

// TestStartSpawnReachesHostPassDrive: a pass that runs under orreryd's start context starts a host drive, and the drive
// does not carry the start. Its host call is under way with a context that is not Starting, so it waits for its host as
// it does outside the start, and it completes once the host answers.
func TestStartSpawnReachesHostPassDrive(t *testing.T) {
	t.Parallel()
	repo, base := nodeRepo(t)
	s, path := openNodeStore(t)
	createDriveEpic(t, s, driveHeld, heldHost, repo, base)
	host := newStartSpawnHost()
	runner := New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: &driveChecks{store: s},
		Getenv: func(string) string { return "" }, Now: runClock,
		Hosts: hostexec.Map{"": hostexec.NewLocal(), heldHost: host},
	})
	t.Cleanup(func() {
		host.answerCalls()
		waitDrives(runner)
	})

	ctx, _ := startctx.Begin(t.Context())
	if !startctx.Starting(ctx) {
		t.Fatal("the start's context is not Starting before the pass")
	}
	runner.Pass(ctx)
	<-host.arrived

	if !runner.driving(driveHeld) {
		t.Fatal("the held epic has no drive under way after the pass")
	}
	if got := host.startingCalls(); !slices.Equal(got, []bool{false}) {
		t.Errorf("Starting of the drive's host calls = %v, want one call that is not Starting", got)
	}
	rows := heldHostCalls(t, path)
	if len(rows) != 1 || rows[0].host != heldHost || rows[0].outcome != "" {
		t.Fatalf("host calls of the held epic = %+v, want one call under way on %s", rows, heldHost)
	}

	host.answerCalls()
	waitDrive(runner, driveHeld)
	rows = heldHostCalls(t, path)
	if len(rows) != 1 || rows[0].outcome != store.HostCallDone {
		t.Errorf("host calls of the held epic after the host answers = %+v, want one call done", rows)
	}
}

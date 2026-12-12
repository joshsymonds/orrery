package enginehost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// rulingGatePools is a PoolCommands that grants each request at once, as fakeGatePools does, and records each Acquire's
// request. Once its grant holds, a call sends the next ruling the test puts on rulings as Event.Ruled. A call that is sent
// no ruling holds its grant until its ctx ends.
type rulingGatePools struct {
	rulings chan grants.RunStop

	mu       sync.Mutex
	requests []grants.Request
}

// Acquire implements PoolCommands for the fake.
func (f *rulingGatePools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	id := req.GrantID
	if id == "" {
		id = fmt.Sprintf("grant-%d", len(f.requests))
	}
	f.mu.Unlock()
	grant := grants.Grant{ID: id, Members: fakeGateMembers(req.Needs)}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	select {
	case ruling := <-f.rulings:
		if err := send(grants.Event{Ruled: &ruling}); err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	<-ctx.Done()
	return ctx.Err()
}

// Status implements PoolCommands for the fake. The exceptional-run tests do not read it.
func (f *rulingGatePools) Status() grants.Status {
	return grants.Status{}
}

// Hold implements PoolCommands for the fake. The exceptional-run tests place no holds.
func (f *rulingGatePools) Hold(context.Context, string, string) error {
	return nil
}

// Free implements PoolCommands for the fake. The exceptional-run tests free no holds.
func (f *rulingGatePools) Free(context.Context, string, string) error {
	return nil
}

// requested returns the requests Acquire has been called with, in order.
func (f *rulingGatePools) requested() []grants.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// exceptionalHost is a host of the exceptional-run tests: this machine, which records the directory of each gate it
// launches in launched, so a test sees which host each attempt launched on and in which directory.
type exceptionalHost struct {
	*hostexec.Local
	launched chan string
}

// newExceptionalHost returns an exceptionalHost that has launched nothing yet.
func newExceptionalHost() *exceptionalHost {
	return &exceptionalHost{Local: hostexec.NewLocal(), launched: make(chan string, 8)}
}

// Launch records the directory the gate runs in, then launches the gate as this machine does.
func (h *exceptionalHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	h.launched <- cfg.Dir
	return h.Local.Launch(ctx, cfg)
}

// exceptionalGate returns the gate run the exceptional-run tests run on host in dir: gateHeldScript, which holds until
// release exists. Each attempt's grant id is sent to starts as the attempt starts, and extra is added to the gate's
// environment.
func exceptionalGate(
	t *testing.T, host hostexec.Host, dir, release string, starts chan<- string, extra ...string,
) gateRun {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "marker")
	return gateRun{
		Host:     host,
		Argv:     []string{"/bin/sh", "-c", gateHeldScript},
		Dir:      dir,
		Limit:    time.Minute,
		Environ:  gateEnv(append([]string{"MARKER=" + marker, "RELEASE=" + release}, extra...)...),
		StateDir: gateShortStateDir(t),
		Started: func(_ context.Context, grantID, _ string) error {
			starts <- grantID
			return nil
		},
	}
}

// exceptionalOutcome is what a gate that runs on its own goroutine returned.
type exceptionalOutcome struct {
	result gateResult
	err    error
}

// exceptionalRun runs run as a gate queued with req on pools, on its own goroutine, and returns the channel its outcome
// arrives on.
func exceptionalRun(t *testing.T, pools PoolCommands, req grants.Request, run gateRun) <-chan exceptionalOutcome {
	t.Helper()
	done := make(chan exceptionalOutcome, 1)
	go func() {
		result, err := runGrantedGate(t.Context(), pools, req, run)
		done <- exceptionalOutcome{result: result, err: err}
	}()
	return done
}

// exceptionalNextStart waits for the next attempt of the gate to start, which the gate's Started sends its grant id on,
// or for the gate to end first, which fails the test: a gate that ends before the attempt it is waiting for has no such
// attempt.
func exceptionalNextStart(t *testing.T, starts <-chan string, done <-chan exceptionalOutcome) string {
	t.Helper()
	select {
	case grant := <-starts:
		return grant
	case out := <-done:
		t.Fatalf("the gate ended before its next attempt started: result %+v, err %v", out.result, out.err)
		return ""
	}
}

// exceptionalRelease lets the gate's script end: it writes release, which the script waits for.
func exceptionalRelease(t *testing.T, release string) {
	t.Helper()
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatalf("write %s: %v", release, err)
	}
}

// TestExceptionalRunChoicesGateRerunsHere: a ruling that names neither a host nor an end stops the gate as an owner hold's
// stop does, and the attempt loop reruns it on the grant the stop reclaims, on the same host and in the same directory.
// The rerun's result is the gate's result, and the stopped attempt records no failure.
func TestExceptionalRunChoicesGateRerunsHere(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	release := filepath.Join(t.TempDir(), "release")
	host := newExceptionalHost()
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	done := exceptionalRun(t, pools, gateGrantRequest(), exceptionalGate(t, host, dir, release, starts))

	first := exceptionalNextStart(t, starts, done)
	pools.rulings <- grants.RunStop{Grant: first, Reason: "past its failure point"}
	if got := exceptionalNextStart(t, starts, done); got != first {
		t.Fatalf("the rerun started on grant %q, want the grant the stop reclaimed, %q", got, first)
	}
	exceptionalRelease(t, release)

	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if out.result.Exit != 0 || out.result.TimedOut || out.result.Reason != "" {
		t.Fatalf("result = exit %d, timed out %t, reason %q; want the rerun's exit 0 with no kill",
			out.result.Exit, out.result.TimedOut, out.result.Reason)
	}
	if !strings.Contains(out.result.Stdout, "done") {
		t.Fatalf("Stdout %q misses the rerun's output", out.result.Stdout)
	}
	requests := pools.requested()
	if len(requests) != 2 {
		t.Fatalf("Acquire was called %d times, want 2: the stop reruns the gate once", len(requests))
	}
	if requests[1].GrantID != first {
		t.Fatalf("the rerun reclaims grant %q, want %q", requests[1].GrantID, first)
	}
	if n := len(host.launched); n != 2 {
		t.Fatalf("the gate launched %d times, want 2", n)
	}
	for range 2 {
		if got := <-host.launched; got != dir {
			t.Fatalf("a launch ran in %q, want the gate's own directory %q", got, dir)
		}
	}
}

// TestExceptionalRunChoicesGateRerunsOnNamedHost: a ruling that names a host moves the gate there. The Move callback
// readies the gate's place on that host, the next attempt launches there in the directory Move returned, its request is
// built on that host's pools, its result is the gate's, and the place is removed once the gate ends.
func TestExceptionalRunChoicesGateRerunsOnNamedHost(t *testing.T) {
	t.Parallel()
	dirA := t.TempDir()
	dirB := t.TempDir()
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gpu"))
	release := filepath.Join(t.TempDir(), "release")
	hostA := newExceptionalHost()
	hostB := newExceptionalHost()
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	moves := make(chan string, 1)
	removed := make(chan struct{})
	run := exceptionalGate(t, hostA, dirA, release, starts, "XDG_CONFIG_HOME="+home)
	run.Move = func(_ context.Context, host string) (gateMoved, error) {
		moves <- host
		return gateMoved{
			Name: host,
			Host: hostB,
			Dir:  dirB,
			Remove: func(context.Context) error {
				close(removed)
				return nil
			},
		}, nil
	}
	// The caller sets the identity of its request after gateGrant, as the step and check callers do, and the moved request
	// must keep it. Every attempt's request takes its limit from the gate run's Limit (see gateAttempt), and so does the
	// moved one.
	req := gateGrantRequest()
	req.Epic, req.Ref, req.Task = "epic-1", "ref-1", "task-1"
	req.Repository = "repo-1"
	done := exceptionalRun(t, pools, req, run)

	first := exceptionalNextStart(t, starts, done)
	pools.rulings <- grants.RunStop{Grant: first, Host: "b", Reason: "past its disaster point"}
	exceptionalNextStart(t, starts, done)
	exceptionalRelease(t, release)

	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if got := <-moves; got != "b" {
		t.Fatalf("Move was called for host %q, want %q", got, "b")
	}
	if out.result.Exit != 0 || out.result.TimedOut {
		t.Fatalf(
			"result = exit %d, timed out %t; want the moved attempt's exit 0",
			out.result.Exit,
			out.result.TimedOut,
		)
	}
	if !strings.Contains(out.result.Stdout, "done") {
		t.Fatalf("Stdout %q misses the moved attempt's output", out.result.Stdout)
	}
	if n := len(hostA.launched); n != 1 {
		t.Fatalf("host a launched the gate %d times, want 1, the attempt the ruling stopped", n)
	}
	if got := <-hostA.launched; got != dirA {
		t.Fatalf("host a launched in %q, want %q", got, dirA)
	}
	if n := len(hostB.launched); n != 1 {
		t.Fatalf("host b launched the gate %d times, want 1, the moved attempt", n)
	}
	if got := <-hostB.launched; got != dirB {
		t.Fatalf("host b launched in %q, want the directory Move returned, %q", got, dirB)
	}
	select {
	case <-removed:
	default:
		t.Fatal("the place Move readied was not removed once the gate ended")
	}
	requests := pools.requested()
	if len(requests) != 2 {
		t.Fatalf("Acquire was called %d times, want 2", len(requests))
	}
	if requests[1].Host != "b" || requests[1].GrantID != "" {
		t.Fatalf(
			"the moved request names host %q and grant %q, want host b and a fresh grant",
			requests[1].Host,
			requests[1].GrantID,
		)
	}
	moved := requests[1]
	if moved.Epic != "epic-1" || moved.Ref != "ref-1" || moved.Task != "task-1" ||
		moved.Repository != "repo-1" || moved.Limit != run.Limit {
		t.Fatalf(
			"the moved request names epic %q, ref %q, task %q, repository %q and limit %s, "+
				"want the caller's epic-1, ref-1, task-1, repo-1 and the gate's limit %s",
			moved.Epic, moved.Ref, moved.Task, moved.Repository, moved.Limit, run.Limit,
		)
	}
	if moved.Workspace != dirB {
		t.Fatalf("the moved request's workspace is %q, want the directory Move returned, %q", moved.Workspace, dirB)
	}
	pooled := make([]string, 0, len(requests[1].Pools))
	for _, pool := range requests[1].Pools {
		pooled = append(pooled, pool.Name)
	}
	if !slices.Contains(pooled, "gpu") {
		t.Fatalf("the moved request's pools %v do not include gpu, the host b's pool file", pooled)
	}
}

// TestExceptionalRunChoicesGateEndsKilledByRuling: a ruling that ends the gate stops it, and the gate ends with no rerun
// as a kill: TimedOut, with exit -1 and the ruling's reason, and no failing check.
func TestExceptionalRunChoicesGateEndsKilledByRuling(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	release := filepath.Join(t.TempDir(), "release")
	host := newExceptionalHost()
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	done := exceptionalRun(t, pools, gateGrantRequest(), exceptionalGate(t, host, dir, release, starts))

	first := exceptionalNextStart(t, starts, done)
	pools.rulings <- grants.RunStop{Grant: first, End: true, Reason: "over its budget"}

	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if !out.result.TimedOut || out.result.Exit != -1 {
		t.Fatalf(
			"result = timed out %t, exit %d; want a kill, timed out with exit -1",
			out.result.TimedOut,
			out.result.Exit,
		)
	}
	if want := "stopped by a ruling: over its budget"; out.result.Reason != want {
		t.Fatalf("Reason = %q, want %q", out.result.Reason, want)
	}
	if out.result.Holder != "" {
		t.Fatalf("Holder = %q, want empty: the ruling cleared the gate's holder directory", out.result.Holder)
	}
	if n := len(pools.requested()); n != 1 {
		t.Fatalf("Acquire was called %d times, want 1: the ruling ends the gate with no rerun", n)
	}
}

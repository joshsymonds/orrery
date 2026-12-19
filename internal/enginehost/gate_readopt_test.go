package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// gateWaitLockFree blocks until the session lock in dir is free, which it is once the holder that served dir has ended.
// The holder writes its exit record before it releases the lock, so a free lock means the record is there to read.
func gateWaitLockFree(t *testing.T, dir string) {
	t.Helper()
	lock := gateTakeLock(t, dir)
	if err := lock.Close(); err != nil {
		t.Fatalf("release lock in %s: %v", dir, err)
	}
}

// gateTakeLock blocks until it takes the session lock in dir, and returns it held. The lock is taken with a blocking
// flock, so the kernel wakes the take when the holder frees the lock. A test that must hold the lock takes it here once
// rather than after gateWaitLockFree: a child that any test of the package forks between that wait's take and its close
// keeps a copy of the lock's open file until the child execs, so the lock can stay held past the close and a second
// take fail.
func gateTakeLock(t *testing.T, dir string) *os.File {
	t.Helper()
	path := filepath.Join(dir, holder.LockName)
	lock, err := os.OpenFile(filepath.Clean(path), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatalf("open lock %s: %v", path, err)
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		t.Fatalf("take lock %s: %v", path, errors.Join(err, lock.Close()))
	}
	return lock
}

// gateWaitRequests blocks until pools has been asked for at least n grants. Each request sends a notice that wakes the
// wait to count again. It fails at once if ended, the end of the run that asks for them, closes first.
func gateWaitRequests(t *testing.T, pools *fakeGatePools, n int, ended <-chan struct{}) {
	t.Helper()
	asked := pools.watchRequests()
	for len(pools.requested()) < n {
		select {
		case <-asked:
		case <-ended:
			if len(pools.requested()) >= n {
				return
			}
			t.Fatalf("request for grant %d never happened: what would do it ended first", n)
		}
	}
}

// gateReadoptRun returns the run a re-adoption test gives its gate, named name in stateDir. The gate counts its starts
// in counter, waits until release exists, then prints done and exits 3. The cleanup writes release, so a failed test
// does not leave the gate running.
func gateReadoptRun(t *testing.T, stateDir, name, counter, release string) gateRun {
	t.Helper()
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	return gateRun{
		Host: gateTestHost(),
		Argv: []string{
			"/bin/sh",
			"-c",
			`n=$(cat "$COUNTER" 2>/dev/null || echo 0); echo $((n + 1)) > "$COUNTER.tmp"; mv "$COUNTER.tmp" "$COUNTER"; ` +
				`while [ ! -e "$RELEASE" ]; do sleep 0.05; done; echo done; exit 3`,
		},
		Dir:      t.TempDir(),
		Limit:    time.Minute,
		Name:     name,
		StateDir: stateDir,
		Environ:  gateEnv("COUNTER="+counter, "RELEASE="+release),
	}
}

// gateDetachedRun runs run as a granted gate on pools, detaches it once the started file exists, and returns when the
// detach has returned. The gate keeps running under its holder with its grant.
func gateDetachedRun(t *testing.T, pools *fakeGatePools, run gateRun, started string) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() {
		_, err := runGrantedGate(ctx, pools, gateGrantRequest(), run)
		done <- err
	}()
	ended, doneResult := waittest.Closed(done)
	gateWaitFile(t, started, ended)
	cancel(errGateDetach)
	err := <-doneResult
	if !errors.Is(err, errGateDetach) {
		t.Fatalf("runGrantedGate err = %v, want errGateDetach", err)
	}
}

func TestGateReadoptRunsDetachedGateOnceAndHoldsItsReclaimedGrant(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	released := make(chan struct{})
	pools := &fakeGatePools{onEnd: func() { close(released) }}
	run := gateReadoptRun(t, stateDir, "readopted", counter, release)
	gateDetachedRun(t, pools, run, counter)

	type outcome struct {
		result gateResult
		err    error
	}
	readopted := make(chan outcome, 1)
	go func() {
		result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
		readopted <- outcome{result, err}
	}()
	ended, readoptedResult := waittest.Closed(readopted)
	// The gate is held until the test releases it, so the reclaimed grant, once requested, must not have ended.
	gateWaitRequests(t, pools, 2, ended)
	select {
	case <-released:
		t.Fatal("the reclaimed grant ended while its gate still ran")
	default:
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	got := <-readoptedResult
	if got.err != nil {
		t.Fatalf("readoptGrantedGate: %v", got.err)
	}
	if got.result.Exit != 3 || !strings.Contains(got.result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the gate's exit 3 and its output", got.result)
	}
	if want := []grants.Member{{Pool: "gpu", Name: "gpu-1"}}; !slices.Equal(got.result.Members, want) {
		t.Fatalf("Members = %v, want the reclaimed %v", got.result.Members, want)
	}
	dir := filepath.Join(stateDir, "holders", "readopted")
	if got.result.Holder != dir {
		t.Fatalf("Holder = %q, want %q", got.result.Holder, dir)
	}
	select {
	case <-released:
	default:
		t.Fatal("the reclaimed grant was not released once the gate exited")
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
	requests := pools.requested()
	if len(requests) != 2 {
		t.Fatalf("Acquire was called %d times, want 2", len(requests))
	}
	if requests[1].GrantID != "grant-1" || requests[1].Holder != dir {
		t.Fatalf("reclaim request GrantID = %q, Holder = %q, want grant-1 and %q",
			requests[1].GrantID, requests[1].Holder, dir)
	}
}

func TestGateReadoptOfGateThatEndedWhileDetachedReturnsItsExitRecord(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "ended", counter, release)
	gateDetachedRun(t, pools, run, counter)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	dir := filepath.Join(stateDir, "holders", "ended")
	gateWaitExit(t, dir)
	gateWaitLockFree(t, dir)

	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate: %v", err)
	}
	if result.Exit != 3 || !strings.Contains(result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the gate's exit 3 and its output", result)
	}
	if result.Holder != dir {
		t.Fatalf("Holder = %q, want %q", result.Holder, dir)
	}
	// The gate needs no new grant: the second Acquire reclaims the grant it held, naming its holder, and ends it.
	requests := pools.requested()
	if len(requests) != 2 {
		t.Fatalf("Acquire was called %d times, want 2: the run and the reclaim that ends its grant", len(requests))
	}
	if got := requests[1]; got.GrantID != "grant-1" || got.Holder != dir {
		t.Fatalf(
			"second Acquire = grant %q holder %q, want a reclaim of grant-1 naming %s",
			got.GrantID,
			got.Holder,
			dir,
		)
	}
	if !pools.ended("grant-1") {
		t.Fatal("the reclaimed grant-1 is still held after readoptGrantedGate returned, want it ended")
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

func TestGateReadoptOfStoppedGateRunsItOnce(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	pools := &fakeGatePools{}
	run := gateRun{
		Host: gateTestHost(),
		Argv: []string{
			"/bin/sh",
			"-c",
			`n=$(cat "$COUNTER" 2>/dev/null || echo 0); n=$((n + 1)); echo $n > "$COUNTER.tmp"; mv "$COUNTER.tmp" "$COUNTER"; ` +
				`if [ $n -eq 1 ]; then sleep 60; fi; echo done; exit 3`,
		},
		Dir:      t.TempDir(),
		Limit:    time.Minute,
		Name:     "stopped",
		StateDir: stateDir,
		Environ:  gateEnv("COUNTER=" + counter),
	}
	gateDetachedRun(t, pools, run, counter)
	dir := filepath.Join(stateDir, "holders", "stopped")
	if err := holder.Stop(t.Context(), dir); err != nil {
		t.Fatalf("stop the detached holder: %v", err)
	}

	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate: %v", err)
	}
	if result.Exit != 3 || !strings.Contains(result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the rerun's exit 3 and its output", result)
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "2" {
		t.Fatalf("counter = %q, %v: want the gate started twice, once and its one rerun", data, err)
	}
	requests := pools.requested()
	if len(requests) != 2 {
		t.Fatalf("Acquire was called %d times, want 2", len(requests))
	}
	if requests[1].GrantID != "grant-1" {
		t.Fatalf("rerun GrantID = %q, want the stopped grant %q", requests[1].GrantID, "grant-1")
	}
}

func TestGateReadoptWithoutExitRecordIsLostAndRunsNothing(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(t.TempDir(), "started")
	pools := &fakeGatePools{}

	_, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), gateRun{
		Host:     gateTestHost(),
		Argv:     []string{"/bin/sh", "-c", `touch "$MARKER"`},
		Dir:      t.TempDir(),
		Limit:    time.Minute,
		Name:     "missing",
		StateDir: gateShortStateDir(t),
		Environ:  gateEnv("MARKER=" + marker),
	}, "grant-1")
	if !errors.Is(err, errGateLost) {
		t.Fatalf("err = %v, want errGateLost", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the gate ran although no record says how it ended")
	}
	if n := len(pools.requested()); n != 0 {
		t.Fatalf("Acquire was called %d times, want none", n)
	}
}

func TestGateReadoptRefusedReclaimEndsTheLiveGate(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	refused := errors.New("pools refused the reclaim")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "refused", counter, release)
	gateDetachedRun(t, pools, run, counter)
	pools.err = refused

	// grant-9 is a grant the pools no longer hold, so the reclaim is refused.
	_, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-9")
	if !errors.Is(err, errGateLost) {
		t.Fatalf("err = %v, want errGateLost", err)
	}
	if !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the pools' refusal", err)
	}
	dir := filepath.Join(stateDir, "holders", "refused")
	if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("holder directory %s after a refused reclaim: stat error %v, want not exist", dir, statErr)
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

// gateReclaimGonePools is the PoolCommands of a restart whose broker ends a gate's kept grant before the gate's reclaim
// reaches it: the first reclaim runs gone, which ends the gate's child and waits for its holder to end, and every
// reclaim is then refused with grants.ErrNoGrant, as a broker that ended the grant refuses it. A request that names no
// grant goes to the fakeGatePools.
type gateReclaimGonePools struct {
	*fakeGatePools
	gone func()
	once sync.Once

	reclaimMu sync.Mutex
	reclaims  []string
}

// Acquire runs gone once at the first reclaim, then refuses every reclaim with grants.ErrNoGrant.
func (p *gateReclaimGonePools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if req.GrantID == "" {
		return p.fakeGatePools.Acquire(ctx, req, send)
	}
	p.once.Do(p.gone)
	p.reclaimMu.Lock()
	p.reclaims = append(p.reclaims, req.GrantID)
	p.reclaimMu.Unlock()
	return fmt.Errorf("grant %s: %w", req.GrantID, grants.ErrNoGrant)
}

// reclaimed returns the grant ids the reclaims named, in order.
func (p *gateReclaimGonePools) reclaimed() []string {
	p.reclaimMu.Lock()
	defer p.reclaimMu.Unlock()
	return slices.Clone(p.reclaims)
}

// TestGateReadoptOfHolderThatEndsBeforeItsReclaimReturnsItsExitRecord re-adopts a gate whose holder is live when it is
// attached, and whose child ends before the reclaim of its grant reaches the broker, which has ended the grant by then,
// since neither its client nor its holder lives. The refused reclaim is read from the holder's exit record, as a gate
// that ended while detached is: the gate's exit and output are its result, it is not lost, and it ran once. The test
// waits on the holder's lock, which the kernel frees when the holder ends.
func TestGateReadoptOfHolderThatEndsBeforeItsReclaimReturnsItsExitRecord(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "reclaimgone", counter, release)
	gateDetachedRun(t, pools, run, counter)
	dir := filepath.Join(stateDir, "holders", "reclaimgone")
	racing := &gateReclaimGonePools{fakeGatePools: pools, gone: func() {
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Errorf("release the gate: %v", err)
			return
		}
		lock, err := os.OpenFile(filepath.Join(dir, holder.LockName), os.O_RDWR, 0o600)
		if err != nil {
			t.Errorf("open the holder's lock: %v", err)
			return
		}
		defer lock.Close()
		for {
			err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
			if !errors.Is(err, syscall.EINTR) {
				break
			}
		}
		if err != nil {
			t.Errorf("wait for the holder to end: %v", err)
		}
	}}

	result, err := readoptGrantedGate(t.Context(), racing, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate of a holder that ended before its reclaim: %v, want its exit record", err)
	}
	if result.Exit != 3 || !strings.Contains(result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the gate's exit 3 and its output", result)
	}
	if reclaimed := racing.reclaimed(); len(reclaimed) == 0 || reclaimed[0] != "grant-1" {
		t.Fatalf("reclaims = %q, want grant-1 reclaimed", reclaimed)
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

func TestGateReadoptOfUnattachableHolderStopsItAndIsLost(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "unattachable", counter, release)
	gateDetachedRun(t, pools, run, counter)
	dir := filepath.Join(stateDir, "holders", "unattachable")
	// The holder is alive, so its lock is held, but its socket is gone and no controller can attach to it.
	if err := os.Remove(filepath.Join(dir, holder.SocketName)); err != nil {
		t.Fatalf("remove the holder's socket: %v", err)
	}

	_, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if !errors.Is(err, errGateLost) {
		t.Fatalf("err = %v, want errGateLost", err)
	}
	if !errors.Is(err, holder.ErrUnattachable) {
		t.Fatalf("err = %v, want the attach failure", err)
	}
	if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("holder directory %s after an unattachable holder: stat error %v, want not exist", dir, statErr)
	}
	if n := len(pools.requested()); n != 1 {
		t.Fatalf("Acquire was called %d times, want 1: a lost gate reclaims no grant", n)
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

func TestGateReadoptOfEndingHolderReturnsItsExitRecord(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	release := filepath.Join(t.TempDir(), "release")
	pools := &fakeGatePools{}
	run := gateReadoptRun(t, stateDir, "ending", counter, release)
	gateDetachedRun(t, pools, run, counter)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the gate: %v", err)
	}
	dir := filepath.Join(stateDir, "holders", "ending")
	gateWaitExit(t, dir)
	// An ending holder has written its record and removed its socket, and still holds its lock. Holding the lock here,
	// once the holder has freed it, puts the directory in that state.
	lock := gateTakeLock(t, dir)
	t.Cleanup(func() {
		if closeErr := lock.Close(); closeErr != nil {
			t.Errorf("free the holder's lock: %v", closeErr)
		}
	})

	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate of an ending holder: %v, want its exit record", err)
	}
	if result.Exit != 3 || !strings.Contains(result.Stdout, "done\n") {
		t.Fatalf("result = %+v, want the gate's exit 3 and its output", result)
	}
	requests := pools.requested()
	if len(requests) != 2 || requests[1].GrantID != "grant-1" {
		t.Fatalf("Acquire requests = %d, want the run and a reclaim of grant-1 that ends it", len(requests))
	}
	if !pools.ended("grant-1") {
		t.Fatal("the reclaimed grant-1 is still held after readoptGrantedGate returned, want it ended")
	}
	data, err := os.ReadFile(counter)
	if err != nil || strings.TrimSpace(string(data)) != "1" {
		t.Fatalf("counter = %q, %v: want the gate started once", data, err)
	}
}

// TestGateReadoptOfHolderWhoseChildReachedNoExitIsLost: a holder whose record names no end of the gate, as one whose
// child never started writes, with code -1 and no signal, is lost: the gate does not run, nothing is requested, and the
// holder's directory is cleared.
func TestGateReadoptOfHolderWhoseChildReachedNoExitIsLost(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	marker := filepath.Join(t.TempDir(), "started")
	pools := &fakeGatePools{}
	run := gateRun{
		Host:     gateTestHost(),
		Argv:     []string{"/bin/sh", "-c", `touch "$MARKER"`},
		Dir:      t.TempDir(),
		Limit:    time.Minute,
		Name:     "unstarted",
		StateDir: stateDir,
		Environ:  gateEnv("MARKER=" + marker),
	}
	// A holder whose child never started left its spool and its record, and no lock. The record names no end of the gate.
	dir := filepath.Join(stateDir, "holders", "unstarted")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("create the holder directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout-00000000000000000000"), nil, 0o600); err != nil {
		t.Fatalf("write the spool: %v", err)
	}
	record := filepath.Join(dir, holder.ExitName)
	if err := holder.WriteExit(record, holder.Exit{Reason: holder.ReasonExited, Code: -1}); err != nil {
		t.Fatalf("write the exit record: %v", err)
	}
	if _, err := holder.OpenGone(dir, 0); err != nil {
		t.Fatalf("the fixture is not a holder's end: %v", err)
	}

	_, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if !errors.Is(err, errGateLost) {
		t.Fatalf("err = %v, want errGateLost", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the gate ran after its holder ended with no exit of the gate")
	}
	if n := len(pools.requested()); n != 0 {
		t.Fatalf("Acquire was called %d times, want none", n)
	}
	if _, statErr := os.Stat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("holder directory %s of a lost gate: stat error %v, want not exist", dir, statErr)
	}
}

func TestGateReadoptOfGateKilledAtItsLimitReturnsTimedOut(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	counter := filepath.Join(t.TempDir(), "counter")
	pools := &fakeGatePools{}
	limit := gateLimitFIFO(t)
	run := gateRun{
		Host:        gateTestHost(),
		Argv:        []string{"/bin/sh", "-c", `echo 1 > "$COUNTER.tmp"; mv "$COUNTER.tmp" "$COUNTER"; sleep 60`},
		Dir:         t.TempDir(),
		Limit:       time.Hour,
		limitSignal: limit,
		Name:        "limited",
		StateDir:    stateDir,
		Environ:     gateEnv("COUNTER=" + counter),
	}
	gateDetachedRun(t, pools, run, counter)
	// The gate is detached and its holder still runs, so the signal reaches the limit it is watching.
	gateSignalLimit(t, limit)
	dir := filepath.Join(stateDir, "holders", "limited")
	ended := gateWaitExit(t, dir)
	gateWaitLockFree(t, dir)
	if ended.Reason != holder.ReasonLimit {
		t.Fatalf("exit record reason = %q, want %q", ended.Reason, holder.ReasonLimit)
	}

	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate: %v", err)
	}
	if !result.TimedOut {
		t.Fatal("TimedOut = false for a gate killed at its limit")
	}
	if result.Holder != dir {
		t.Fatalf("Holder = %q, want %q", result.Holder, dir)
	}
	requests := pools.requested()
	if len(requests) != 2 || requests[1].GrantID != "grant-1" {
		t.Fatalf("Acquire requests = %d, want the run and a reclaim of grant-1 that ends it", len(requests))
	}
	if !pools.ended("grant-1") {
		t.Fatal("the reclaimed grant-1 is still held after readoptGrantedGate returned, want it ended")
	}
}

func TestGateReadoptErrorsWithoutPools(t *testing.T) {
	t.Parallel()
	marker := filepath.Join(t.TempDir(), "started")

	_, err := readoptGrantedGate(t.Context(), nil, gateGrantRequest(), gateRun{
		Host:     gateTestHost(),
		Argv:     []string{"/bin/sh", "-c", `touch "$MARKER"`},
		Dir:      t.TempDir(),
		Limit:    time.Minute,
		Name:     "nopools",
		StateDir: gateShortStateDir(t),
		Environ:  gateEnv("MARKER=" + marker),
	}, "grant-1")
	if !errors.Is(err, errGateNoPools) {
		t.Fatalf("err = %v, want errGateNoPools", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the gate ran without pools")
	}
}

func TestMergeGateReadoptStoppedWithIgnoredOutput(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	stepGitTestWrite(t, repo, ".git/info/exclude", "output\n")
	head := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	wt := filepath.Join(t.TempDir(), "merge")
	stepGitTestRun(t, repo, "worktree", "add", "--detach", wt, head)
	counter := filepath.Join(t.TempDir(), "started")
	pools := &fakeGatePools{}
	run := gateRun{
		Host:     gateTestHost(),
		Dir:      wt,
		Limit:    time.Minute,
		Name:     "stopped-merge",
		StateDir: gateShortStateDir(t),
		Gate:     "check",
		Environ:  gateEnv("COUNTER=" + counter),
		Argv: []string{
			"/bin/sh",
			"-c",
			`if [ -e "$COUNTER" ]; then test ! -e output; exit $?; fi; echo left >output; echo ready >"$COUNTER"; exec sleep 60`,
		},
		releaseFence: func(context.Context) (string, error) { return "", nil },
		checkout:     &mergeCheckout{repo: repo, path: wt},
	}
	run.Run.Revision = head
	gateDetachedRun(t, pools, run, counter)
	if err := holder.Stop(t.Context(), filepath.Join(run.StateDir, "holders", run.Name)); err != nil {
		t.Fatal(err)
	}
	// Recreate the state a new controller has from the stored check.
	run.checkout = &mergeCheckout{repo: repo, path: wt}
	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil || result.Exit != 0 {
		t.Fatalf("stopped holder lost valid relaunch: %v, exit %d", err, result.Exit)
	}
}

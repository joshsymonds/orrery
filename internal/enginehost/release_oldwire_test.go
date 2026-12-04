package enginehost

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
)

// oldWireHost is the Host a re-adoption test runs its gate on: this machine, with the calls that stop, clear or read
// the records of a holder noted in the order they are made.
type oldWireHost struct {
	hostexec.Host
	mu    sync.Mutex
	calls []string
}

// note records that call was made.
func (h *oldWireHost) note(call string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call)
}

// noted returns the calls made so far, in order.
func (h *oldWireHost) noted() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

// Stop notes the call and stops the holder as this machine does.
func (h *oldWireHost) Stop(ctx context.Context, dir string) error {
	h.note("Stop")
	return h.Host.Stop(ctx, dir)
}

// Clear notes the call and clears the holder's directory as this machine does.
func (h *oldWireHost) Clear(ctx context.Context, dir string) error {
	h.note("Clear")
	return h.Host.Clear(ctx, dir)
}

// ExitRecord notes the read of the holder's exit record as this machine reads it.
func (h *oldWireHost) ExitRecord(dir string) (hostexec.Exit, bool) {
	h.note("ExitRecord")
	return h.Host.ExitRecord(dir)
}

// KillLeftovers notes the call and kills the leftovers as this machine does.
func (h *oldWireHost) KillLeftovers(dir string) error {
	h.note("KillLeftovers")
	return h.Host.KillLeftovers(dir)
}

// TestHolderWireProtobufReleaseStepRerun checks a release command step whose gate is re-adopted while its holder is
// live at another wire version. The holder is stopped by signal with its child, and nothing reads its records before
// that. The gate then runs again from its start on the grant it held, and the step's check, which holds by then,
// records the step as met: the rerun exits 0 and does not run the step's command.
func TestHolderWireProtobufReleaseStepRerun(t *testing.T) {
	t.Parallel()
	stateDir := gateShortStateDir(t)
	repo := stepGitTestRepo(t)
	started := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")
	marker := filepath.Join(t.TempDir(), "marker")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	// The step's check is `test -e marker`, so it does not hold until marker exists. Its run marks the gate started and
	// then waits for release, so the holder is live while the test acts on it.
	script := fmt.Sprintf(`echo running > '%s'; until [ -e '%s' ]; do sleep 0.01; done; touch '%s'`,
		started, release, marker)
	host := &oldWireHost{Host: gateTestHost()}
	run := gateRun{
		Host: host,
		Argv: []string{
			hostexec.Orrery, releasestep.Command, releasestep.KindCommand, "-candidate", "HEAD",
			"-check=test", "-check=-e", "-check=" + marker, "--", "/bin/sh", "-c", script,
		},
		Dir:      repo,
		Limit:    time.Minute,
		Name:     "oldwire-release",
		StateDir: stateDir,
		Environ:  gateEnv(),
	}
	pools := &fakeGatePools{}
	gateDetachedRun(t, pools, run, started)

	dir := filepath.Join(stateDir, "holders", "oldwire-release")
	pids, err := holder.ReadPids(dir)
	if err != nil {
		t.Fatalf("read the holder's pids before it is of another wire: %v", err)
	}
	// The holder is live and holds its lock, and its wire file now names version 1, so it cannot be attached.
	if err = os.WriteFile(filepath.Join(dir, holder.WireName), []byte("1"), 0o600); err != nil {
		t.Fatalf("write the holder's wire file: %v", err)
	}
	// The step's postcondition comes true while its holder runs, so the rerun's check holds.
	if err = os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatalf("make the postcondition hold: %v", err)
	}

	result, err := readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
	if err != nil {
		t.Fatalf("readoptGrantedGate of a release step whose holder is of another wire: %v, want its rerun's exit", err)
	}
	if result.Exit != 0 {
		t.Fatalf("exit = %d, want 0: the check holds, so the step is met", result.Exit)
	}
	if !strings.Contains(result.Stdout, "the postcondition held, so run was not run") {
		t.Fatalf("stdout = %q, want the check that holds, so the step's run is not run", result.Stdout)
	}
	if calls := host.noted(); len(calls) == 0 || calls[0] != "Clear" {
		t.Fatalf("host calls = %v, want the holder cleared before any call reads its records", calls)
	}
	for _, proc := range []struct {
		pid   int
		start string
	}{{pids.Holder, pids.HolderStart}, {pids.Child, pids.ChildStart}} {
		running, runErr := holder.Running(proc.pid, proc.start)
		if runErr != nil {
			t.Fatalf("inspect process %d of the old holder: %v", proc.pid, runErr)
		}
		if running {
			t.Fatalf("process %d of the old holder still runs, want it stopped by signal", proc.pid)
		}
	}
	requests := pools.requested()
	if len(requests) != 2 || requests[1].GrantID != "grant-1" {
		t.Fatalf("Acquire requests = %d, want the run and a rerun on grant-1", len(requests))
	}
}

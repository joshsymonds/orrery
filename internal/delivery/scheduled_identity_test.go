package delivery

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestScheduledRecoveryWithoutCapacity(t *testing.T) {
	t.Setenv("ORRERY_PROC", t.TempDir())
	state := t.TempDir()
	q := &wire.CommandWork{Operation: sampleCommand, Execution: "check"}
	if _, err := NodeCommand(t.Context(), state, "", q); err == nil {
		t.Fatal("missing proc data accepted for admission")
	}
	q.Directory = "identity"
	answer, err := NodeCommand(t.Context(), state, "", q)
	if err != nil {
		t.Fatal(err)
	}
	s := answer.Sample
	if s.GetBoot() != bootID() || s.Root != sourceID(filepath.Join(state, "delivery")) ||
		s.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Fatal(answer)
	}
}

// Acknowledged work on a prior boot may still have an intact receipt.
// Refuse full samples after enrollment and require real fenced controls.
func TestScheduledRecoverAndStopWithoutScan(t *testing.T) {
	f := newCaptureFixture(t)
	var enrolled, waited, stopped, cleaned atomic.Bool
	var originalRoot string
	checkControl := func(q *wire.CommandWork) {
		t.Helper()
		a := q.Request.GetAttempt()
		p := a.GetPlacement()
		if q.Execution != "run" || q.Request.GetRootId() != originalRoot ||
			a.GetExecution() != "run" || a.GetHost() != "builder" ||
			p.GetHost() != "builder" || p.GetBoot() != "original" || p.GetFence() != 7 {
			t.Errorf("%v lost original placement (root %q): %v", q.Operation, originalRoot, q)
		}
	}
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if !enrolled.Load() {
			return idleNode(ctx, root, scope, q)
		}
		switch q.Operation {
		case sampleCommand:
			if q.Directory != identityOnly {
				return nil, errors.New("capacity unavailable")
			}
		case waitCommand:
			checkControl(q)
			waited.Store(true)
		case cancelCommand:
			checkControl(q)
			stopped.Store(true)
		case cleanCommand:
			checkControl(q)
			cleaned.Store(true)
		case reserveCommand:
		default:
			return nil, errors.New("unexpected launch")
		}
		return NodeCommand(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 2, MemoryMib: 512})
	ctx := t.Context()
	member, err := f.member(ctx, "builder")
	if err != nil {
		t.Fatal(err)
	}
	target, err := f.target("builder")
	if err != nil {
		t.Fatal(err)
	}
	originalRoot = member.Target.Root
	enrolled.Store(true)
	answer, err := target.send(ctx, &wire.CommandWork{Operation: reserveCommand, Execution: "run"})
	if err != nil {
		t.Fatal(err)
	}
	j := dispatchJob()
	j.Root, j.RootID, j.OnNode, j.Disposable = answer.Root, member.Target.Root, true, true
	j.Dir = filepath.Join(j.spool(), "work", "checkout")
	receipt := &receipt{Execution: "run", Acknowledged: 123, Boot: "original", Fence: 7, Ended: 124}
	for name, value := range map[string]any{"request": j, "launch": int64(123), receiptFile: receipt} {
		if err = persist(filepath.Join(j.spool(), name), value); err != nil {
			t.Fatal(err)
		}
	}
	flight := &flight{Target: member.Target, Launch: "run/7", Reservation: fleet.Reservation{
		Host:    "builder",
		Boot:    "original",
		Request: fleet.Request{ID: "run"},
		Ticket:  fleet.Ticket{Request: "run", Fence: 7},
	}}
	flight.Target.Boot = "original"
	dir := t.TempDir()
	if err = persist(filepath.Join(dir, flightFile), flight); err != nil {
		t.Fatal(err)
	}
	result, err := f.followScheduled(ctx, dir, j, target)
	if err != nil || !waited.Load() || result == nil || result.Ended != 124 || result.Acknowledged != 123 {
		t.Fatal(result, err)
	}
	if err = f.cleanupScheduled(ctx, flight, true); err != nil || !stopped.Load() || !cleaned.Load() {
		t.Fatal("stop or clean failed", err)
	}
}

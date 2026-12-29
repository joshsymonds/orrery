package delivery

import (
	"context"
	"errors"

	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The agents use real command spools and workers. Capacity belongs to the
// fixture so outside load cannot decide when a reservation opens.
func idleNode(ctx context.Context, stateDir, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
	if q.Operation != sampleCommand {
		return NodeCommand(ctx, stateDir, scope, q)
	}
	root := filepath.Join(stateDir, "delivery")
	if err := holder.PrepareDir(root); err != nil {
		return nil, errors.Join(err)
	}
	sample := &wire.CommandSample{
		AvailableStorageBytes: 1 << 30,
		Boot:                  bootID(),
		Root:                  sourceID(root),
		Platform:              runtime.GOOS + "/" + runtime.GOARCH,
	}
	return &wire.CommandAnswer{Root: root, Sample: sample}, nil
}

func (f *captureFixture) scheduledHost(t *testing.T, opts fleettest.Options, hosts ...*v1.FleetHost) {
	t.Helper()
	names := make([]string, 0, len(hosts))
	p := &v1.SchedulingPolicy{BudgetMicros: new(int64(1000000000))}
	for _, h := range hosts {
		names = append(names, h.Name)
		p.Hosts = append(p.Hosts, &v1.HostGrant{Host: h.Name})
	}
	nodes := fleettest.StartHosts(t, opts, names...)
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	s.Reviews = nil
	if err := f.configure(t.Context(), s, &v1.ProjectRecipe{Activate: hostTools, Scheduling: p}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		if err := f.changeFleet(
			t.Context(),
			&v1.FleetRequest{OperationId: h.Name, Action: &v1.FleetRequest_Enroll{Enroll: h}},
		); err != nil {
			t.Fatal(err)
		}
	}
}

// Only committed Design changes and fleet notifications drive the command.
func (f *captureFixture) advanceUntil(t *testing.T, barrier <-chan struct{}, ready func(*state) bool) *state {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	for {
		s := f.state(t)
		if err := f.advance(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if ready != nil && ready(s) {
			return s
		}
		select {
		case <-barrier:
			return s
		case <-guard:
			t.Fatalf("no wake: %v", s.Attempts)
		case <-f.wake:
		}
	}
}

func (f *captureFixture) planning(t *testing.T) func() {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	c := f.Controller

	c.startFleet(ctx)
	end := func() { stop(); c.Wait() }
	t.Cleanup(end)
	return end
}

func TestCancelEndsASilentTransfer(t *testing.T) {
	f := newCaptureFixture(t)
	blocked := make(chan struct{})
	var first atomic.Bool
	f.scheduledHost(
		t,
		fleettest.Options{
			RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
				if q.Operation == reserveCommand {
					if first.CompareAndSwap(false, true) {
						close(blocked)
					}
					<-ctx.Done()
					return nil, errors.Join(ctx.Err())
				}
				return idleNode(ctx, root, scope, q)
			},
		},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192, HourlyMicros: 3600000},
	)
	f.planning(t)
	ctx := t.Context()
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"cancel",
		&v1.Capture{Argv: []string{"sh", "-c", "touch " + f.runs}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
	); err != nil {
		t.Fatal(err)
	}
	f.advanceUntil(t, blocked, nil)
	s := f.state(t)
	if err := s.stopAttempt(s.invocation(engineer), "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	a := f.advanceUntil(t, nil, func(s *state) bool { return s.attempt("cancel").Ended != 0 && s.attempt("cancel").Placement.Cleaned }).
		attempt("cancel")
	got, err := f.fleetView(ctx)
	if _, statErr := os.Stat(
		f.runs,
	); !errors.Is(statErr, os.ErrNotExist) || err != nil || a.Placement.Launches != 0 || a.Status.Phase != stopped || got.Launches != 0 || got.CostMicros != 0 ||
		got.Hosts[0].ReservedCpus != 0 {
		t.Fatal(a, got, err, statErr)
	}
}

func TestScheduledTerminalBeforeReply(t *testing.T) {
	f := newCaptureFixture(t)
	written := make(chan struct{})
	var lost atomic.Bool
	f.scheduledHost(
		t,
		fleettest.Options{
			RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
				a, err := idleNode(ctx, root, scope, q)
				if err == nil && a.Receipt != nil && lost.CompareAndSwap(false, true) {
					close(written)
					<-ctx.Done()
					return nil, errors.Join(ctx.Err())
				}
				return a, err
			},
		},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192, HourlyMicros: 3600000},
	)
	end := f.planning(t)
	ctx := t.Context()
	f.shell(t, "echo selected >edit; echo private >note")
	q := &v1.Capture{
		Argv:     []string{"sh", "-ec", "echo once >>" + f.runs + "; test ! -e note; cat edit"},
		Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512, Edits: []string{"edit"}, Selected: true},
	}
	if _, err := f.capture(ctx, f.Controller, engineer, "terminal", q); err != nil {
		t.Fatal(err)
	}
	f.advanceUntil(t, written, nil)
	end()
	steps := f.steps
	f.Controller = f.restarted()
	f.steps = steps
	f.planning(t)
	s := f.advanceUntil(
		t,
		nil,
		func(s *state) bool { a := s.attempt("terminal"); return a.Ended != 0 && a.Placement.Cleaned },
	)
	a := s.attempt("terminal")
	got, err := f.fleetView(ctx)
	data, failure := os.ReadFile(f.runs)
	if err != nil || failure != nil || string(data) != "once\n" || a.Placement.Excluded != 1 || got.Launches != 1 ||
		got.CostMicros <= 0 ||
		a.Placement.Launches != 1 ||
		strings.TrimSpace(f.recorded(t, "terminal").Evidence.Text) != "selected" {
		t.Fatal(a, got, err, failure, string(data))
	}
}

// All three requests exist before either host is open. Hold test and train
// at their probes so neither can give back capacity before the assertions.
func TestScheduledPacking(t *testing.T) {
	for _, order := range [][]string{{"test", "train"}, {"train", "test"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			f := newCaptureFixture(t)
			packed, release := make(chan struct{}), make(chan struct{})
			var small string // published by closing packed
			f.scheduledHost(
				t,
				fleettest.Options{
					RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
						if q.Operation == probeCommand {
							select {
							case <-ctx.Done():
								return nil, errors.Join(ctx.Err())
							case <-packed:
							}
							if q.Execution == small {
								return idleNode(ctx, root, scope, q)
							}
							select {
							case <-ctx.Done():
								return nil, errors.Join(ctx.Err())
							case <-release:
							}
						}
						return idleNode(ctx, root, scope, q)
					},
				},
				&v1.FleetHost{Name: "alpha", Cpus: 8, MemoryMib: 16384, Devices: []string{"gpu"}},
				&v1.FleetHost{Name: "beta", Cpus: 4, MemoryMib: 8192},
			)
			ctx := t.Context()
			needs := map[string]*v1.Schedule{
				"test":  {Cpus: 4, MemoryMib: 8192},
				"train": {Cpus: 6, MemoryMib: 12288, Devices: []string{"gpu"}},
				"small": {Cpus: 2, MemoryMib: 4096},
				"quiet": {Cpus: 2, MemoryMib: 4096, Quiet: true},
			}
			submit := func(id string) {
				t.Helper()
				if _, err := f.capture(
					ctx,
					f.Controller,
					engineer,
					id,
					&v1.Capture{Argv: []string{"echo", id}, Schedule: needs[id]},
				); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range order {
				submit(id)
			}
			submit("small")
			if err := f.advance(ctx, f.state(t)); err != nil {
				t.Fatal(err)
			}
			if snap, err := f.ledger.Snapshot(ctx); err != nil || len(snap.Queue) != 3 || len(snap.Live) != 0 {
				t.Fatal(err, snap)
			}
			f.planning(t)
			s := f.advanceUntil(t, nil, func(s *state) bool {
				return s.attempt("test").Host != "" && s.attempt("train").Host != "" && s.attempt("small").Host != ""
			})
			if s.attempt("test").Host != "beta" || s.attempt("train").Host != "alpha" ||
				s.attempt("small").Host != "alpha" {
				t.Fatal(s.Attempts)
			}
			if order[0] == "train" {
				return // planning cleanup cancels the blocked probes.
			}
			// Finish just small, leaving exactly the requested resources free
			// on alpha. Only exclusivity should prevent the next start there.
			small = s.attempt("small").Execution
			close(packed)
			f.advanceUntil(t, nil, func(s *state) bool { return s.attempt("small").Placement.Cleaned })
			submit("quiet")
			waiting := f.advanceUntil(t, nil, func(s *state) bool {
				a := s.attempt("quiet")
				return a.Started != 0 || strings.Contains(a.Placement.Reason, "quiet")
			})
			quiet := waiting.attempt("quiet")
			if quiet.Started != 0 || quiet.Placement.NextWake == 0 ||
				!strings.Contains(quiet.Placement.Reason, "alpha") {
				t.Fatal(quiet)
			}
			// Both hosts are occupied. Recheck the structured refusal while
			// the probes still hold them, since beta also reports quiet.
			round, err := f.ledger.Schedule(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(round.Decisions, func(d fleet.Decision) bool {
				return d.Request == quiet.Execution && slices.ContainsFunc(d.Reasons, func(r fleet.Reason) bool {
					return r.Host == "alpha" && r.Code == fleet.ReasonQuiet
				})
			}) {
				t.Fatalf("missing quiet refusal on alpha: %+v", round.Decisions)
			}
			close(release)
			done := f.advanceUntil(t, nil, allCleaned)
			for _, a := range done.Attempts {
				if a.Status.Phase != passed || a.Placement.Launches != 1 || a.Placement.QueueMillis <= 0 ||
					a.Placement.RunMillis <= 0 {
					t.Error(a)
				}
			}
		})
	}
}

func allCleaned(s *state) bool {
	for _, a := range s.Attempts {
		if a.Ended == 0 || !a.Placement.Cleaned {
			return false
		}
	}
	return true
}

func TestRevisedLimitsDoNotInheritPeakDemand(t *testing.T) {
	f := newCaptureFixture(t)
	s := f.state(t)
	s.Reviews = nil
	if err := f.configure(t.Context(), s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	workload := func(id string, memory int64) string {
		t.Helper()
		needs := &v1.Schedule{
			Cpus:         2,
			MemoryMib:    memory,
			Platform:     "linux/arm64",
			Capabilities: []string{"tool"},
			Isolation:    "runner",
		}
		if _, err := f.capture(
			t.Context(),
			f.Controller,
			engineer,
			id,
			&v1.Capture{Schedule: needs, Argv: []string{"true"}},
		); err != nil {
			t.Fatal(err)
		}
		o, err := readRecord[order](f.spool(f.state(t).attempt(id)), orderFile)
		if err != nil || o.Request.Platform != needs.Platform || o.Request.Isolation != needs.Isolation ||
			o.Request.Capabilities[0] != "tool" {
			t.Fatal(err, o)
		}
		return o.Request.Workload
	}
	large, revised := workload("large", 12288), workload("revised", 4096)
	if repeat := workload("repeat", 4096); revised == "" || repeat != revised {
		t.Errorf("equivalent work has keys %q and %q", revised, repeat)
	}
	if large == revised {
		t.Fatal("unrelated measurements could exclude a host")
	}
}

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

var errNotApproved = errors.New("not approved")

type fakeActivity struct {
	acquired, read, recovered int
	acquire                   func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, error)
	reading                   func(context.Context, fleettransport.ActivityLease) (fleettransport.ActivityReading, error)
	recover                   func(
		context.Context,
		fleettransport.ActivityIdentity,
	) (fleettransport.ActivityLease, bool, error)
	releases []fleettransport.ActivityLease
}

func (f *fakeActivity) Acquire(
	ctx context.Context,
	want fleettransport.ActivityIdentity,
) (fleettransport.ActivityLease, error) {
	f.acquired++
	return f.acquire(ctx, want)
}

func (f *fakeActivity) Read(
	ctx context.Context,
	lease fleettransport.ActivityLease,
) (fleettransport.ActivityReading, error) {
	f.read++
	return f.reading(ctx, lease)
}

func (f *fakeActivity) Release(_ context.Context, lease fleettransport.ActivityLease) error {
	f.releases = append(f.releases, lease)
	return nil
}

func (f *fakeActivity) Recover(
	ctx context.Context,
	want fleettransport.ActivityIdentity,
) (fleettransport.ActivityLease, bool, error) {
	f.recovered++
	return f.recover(ctx, want)
}

func TestFleetR12_ExercisePorts(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(10, 0)
	target := fleetproof.Intervention{
		Occurrence:     fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "workload", RequestID: "request"},
		InterventionID: "intervention", FenceID: "fence", LeaseID: "lease", GrantID: "grant",
		HolderID: "holder", AttemptID: "attempt", InstanceID: "i-owned",
		Machine: &fv.FleetMachine{MachineId: "machine", Incarnation: "us-west-2/i-owned"},
	}
	want, ok := enginehost.ProofActivityIdentity(target)
	if !ok {
		t.Fatal("complete target has no activity identity")
	}
	held := fleettransport.ActivityLease{Identity: want, BootID: "boot", Generation: 1, Connection: 1}
	reading := func(lease fleettransport.ActivityLease, interrupt bool) fleettransport.ActivityReading {
		return fleettransport.ActivityReading{
			BootID: "boot", Generation: lease.Generation, Connection: lease.Connection,
			ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true,
			Running: []fleettransport.ActivityIdentity{want}, Complete: true, CollectionClear: true,
			Decision: fleettransport.ActivityDecision{
				OperatorID: "operator", ApprovalID: "approval", Interrupt: interrupt, Disposable: true, Generation: 1,
			},
		}
	}
	type scenario struct {
		exclusion *fakeActivity
		operator  int
		effects   int
	}
	// build returns the exercise binding over a fresh fake; the operator fence
	// reads the controller's approval exactly as the existing fence does.
	build := func(
		t *testing.T,
		s *scenario,
		f *fakeActivity,
		interrupt bool,
	) (ExercisePorts, enginehost.ProofOperatorFence) {
		t.Helper()
		s.exclusion = f
		operator := func(
			_ context.Context,
			_ fleetproof.Intervention,
			callback func(enginehost.ProofOperatorRead) error,
		) error {
			s.operator++
			return callback(func(
				context.Context,
			) (enginehost.ProofInterventionApproval, enginehost.ProofActivity, error) {
				approval := enginehost.ProofInterventionApproval{
					Target:     target,
					Freshness:  fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true},
					OperatorID: "operator", ApprovalID: "approval", Approved: interrupt, Disposable: true,
				}
				return approval, enginehost.ProofActivity{
					Freshness: fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Minute), Authenticated: true},
					Running:   []fleet.AttemptFence{},
					Complete:  true, CollectionClear: true,
				}, nil
			})
		}
		ports := ExercisePorts{Exclusion: f, Operator: operator, Now: func() time.Time { return now }}
		fence, err := ports.Fence()
		if err != nil {
			t.Fatal(err)
		}
		return ports, fence
	}
	// effect is the single guarded operation: it runs only on an approved read.
	effect := func(s *scenario) func(enginehost.ProofOperatorRead) error {
		return func(read enginehost.ProofOperatorRead) error {
			approval, _, err := read(ctx)
			if err != nil {
				return err
			}
			if !approval.Approved {
				return errNotApproved
			}
			s.effects++
			return nil
		}
	}
	healthy := func() *fakeActivity {
		return &fakeActivity{
			acquire: func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, error) {
				return held, nil
			},
			reading: func(_ context.Context, lease fleettransport.ActivityLease) (fleettransport.ActivityReading, error) {
				return reading(lease, true), nil
			},
		}
	}

	t.Run("missing", func(t *testing.T) {
		var s scenario
		if _, err := (ExercisePorts{}).Fence(); err == nil {
			t.Fatal("accepted zero ports")
		}
		f := healthy()
		countingOperator := func(
			context.Context,
			fleetproof.Intervention,
			func(enginehost.ProofOperatorRead) error,
		) error {
			s.operator++
			return nil
		}
		if _, err := (ExercisePorts{Exclusion: f, Operator: countingOperator}).Fence(); err == nil {
			t.Fatal("accepted missing clock")
		}
		nilOperator := func(
			context.Context,
			fleetproof.Intervention,
			func(enginehost.ProofOperatorRead) error,
		) error {
			return nil
		}
		if _, err := (ExercisePorts{Operator: nilOperator, Now: func() time.Time { return now }}).Fence(); err == nil {
			t.Fatal("accepted missing exclusion")
		}
		if f.acquired != 0 || s.operator != 0 {
			t.Fatal("missing ports touched the destination or operator")
		}
	})
	t.Run("no-effect", func(t *testing.T) {
		var s scenario
		f := healthy()
		_, fence := build(t, &s, f, true)
		if f.acquired != 0 || s.operator != 0 || s.effects != 0 {
			t.Fatal("construction acquired exclusion or ran an effect")
		}
		_ = fence
	})
	t.Run("current", func(t *testing.T) {
		var s scenario
		f := healthy()
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); err != nil {
			t.Fatal(err)
		}
		if s.effects != 1 || f.acquired != 1 || len(f.releases) != 1 || f.releases[0] != held {
			t.Fatalf("effects=%d acquired=%d releases=%v", s.effects, f.acquired, f.releases)
		}
	})
	t.Run("ready-not-interrupt", func(t *testing.T) {
		var s scenario
		f := healthy()
		f.reading = func(_ context.Context, lease fleettransport.ActivityLease) (fleettransport.ActivityReading, error) {
			return reading(lease, false), nil
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); !errors.Is(err, errNotApproved) {
			t.Fatalf("readiness granted interrupt: %v", err)
		}
		if s.effects != 0 || len(f.releases) != 1 {
			t.Fatal("readiness reached the effect or leaked the lease")
		}
	})
	t.Run("wrong-target", func(t *testing.T) {
		var s scenario
		f := healthy()
		wrong := held
		wrong.Identity.RequestID = "other"
		f.acquire = func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, error) {
			return wrong, nil
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); !errors.Is(err, fleettransport.ErrActivityRefused) {
			t.Fatalf("foreign lease accepted: %v", err)
		}
		if s.effects != 0 || len(f.releases) != 1 || f.releases[0] != wrong {
			t.Fatal("foreign lease was not refused and released")
		}
	})
	t.Run("stale-generation", func(t *testing.T) {
		var s scenario
		f := healthy()
		f.reading = func(_ context.Context, lease fleettransport.ActivityLease) (fleettransport.ActivityReading, error) {
			stale := reading(lease, true)
			stale.Generation++
			return stale, nil
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); !errors.Is(err, fleettransport.ErrActivityStale) {
			t.Fatalf("stale generation accepted: %v", err)
		}
		if s.effects != 0 || len(f.releases) != 1 {
			t.Fatal("stale generation reached the effect or leaked the lease")
		}
	})
	t.Run("lost-exclusion", func(t *testing.T) {
		var s scenario
		f := healthy()
		f.acquire = func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, error) {
			return fleettransport.ActivityLease{}, fleettransport.ErrActivityLost
		}
		f.recover = func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, bool, error) {
			return fleettransport.ActivityLease{}, false, nil
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); !errors.Is(err, fleettransport.ErrActivityLost) {
			t.Fatalf("unrecovered lost exclusion accepted: %v", err)
		}
		if s.effects != 0 || f.recovered != 1 || len(f.releases) != 0 {
			t.Fatal("lost exclusion ran an effect, skipped recovery or released a lease it never held")
		}
	})
	t.Run("recovered", func(t *testing.T) {
		var s scenario
		f := healthy()
		f.acquire = func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, error) {
			return fleettransport.ActivityLease{}, fleettransport.ErrActivityLost
		}
		f.recover = func(context.Context, fleettransport.ActivityIdentity) (fleettransport.ActivityLease, bool, error) {
			return held, true, nil
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); err != nil {
			t.Fatal(err)
		}
		if s.effects != 1 || len(f.releases) != 1 || f.releases[0] != held {
			t.Fatal("recovered lease was not used and released")
		}
	})
	t.Run("lost-reading", func(t *testing.T) {
		var s scenario
		f := healthy()
		f.reading = func(context.Context, fleettransport.ActivityLease) (fleettransport.ActivityReading, error) {
			return fleettransport.ActivityReading{}, fleettransport.ErrActivityLost
		}
		_, fence := build(t, &s, f, true)
		if err := fence(ctx, target, effect(&s)); !errors.Is(err, fleettransport.ErrActivityLost) {
			t.Fatalf("lost reading accepted: %v", err)
		}
		if s.effects != 0 || len(f.releases) != 1 {
			t.Fatal("lost reading ran an effect or kept the lease")
		}
	})
}

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// coldFixture supplies every seam from memory with a fixed clock. Its counters
// separate the local journal reads from the remote origin and pin reads.
type coldFixture struct {
	now       time.Time
	head      coldHead
	origin    coldOrigin
	pin       fleetinstall.LaunchPin
	fresh     func(call int) error
	settleErr error
	heads     int
	freshes   int
	origins   int
	pins      int
	boundPin  fleetinstall.LaunchPin
	events    []string
}

// coldLife counts every lifecycle call. Its acquire hands out a release that
// counts its own calls, so ownership can be observed from outside the port.
type coldLife struct {
	starts, refreshes, acquires, cancels, joins, released int
	acquireErr                                            error
	nilRelease                                            bool
}

func (l *coldLife) lifecycle() coldLifecycle {
	return coldLifecycle{
		Start:   func(context.Context) error { l.starts++; return nil },
		Refresh: func(context.Context) error { l.refreshes++; return nil },
		Acquire: func(context.Context, fleetinstall.PremeasureIdentity) (func(), error) {
			l.acquires++
			if l.acquireErr != nil {
				return nil, l.acquireErr
			}
			if l.nilRelease {
				return nil, nil
			}
			return func() { l.released++ }, nil
		},
		Cancel: func() { l.cancels++ },
		Join:   func(context.Context) error { l.joins++; return nil },
	}
}

// calls counts every lifecycle call that Start, Refresh, Acquire, Cancel or Join
// could make. Construction must leave it at zero.
func (l *coldLife) calls() int {
	return l.starts + l.refreshes + l.acquires + l.cancels + l.joins
}

func newColdFixture(want fleetinstall.PremeasureIdentity) *coldFixture {
	return &coldFixture{
		now:    time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC),
		head:   coldHead{Identity: want},
		origin: coldOrigin{Machine: "m-0abc", KernelBoot: "boot-1", Incarnation: "us-east-1/i-0abc"},
		pin: fleetinstall.LaunchPin{
			Operation: want.LaunchOperation, Region: want.Region, Instance: want.Instance, Name: want.Name,
			Key: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5",
		},
	}
}

func coldWant() fleetinstall.PremeasureIdentity {
	return fleetinstall.PremeasureIdentity{
		Slot: "protected", Class: "spot", Launcher: "private", JournalRevision: 7, Generation: 3,
		LaunchOperation: "launch-3", Region: "us-east-1", Instance: "i-0abc", Name: "lab-spot",
	}
}

func (f *coldFixture) seams() coldSeams {
	return coldSeams{
		Head: func(context.Context) (coldHead, error) { f.heads++; return f.head, nil },
		Fresh: func(context.Context, fleetinstall.PremeasureIdentity) (fleet.Freshness, error) {
			f.freshes++
			if f.fresh != nil {
				if err := f.fresh(f.freshes); err != nil {
					return fleet.Freshness{}, err
				}
			}
			return fleet.Freshness{ObservedAt: f.now, ValidUntil: f.now.Add(time.Hour), Authenticated: true}, nil
		},
		Origin: func(
			_ context.Context,
			_ fleetinstall.PremeasureIdentity,
			pin fleetinstall.LaunchPin,
		) (coldOrigin, error) {
			f.origins++
			f.boundPin = pin
			return f.origin, nil
		},
		Pin: func(context.Context, fleetinstall.PremeasureIdentity) (fleetinstall.LaunchPin, error) {
			f.pins++
			return f.pin, nil
		},
		Now: func() time.Time { return f.now },
	}
}

func (f *coldFixture) handoff() coldHandoff {
	return coldHandoff{
		Stage: func(context.Context, fleetinstall.PremeasureObservation) error {
			f.events = append(f.events, "stage")
			return nil
		},
		Settle: func(context.Context, fleetinstall.PremeasureObservation) error {
			f.events = append(f.events, "settle")
			return f.settleErr
		},
		Notify: func(context.Context, fleetinstall.PremeasureObservation) error {
			f.events = append(f.events, "notify")
			return nil
		},
	}
}

// remote counts the reads that leave the controller: origin and launcher pin.
func (f *coldFixture) remote() int { return f.origins + f.pins }

func TestFleetR9_ColdPorts(t *testing.T) {
	want := coldWant()

	t.Run("passive-construction", func(t *testing.T) {
		fx := newColdFixture(want)
		life := &coldLife{}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatalf("construct cold ports: %v", err)
		}
		service, err := newColdService(ports, life.lifecycle())
		if err != nil {
			t.Fatalf("construct cold service: %v", err)
		}
		if service.ports.seams.Head == nil || fx.heads+fx.freshes+fx.remote() != 0 || len(fx.events) != 0 {
			t.Fatal("construction contacted journal, origin, pin or installation")
		}
		if life.calls() != 0 {
			t.Fatalf("construction ran lifecycle seams: %d calls", life.calls())
		}
	})

	t.Run("absent-port", func(t *testing.T) {
		fx := newColdFixture(want)
		missingOrigin := fx.seams()
		missingOrigin.Origin = nil
		if _, err := newColdPorts(missingOrigin, fx.handoff()); !errors.Is(err, errColdPort) {
			t.Fatalf("absent origin accepted: %v", err)
		}
		missingNotify := fx.handoff()
		missingNotify.Notify = nil
		if _, err := newColdPorts(fx.seams(), missingNotify); !errors.Is(err, errColdPort) {
			t.Fatalf("absent notification accepted: %v", err)
		}
		if _, err := (coldPorts{}).Measure(t.Context(), want); !errors.Is(err, errColdPort) {
			t.Fatalf("zero ports measured: %v", err)
		}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		for name, life := range map[string]func(*coldLifecycle){
			"start":   func(l *coldLifecycle) { l.Start = nil },
			"refresh": func(l *coldLifecycle) { l.Refresh = nil },
			"acquire": func(l *coldLifecycle) { l.Acquire = nil },
			"cancel":  func(l *coldLifecycle) { l.Cancel = nil },
			"join":    func(l *coldLifecycle) { l.Join = nil },
		} {
			seam := (&coldLife{}).lifecycle()
			life(&seam)
			if _, err := newColdService(ports, seam); !errors.Is(err, errColdPort) {
				t.Fatalf("absent lifecycle %s accepted: %v", name, err)
			}
		}
		if _, err := newColdService(coldPorts{}, (&coldLife{}).lifecycle()); !errors.Is(err, errColdPort) {
			t.Fatalf("zero ports accepted by service: %v", err)
		}
		if _, err := (coldService{}).Acquire(t.Context(), want); !errors.Is(err, errColdPort) {
			t.Fatalf("zero service acquired: %v", err)
		}
	})

	t.Run("distinct-states", func(t *testing.T) {
		if coldUnmeasured == coldProtected || coldProtected == coldUsable || coldUnmeasured == coldUsable {
			t.Fatal("cold states collapsed")
		}
		for _, hold := range []coldHold{coldVacant, coldPending} {
			fx := newColdFixture(want)
			fx.head.Hold = hold
			ports, err := newColdPorts(fx.seams(), fx.handoff())
			if err != nil {
				t.Fatal(err)
			}
			reading, err := ports.Measure(t.Context(), want)
			if err != nil || reading.Disposition != coldProtected || fx.remote() != 0 {
				t.Fatalf("protected slot read remotely or made usable: %v %v", reading.Disposition, err)
			}
			if ports.Deliver(t.Context(), reading) == nil || len(fx.events) != 0 {
				t.Fatal("protected slot delivered to installation")
			}
		}
	})

	t.Run("measured", func(t *testing.T) {
		fx := newColdFixture(want)
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		reading, err := ports.Measure(t.Context(), want)
		if err != nil || reading.Disposition != coldUsable {
			t.Fatalf("healthy slot not measured: %v", err)
		}
		obs := reading.Observation
		if obs.Pin != fx.pin || obs.Machine != "m-0abc" || obs.KernelBoot != "boot-1" || !obs.Freshness.Authenticated {
			t.Fatalf("observation lost provenance: %+v", obs)
		}
		if fx.boundPin != fx.pin {
			t.Fatalf("origin probe received an unbound pin: %+v", fx.boundPin)
		}
		if fx.freshes != 2 || fx.remote() != 2 {
			t.Fatalf("validation not before and after measurement: fresh %d remote %d", fx.freshes, fx.remote())
		}
		if err := ports.Deliver(t.Context(), reading); err != nil {
			t.Fatal(err)
		}
		if len(fx.events) != 3 || fx.events[0] != "stage" || fx.events[1] != "settle" || fx.events[2] != "notify" {
			t.Fatalf("installation notified out of order: %v", fx.events)
		}
	})

	t.Run("pin-bound-before-origin", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.pin.Instance = "i-other"
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdMeasurement) {
			t.Fatalf("pin for another instance measured: %v", err)
		}
		if fx.origins != 0 || fx.pins != 1 {
			t.Fatalf("origin probed with an unbound pin: origin %d pin %d", fx.origins, fx.pins)
		}
	})

	t.Run("incomplete-binding", func(t *testing.T) {
		fx := newColdFixture(want)
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []fleetinstall.PremeasureIdentity{
			func() fleetinstall.PremeasureIdentity { b := want; b.Region = ""; return b }(),
			func() fleetinstall.PremeasureIdentity { b := want; b.LaunchOperation = ""; return b }(),
			func() fleetinstall.PremeasureIdentity { b := want; b.Generation = 0; return b }(),
		} {
			if _, err := ports.Measure(t.Context(), bad); !errors.Is(err, errColdIncomplete) {
				t.Fatalf("incomplete binding accepted: %v", err)
			}
		}
		if fx.heads != 0 || fx.remote() != 0 {
			t.Fatal("incomplete binding reached the journal or remote")
		}
	})

	t.Run("generation-mismatch", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.head.Identity.Generation = want.Generation + 1
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdGeneration) || fx.remote() != 0 {
			t.Fatalf("cross-generation binding measured: %v", err)
		}
	})

	t.Run("identity-mismatch", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.head.Identity.Name = "lab-other"
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdIdentity) || fx.remote() != 0 {
			t.Fatalf("same generation for another slot measured: %v", err)
		}
	})

	t.Run("generation-changes-during-measurement", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.fresh = func(call int) error {
			if call == 2 {
				return errors.New("journal moved to another generation")
			}
			return nil
		}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		reading, err := ports.Measure(t.Context(), want)
		if !errors.Is(err, errColdMeasurement) || reading.Disposition == coldUsable {
			t.Fatalf("reading survived a generation change: %v", err)
		}
	})

	t.Run("stale-before-measurement", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.fresh = func(int) error { return errors.New("journal moved") }
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ports.Measure(t.Context(), want); !errors.Is(err, errColdMeasurement) || fx.remote() != 0 {
			t.Fatalf("stale slot read remotely: %v", err)
		}
	})

	t.Run("incarnation-mismatch", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.origin.Incarnation = "us-east-1/i-other"
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		reading, err := ports.Measure(t.Context(), want)
		if !errors.Is(err, errColdMeasurement) || reading.Disposition != coldUnmeasured {
			t.Fatalf("mismatched provider incarnation measured: %v", err)
		}
	})

	t.Run("lifecycle-acquire-release", func(t *testing.T) {
		fx := newColdFixture(want)
		life := &coldLife{}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		service, err := newColdService(ports, life.lifecycle())
		if err != nil {
			t.Fatal(err)
		}
		release, err := service.Acquire(t.Context(), want)
		if err != nil || life.acquires != 1 || fx.remote() != 0 {
			t.Fatalf("coherent generation not acquired: %v acquires %d remote %d", err, life.acquires, fx.remote())
		}
		if life.released != 0 {
			t.Fatal("generation released before its attempt let go")
		}
		release()
		if life.released != 1 {
			t.Fatalf("attempt did not release its own hold: %d", life.released)
		}
	})

	t.Run("lifecycle-generation-mismatch", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.head.Identity.Generation = want.Generation + 1
		life := &coldLife{}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		service, err := newColdService(ports, life.lifecycle())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.Acquire(t.Context(), want); !errors.Is(err, errColdGeneration) {
			t.Fatalf("cross-generation acquire accepted: %v", err)
		}
		if life.acquires != 0 || fx.remote() != 0 {
			t.Fatalf(
				"mismatched generation reached lifecycle or remote: acquires %d remote %d",
				life.acquires,
				fx.remote(),
			)
		}
	})

	t.Run("lifecycle-held-refused", func(t *testing.T) {
		for _, hold := range []coldHold{coldVacant, coldPending} {
			fx := newColdFixture(want)
			fx.head.Hold = hold
			life := &coldLife{}
			ports, err := newColdPorts(fx.seams(), fx.handoff())
			if err != nil {
				t.Fatal(err)
			}
			service, err := newColdService(ports, life.lifecycle())
			if err != nil {
				t.Fatal(err)
			}
			if release, err := service.Acquire(t.Context(), want); !errors.Is(err, errColdProtected) || release != nil {
				t.Fatalf("held slot %d handed out ownership: %v", hold, err)
			}
			if life.acquires != 0 || fx.remote() != 0 {
				t.Fatalf("held slot reached lifecycle or remote: acquires %d remote %d", life.acquires, fx.remote())
			}
		}
	})

	t.Run("lifecycle-nil-release", func(t *testing.T) {
		fx := newColdFixture(want)
		life := &coldLife{nilRelease: true}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		service, err := newColdService(ports, life.lifecycle())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.Acquire(t.Context(), want); !errors.Is(err, errColdPort) {
			t.Fatalf("acquire without a release accepted: %v", err)
		}
	})

	t.Run("lifecycle-refused-acquire", func(t *testing.T) {
		fx := newColdFixture(want)
		life := &coldLife{acquireErr: errors.New("capacity journal busy")}
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		service, err := newColdService(ports, life.lifecycle())
		if err != nil {
			t.Fatal(err)
		}
		if release, err := service.Acquire(t.Context(), want); err == nil || release != nil || life.released != 0 {
			t.Fatalf("refused acquire returned ownership: %v", err)
		}
	})

	t.Run("settlement-before-notify", func(t *testing.T) {
		fx := newColdFixture(want)
		fx.settleErr = errors.New("durable write failed")
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatal(err)
		}
		reading, err := ports.Measure(t.Context(), want)
		if err != nil {
			t.Fatal(err)
		}
		if ports.Deliver(t.Context(), reading) == nil || len(fx.events) != 2 || fx.events[1] != "settle" {
			t.Fatalf("installation notified before durable settlement: %v", fx.events)
		}
	})
}

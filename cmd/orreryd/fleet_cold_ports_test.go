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
	events    []string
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
		Origin: func(context.Context, fleetinstall.PremeasureIdentity) (coldOrigin, error) {
			f.origins++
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
		ports, err := newColdPorts(fx.seams(), fx.handoff())
		if err != nil {
			t.Fatalf("construct cold ports: %v", err)
		}
		if ports.seams.Head == nil || fx.heads+fx.freshes+fx.remote() != 0 || len(fx.events) != 0 {
			t.Fatal("construction contacted journal, origin, pin or installation")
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

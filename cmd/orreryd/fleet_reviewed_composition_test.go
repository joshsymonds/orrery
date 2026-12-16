package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
)

// syntheticReviewed is a narrow composer. It counts each ReviewedPorts call and each callback its ports reach, and it
// remembers the origins it was given.
type syntheticReviewed struct {
	composed   int
	reopened   int
	origins    enginehost.FleetOrigins
	incomplete bool
}

func (s *syntheticReviewed) ReviewedPorts(origins enginehost.FleetOrigins) enginehost.ReviewedPorts {
	s.composed++
	s.origins = origins
	if s.incomplete {
		return enginehost.ReviewedPorts{}
	}
	return enginehost.ReviewedPorts{
		Reopen: func(_ context.Context, sel enginehost.ReviewedSelector) (enginehost.ReviewedReservation, error) {
			s.reopened++
			return enginehost.ReviewedReservation{Selector: sel, Source: sel.Identity.Reviewed}, nil
		},
		Compare:       func(context.Context, enginehost.ReviewedSelector, enginehost.ReviewedPlacement) error { return nil },
		Checkpoint:    func(context.Context, enginehost.ReviewedGrant) error { return nil },
		VerifyReclaim: func(context.Context, enginehost.ReviewedPlacement) error { return nil },
		Consume:       func(context.Context, enginehost.ReviewedCommit) error { return nil },
	}
}

// marked returns origins that name themselves, so a test can see which origins reached a composer.
func marked(name string) enginehost.FleetOrigins {
	return func(context.Context, string, string) (enginehost.FleetOrigin, error) {
		return enginehost.FleetOrigin{Authority: fleet.Authority{Name: name}}, nil
	}
}

func reviewedSelectorOf() enginehost.ReviewedSelector {
	return enginehost.ReviewedSelector{
		Identity: enginehost.ReviewedIdentity{
			Work: "work", Generation: 1, Request: "request", Capture: "capture", Manifest: "manifest",
			Selection: "selection", Arrival: "arrival", Reviewed: "reviewed", Environment: "environment",
		},
		Launch: enginehost.ReviewedLaunch{Candidate: "candidate", Launch: "launch"},
	}
}

// Before installation a nil source, an uninstalled source and a port captured before installation all refuse, and no
// composer is asked. Nothing reaches a coordinator, so the ordinary path cannot observe reviewed authority.
func TestReviewedSourceRefusesUntilInstalled(t *testing.T) {
	ctx := t.Context()
	sel := reviewedSelectorOf()
	var nilSource *reviewedSource
	if _, err := nilSource.readyPorts(marked("a")).Open(ctx, sel); !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("nil source opened reviewed work: %v", err)
	}
	src := new(reviewedSource)
	if _, err := src.readyPorts(marked("a")).Open(ctx, sel); !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("uninstalled source opened reviewed work: %v", err)
	}
	captured := src.ports(marked("a"))
	if _, err := captured.Open(ctx, sel); !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("captured port opened reviewed work before install: %v", err)
	}
	if _, err := nilSource.ports(marked("a")).Open(ctx, sel); !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("nil source delegate opened reviewed work: %v", err)
	}
}

// A port captured before installation delegates to the composer installed later. The composer receives the origins it was
// built with, and the real ReviewedPorts.Open accepts its reservation.
func TestReviewedSourceDelegatesAfterInstall(t *testing.T) {
	ctx := t.Context()
	sel := reviewedSelectorOf()
	src := new(reviewedSource)
	captured := src.ports(marked("marker"))
	composer := &syntheticReviewed{}
	src.install(composer)
	got, err := captured.Open(ctx, sel)
	if err != nil {
		t.Fatalf("captured port after install: %v", err)
	}
	if got.Identity != sel.Identity || composer.reopened != 1 {
		t.Fatalf("installed composer reached %d times, selector %+v", composer.reopened, got.Identity)
	}
	if composer.origins == nil {
		t.Fatal("composer was not given origins")
	}
	origin, err := composer.origins(ctx, "host", "repository")
	if err != nil || origin.Authority.Name != "marker" {
		t.Fatalf("composer received other origins: %q %v", origin.Authority.Name, err)
	}
	if _, err = src.readyPorts(marked("marker")).Open(ctx, sel); err != nil || composer.reopened != 2 {
		t.Fatalf("ready ports after install: reopened=%d err=%v", composer.reopened, err)
	}
}

// Only a value with the reviewed ports method, that is not a nil coordinator, is installed. An incomplete composer refuses
// without a panic.
func TestReviewedSourceInstallsOnlyUsableComposers(t *testing.T) {
	ctx := t.Context()
	sel := reviewedSelectorOf()
	src := new(reviewedSource)
	var coordinator *enginehost.ProofCoordinator
	src.install(struct{}{})
	src.install(coordinator)
	src.install(nil)
	if src.installed() {
		t.Fatal("a value without reviewed ports was installed")
	}
	incomplete := &syntheticReviewed{incomplete: true}
	src.install(incomplete)
	if _, err := src.readyPorts(marked("a")).Open(ctx, sel); !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("incomplete composer opened reviewed work: %v", err)
	}
	if incomplete.reopened != 0 {
		t.Fatal("incomplete composer reached a callback")
	}
}

// An ordinary original never reaches the composer, installed or not, and keeps its ordinary verification.
func TestReviewedSourceLeavesOrdinaryOriginalsUntouched(t *testing.T) {
	src := new(reviewedSource)
	composer := &syntheticReviewed{}
	src.install(composer)
	ordinary := []byte(`{"request":"ordinary"}`)
	err := enginehost.VerifyFleetOriginalReviewed(
		t.Context(),
		enginehost.FleetInstallation{},
		marked("a"),
		src.readyPorts(marked("a")),
		ordinary,
		fleet.History{},
	)
	if !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("ordinary original verification: %v", err)
	}
	if composer.composed != 0 || composer.reopened != 0 {
		t.Fatalf(
			"ordinary original reached reviewed authority: composed=%d reopened=%d",
			composer.composed,
			composer.reopened,
		)
	}
}

// A reviewed original is refused before installation, without any composer being asked.
func TestReviewedSourceRefusesReviewedOriginalBeforeInstall(t *testing.T) {
	src := new(reviewedSource)
	reviewed := []byte(`{"identity":{"work":"work"}}`)
	err := enginehost.VerifyFleetOriginalReviewed(
		t.Context(),
		enginehost.FleetInstallation{},
		marked("a"),
		src.readyPorts(marked("a")),
		reviewed,
		fleet.History{},
	)
	if !errors.Is(err, enginehost.ErrReviewedAuthority) {
		t.Fatalf("reviewed original before install: %v", err)
	}
}

// The activated fleet's opener receives the same reviewed source the daemon's ports carry, and it is not yet installed at
// activation. A nil source leaves the opener's state without reviewed authority.
func TestActivatedFleetCarriesReviewedSource(t *testing.T) {
	ctx := t.Context()
	fixture := productionFixture(t)
	logger := slog.New(slog.DiscardHandler)
	getenv, _ := hostMigrationEnv(t, relayHostsFile)
	opts := options{relayListen: "127.0.0.1:0", fleetSecret: relaySecretFile(t), relayWhoIs: daemonWhoIs{}}
	prepared, err := allocateRelay(ctx, opts, fixture.state.Store, getenv, logger)
	if err != nil || prepared.relay == nil {
		t.Fatalf("allocate relay: prepared=%v err=%v", prepared, err)
	}
	src := new(reviewedSource)
	var seen *reviewedSource
	installedAtActivation := true
	open := func(_ context.Context, s ControllerState, _ ProductionConnections) (ControllerServices, error) {
		seen = s.Reviewed
		installedAtActivation = s.Reviewed.installed()
		return ControllerServices{}, errors.New("stop after the reviewed check")
	}
	for _, source := range []*reviewedSource{src, nil} {
		daemon := newSessionHost(logger)
		daemon.prepared = prepared
		seen, installedAtActivation = nil, true
		_ = daemon.startActivatedFleet(
			ctx, open, fixture.state.Store, fixture.state.Controller, fixture.state.StateDir, fixture.state.Getenv,
			fixture.state.Hosts, ProductionConnections{}, fleetPorts{reviewed: source}, logger,
		)
		if seen != source {
			t.Fatalf("opener got reviewed source %p, want %p", seen, source)
		}
		if installedAtActivation {
			t.Fatal("reviewed authority was installed before activation")
		}
	}
}

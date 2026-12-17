package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// errSelectionProbe ends a run at the selection the test records, before any placement is made.
var errSelectionProbe = errors.New("selection probe")

// selectRun runs a reserved managed projectExchange proof through its real run path until its gate selects an occurrence,
// and returns the invocation Resolve received. The broker grants the offer with a bare grant, and Resolve refuses the probe.
func selectRun(t *testing.T, x *reopenFixture) []FleetInvocation {
	t.Helper()
	var seen []FleetInvocation
	x.f.port.ingress.Resolve = func(_ context.Context, inv FleetInvocation) (FleetProvenance, error) {
		seen = append(seen, inv)
		return FleetProvenance{}, errSelectionProbe
	}
	done := make(chan error, 1)
	go func() {
		_, launchErr := x.f.executor.Launch(t.Context(), x.f.auth, x.f.works[0])
		done <- launchErr
	}()
	for waiting := true; waiting; {
		select {
		case <-x.f.port.offers:
			// The physical request carries no fleet binding, so the broker's grant is the bare pool grant.
			x.f.port.answers <- grants.Grant{ID: "probe-grant"}
		case <-done:
			waiting = false
		}
	}
	if x.f.calls.Load() != 0 || len(x.f.started) != 0 {
		t.Fatalf("selection launched: calls=%d started=%d", x.f.calls.Load(), len(x.f.started))
	}
	return seen
}

// TestReviewedPhysicalRunSelects drives a managed projectExchange physical check through its real run path up to gate
// selection. The occurrence Resolve receives must carry the selector the producer derives from the resolved check and its
// reserved request, and nothing may launch before that selection is judged.
func TestReviewedPhysicalRunSelects(t *testing.T) {
	t.Run("earlier-revision-base", func(t *testing.T) {
		// The reviewed base is the candidate's earlier revision: a real commit the run materializes, distinct from the candidate.
		x := newReopenFixtureAt(
			t,
			func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") },
		)
		want := x.reserved(t)
		if want.Identity.Reviewed == x.f.rev {
			t.Fatal("fixture base must be an earlier revision, not the candidate")
		}
		seen := selectRun(t, x)
		if len(seen) != 1 {
			t.Fatalf("selections=%d, want one", len(seen))
		}
		inv := seen[0]
		if inv.reviewed == nil || inv.reviewed.Identity != want.Identity ||
			!sameLaunch(inv.reviewed.Launch, want.Launch) {
			t.Fatalf("selected reviewed %+v, want %+v", inv.reviewed, want)
		}
		if inv.proofRequest != x.f.works[0].WardenRequest {
			t.Fatalf("selected proof request %q, want reserved %q", inv.proofRequest, x.f.works[0].WardenRequest)
		}
	})
	t.Run("coinciding-base-selected", func(t *testing.T) {
		// Pin.Base and the candidate are independently authenticated, and they may coincide. Nothing compares them.
		x := newReopenFixtureAt(t, func(f *physicalFixture) string { return f.rev })
		want := x.reserved(t)
		seen := selectRun(t, x)
		if len(seen) != 1 || seen[0].reviewed == nil || seen[0].reviewed.Identity != want.Identity {
			t.Fatalf("coinciding base selections=%d, want the reserved selector %+v", len(seen), want)
		}
	})
}

// TestReviewedPhysicalSwappedIdentity refuses a selector whose reviewed base and candidate are swapped, as the reopen
// compares them, and admits the reserved selector unchanged.
func TestReviewedPhysicalSwappedIdentity(t *testing.T) {
	x := newReopenFixtureAt(
		t,
		func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") },
	)
	want := x.reserved(t)
	if _, err := x.producer.Reopen(t.Context(), want); err != nil {
		t.Fatalf("reserved selector: %v", err)
	}
	swapped := want
	swapped.Identity.Reviewed, swapped.Launch.Candidate = want.Launch.Candidate, want.Identity.Reviewed
	if _, err := x.producer.Reopen(t.Context(), swapped); !errors.Is(err, ErrReviewedSubstitution) {
		t.Fatalf("swapped base and candidate: err=%v, want ErrReviewedSubstitution", err)
	}
}

// authorityOver is the production work authority over the reopen fixture. Its store holds the epic the capture names, its
// origins are the trusted origins the producer reopens with, and its reviewed port is the producer's Reopen. Its other
// ports refuse, so Resolve can reach the reservation only through the reopen.
func (x *reopenFixture) authorityOver(t *testing.T) *workAuthority {
	t.Helper()
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, x.f.repo, x.base)
	unused := errors.New("reviewed port called outside the reopen")
	ports := ReviewedPorts{
		Reopen:        x.producer.Reopen,
		Compare:       func(context.Context, ReviewedSelector, ReviewedPlacement) error { return unused },
		Checkpoint:    func(context.Context, ReviewedGrant) error { return unused },
		VerifyReclaim: func(context.Context, ReviewedSelector, ReviewedPlacement) error { return unused },
		Bind:          func(context.Context, ReviewedCommit) error { return unused },
		Consume:       func(context.Context, ReviewedCommit) error { return unused },
	}
	factory := FleetWorkFactoryReviewed(
		func() ReviewedPorts { return ports },
		x.producer.Origins,
	)
	work, err := factory(t.Context(), FleetInstallation{
		Store: st, Controller: "origin", Hosts: hostexec.Map{"origin": x.f}, StateDir: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return castTo[*workAuthority](t, work)
}

// occurrenceOf is the invocation the gate hands the production authority for the reserved check: the row the check captures,
// under the reserved request, carrying the selector the test claims.
func (x *reopenFixture) occurrenceOf(t *testing.T, sel *ReviewedSelector) FleetInvocation {
	t.Helper()
	check := x.prepared(t)
	if check.exchangeDir == "" {
		// The run derives the wrapper after it prepares the workspace, and the gate's occurrence carries that envelope and recipe.
		if err := check.projectPrefix(t.Context()); err != nil {
			t.Fatalf("derive reserved envelope: %v", err)
		}
	}
	row := check.capture.row
	envelope := slices.Concat(check.spec.Prefix, row.Argv)
	return FleetInvocation{
		proofWrapped: true,
		proofLaunch:  envelope,
		proofRecipe:  check.recipe,
		Kind:         grants.KindCapture,
		ID:           row.ID,
		Epic:         gathererTestEpic,
		Host:         "origin",
		Repository:   row.Repository,
		Workspace:    check.dir,
		Revision:     row.Commit,
		Argv:         row.Argv,
		Launch:       envelope,
		Arrived:      row.Created,
		Limit:        time.Duration(row.Limit) * time.Second,
		Briefs:       row.Briefs,
		Material:     FleetMaterial{Files: row.Files},
		proofRequest: x.f.works[0].WardenRequest,
		reviewed:     sel,
	}
}

// TestReviewedAuthorityAgreesWithProducer resolves the reserved selector through the production work authority over the real
// origins and the real store. The authority must observe exactly the occurrence the producer reserved, for an earlier and an
// equal reviewed base, and refuse any substitution of the reserved identity or launch.
func TestReviewedAuthorityAgreesWithProducer(t *testing.T) {
	earlier := func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") }
	t.Run("earlier-revision-base", func(t *testing.T) {
		x := newReopenFixtureAt(t, earlier)
		want := x.reserved(t)
		got, err := x.authorityOver(t).Resolve(t.Context(), x.occurrenceOf(t, &want))
		if err != nil {
			t.Fatalf("production authority refused the reserved selector: %v", err)
		}
		if got.reviewed == nil || got.reviewed.Identity != want.Identity ||
			!sameLaunch(got.reviewed.Launch, want.Launch) {
			t.Fatalf("authority admitted %+v, want the reserved %+v", got.reviewed, want)
		}
	})
	t.Run("coinciding-base", func(t *testing.T) {
		x := newReopenFixtureAt(t, func(f *physicalFixture) string { return f.rev })
		want := x.reserved(t)
		got, err := x.authorityOver(t).Resolve(t.Context(), x.occurrenceOf(t, &want))
		if err != nil {
			t.Fatalf("production authority refused the reserved selector: %v", err)
		}
		if got.reviewed == nil || got.reviewed.Identity != want.Identity {
			t.Fatalf("authority admitted %+v, want the reserved %+v", got.reviewed, want)
		}
	})
	t.Run("substituted-selector-refused", func(t *testing.T) {
		cases := map[string]func(*ReviewedSelector){
			"reviewed-base": func(s *ReviewedSelector) { s.Identity.Reviewed = "candidate-other" },
			"argv":          func(s *ReviewedSelector) { s.Launch.Argv = []string{"/bin/check", "other"} },
			"candidate":     func(s *ReviewedSelector) { s.Launch.Candidate = "candidate-other" },
			"request":       func(s *ReviewedSelector) { s.Identity.Request = "warden-other" },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				x := newReopenFixtureAt(t, earlier)
				want := x.reserved(t)
				mutate(&want)
				_, err := x.authorityOver(t).Resolve(t.Context(), x.occurrenceOf(t, &want))
				if !errors.Is(err, ErrReviewedSubstitution) {
					t.Fatalf("%s substituted: err=%v, want ErrReviewedSubstitution", name, err)
				}
			})
		}
	})
}

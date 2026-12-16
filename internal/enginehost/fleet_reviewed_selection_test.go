package enginehost

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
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
		x := newReopenFixtureAt(t, func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") })
		want := x.reserved(t)
		if want.Identity.Reviewed == x.f.rev {
			t.Fatal("fixture base must be an earlier revision, not the candidate")
		}
		seen := selectRun(t, x)
		if len(seen) != 1 {
			t.Fatalf("selections=%d, want one", len(seen))
		}
		inv := seen[0]
		if inv.reviewed == nil || inv.reviewed.Identity != want.Identity || !sameLaunch(inv.reviewed.Launch, want.Launch) {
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
	x := newReopenFixtureAt(t, func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") })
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

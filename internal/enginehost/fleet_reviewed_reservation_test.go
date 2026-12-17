package enginehost

import (
	"context"
	"errors"
	"os"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reopenFixture is one reserved managed projectExchange proof on the physical fixture. Its work is live at generation one,
// owned by its receiver and bound to a WardenRequest. Its recipe is the reviewed exchange over a pin whose base is distinct
// from the candidate the capture runs.
type reopenFixture struct {
	f        *physicalFixture
	producer ReviewedProducer
	base     string
	check    *physicalCheck
}

// prepared resolves the reserved check and prepares its workspace once, as the run does before it selects. Every selector
// the producer observes from the check is computed from that prepared workspace, never from a partial one.
func (x *reopenFixture) prepared(t *testing.T) *physicalCheck {
	t.Helper()
	if x.check == nil {
		check, err := x.f.executor.resolve(t.Context(), x.f.auth, x.f.works[0])
		if err != nil {
			t.Fatalf("resolve reserved proof: %v", err)
		}
		if err = check.prepare(t.Context()); err != nil {
			t.Fatalf("prepare reserved workspace: %v", err)
		}
		x.check = check
	}
	return x.check
}

func newReopenFixture(t *testing.T) *reopenFixture {
	t.Helper()
	// The reviewed base is the candidate's earlier revision, a real commit the pinned recipe's environment is read from.
	return newReopenFixtureAt(
		t,
		func(f *physicalFixture) string { return stepGitTestRun(t, f.repo, "rev-parse", "HEAD~1") },
	)
}

// newReopenFixtureAt is newReopenFixture with the reviewed base chosen from the fixture. A run materializes the base in
// the repository, so a run needs a base that exists there.
func newReopenFixtureAt(t *testing.T, baseOf func(*physicalFixture) string) *reopenFixture {
	t.Helper()
	f := newPhysicalFixture(t)
	base := baseOf(f)
	pin := reservedPin(t, &v1.DeliveryChange{Repository: f.repo, Host: "origin", Base: base})
	f.spec = ProofCheck{exchange: &projectExchange{req: proof.RecipeRequest{
		Pin: *pin, DeclarationSHA256: pin.SHA256, Base: base, Candidate: f.rev,
		Manifest: &v1.ProofRecord_Manifest{Argv: []string{"/bin/check", "check"}, Directory: "."},
	}}}
	work := f.work("check")
	f.mu.Lock()
	f.works[0].WardenRequest = "warden-check"
	f.works[0].Owners = []proof.Ownership{{Receiver: work.Source.Inputs.Receiver}}
	f.mu.Unlock()
	origins := func(_ context.Context, name, repo string) (FleetOrigin, error) {
		origin := bindingOrigin(repo)
		origin.Authority.Name = name
		return origin, nil
	}
	// The executor resolves each check with the same trusted origins the producer reopens it with.
	f.executor.Origins = origins
	return &reopenFixture{
		f:        f,
		producer: ReviewedProducer{Physical: f.executor, Run: f.auth, Origins: origins},
		base:     base,
	}
}

// reserved is the selector the reservation holds for the live work. Its proof-side facts are literals the ledger carries.
// Its observed facts come from the producer's own observation of the same physical row.
func (x *reopenFixture) reserved(t *testing.T) ReviewedSelector {
	t.Helper()
	work := x.f.works[0]
	sel, err := x.producer.observe(t.Context(), x.prepared(t))
	if err != nil {
		t.Fatalf("observe reserved proof: %v", err)
	}
	manifest, err := reviewedWorkManifestDigest(work)
	if err != nil {
		t.Fatal(err)
	}
	sel.Identity.Work, sel.Identity.Generation = work.WorkID, 1
	sel.Identity.Request, sel.Identity.Capture = work.WardenRequest, proofCaptureID(x.f.auth, work)
	sel.Identity.Manifest, sel.Identity.Reviewed = manifest, x.base
	return sel
}

func TestReviewedReopenRebuildsReservation(t *testing.T) {
	t.Run("reserved-selector-reopens-without-effects", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		got, err := x.producer.Reopen(t.Context(), want)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		if got.Selector.Identity != want.Identity || !sameLaunch(got.Selector.Launch, want.Launch) ||
			got.Source != x.base {
			t.Fatalf("reopened %+v source %q, want %+v source %q", got.Selector, got.Source, want, x.base)
		}
		if x.f.calls.Load() != 0 || len(x.f.started) != 0 {
			t.Fatalf("reopen launched: calls=%d started=%d", x.f.calls.Load(), len(x.f.started))
		}
		// Reopen reads the workspace the run prepared. It must leave that workspace exactly as it found it.
		check := x.prepared(t)
		if head := stepGitTestRun(t, check.dir, "rev-parse", "HEAD"); head != x.f.rev {
			t.Fatalf("reopen moved the prepared workspace to %s, want %s", head, x.f.rev)
		}
	})
	t.Run("unprepared-workspace-refused-without-preparing", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		check := x.prepared(t)
		if err := os.RemoveAll(check.dir); err != nil {
			t.Fatal(err)
		}
		if _, err := x.producer.Reopen(t.Context(), want); err == nil {
			t.Fatal("reopen without a workspace succeeded")
		}
		if _, statErr := os.Stat(check.dir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("reopen prepared the missing workspace %q: %v", check.dir, statErr)
		}
	})
	t.Run("stale-generation-denied", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		x.f.mu.Lock()
		x.f.works[0].Generation = 2
		x.f.works[0].Fence.Generation = 2
		x.f.mu.Unlock()
		if _, err := x.producer.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("stale generation: err=%v, want ErrReviewedSubstitution", err)
		}
	})
	t.Run("swapped-capture-denied", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		want.Identity.Capture = "p-other-capture"
		if _, err := x.producer.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("swapped capture: err=%v, want ErrReviewedSubstitution", err)
		}
	})
	t.Run("substituted-selector-denied", func(t *testing.T) {
		cases := map[string]func(*ReviewedSelector){
			"argv":        func(s *ReviewedSelector) { s.Launch.Argv = []string{"/bin/check", "other"} },
			"launch":      func(s *ReviewedSelector) { s.Launch.Launch = "launch-other" },
			"candidate":   func(s *ReviewedSelector) { s.Launch.Candidate = "candidate-other" },
			"reviewed":    func(s *ReviewedSelector) { s.Identity.Reviewed = "candidate-other" },
			"request":     func(s *ReviewedSelector) { s.Identity.Request = "warden-other" },
			"manifest":    func(s *ReviewedSelector) { s.Identity.Manifest = "manifest-other" },
			"environment": func(s *ReviewedSelector) { s.Identity.Environment = "environment-other" },
			"work":        func(s *ReviewedSelector) { s.Identity.Work = "other" },
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				x := newReopenFixture(t)
				want := x.reserved(t)
				mutate(&want)
				if _, err := x.producer.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedSubstitution) {
					t.Fatalf("%s substituted: err=%v, want ErrReviewedSubstitution", name, err)
				}
			})
		}
	})
	t.Run("no-live-owner-refused", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		x.f.mu.Lock()
		x.f.works[0].Owners = nil
		x.f.mu.Unlock()
		if _, err := x.producer.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("no owner: err=%v, want ErrReviewedAuthority", err)
		}
	})
	t.Run("incomplete-producer-refused", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		incomplete := x.producer
		incomplete.Origins = nil
		if _, err := incomplete.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("no origins: err=%v, want ErrReviewedAuthority", err)
		}
		if _, err := (ReviewedProducer{}).Reopen(t.Context(), want); !errors.Is(err, ErrReviewedAuthority) {
			t.Fatalf("zero producer: err=%v, want ErrReviewedAuthority", err)
		}
	})
	t.Run("argv-of-recipe-must-match-actual", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		x.f.mu.Lock()
		x.f.spec.exchange.req.Manifest.Argv = []string{"/bin/check", "other"}
		x.f.mu.Unlock()
		if _, err := x.producer.Reopen(t.Context(), want); !errors.Is(err, ErrReviewedSubstitution) {
			t.Fatalf("recipe argv: err=%v, want ErrReviewedSubstitution", err)
		}
	})
}

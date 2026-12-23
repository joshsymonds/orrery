package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// releaseHangGuard bounds a release drive that would otherwise wait forever on a review no remaining claim can
// complete. A passing run never reaches it.
const releaseHangGuard = 2 * time.Minute

// heldReleaseJudge stands in for the integrated release reviewer. It records the obligations of every review it is
// asked to start and refuses each, so nothing is committed and the reviews started are all a test reads.
type heldReleaseJudge struct {
	mu      sync.Mutex
	started [][]string
}

func (j *heldReleaseJudge) JudgeRelease(
	_ context.Context,
	_ proof.RunAuthority,
	claims []enginehost.ReleaseClaim,
) ([]enginehost.ReleaseVerdict, error) {
	ids := make([]string, len(claims))
	for i, c := range claims {
		ids[i] = c.Judgment.Request.GetRequest().GetReceiver().GetObligation()
	}
	j.mu.Lock()
	j.started = append(j.started, ids)
	j.mu.Unlock()
	return nil, proof.ErrUnavailable
}

func (j *heldReleaseJudge) reviews() [][]string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.started)
}

// staleAfterLaunch is the reviewed group placement whose named receiver's inputs can no longer be read once its
// launch has started. That receiver's joint assessment fails before any judgment, as a moved input or a failed read
// does. With no member named it is the group placement unchanged.
type staleAfterLaunch struct {
	*groupPlacement
	member   string
	launched atomic.Bool
}

func (s *staleAfterLaunch) Launch(
	ctx context.Context,
	a proof.RunAuthority,
	w proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	attempt, err := s.groupPlacement.Launch(ctx, a, w)
	if err == nil {
		s.launched.Store(true)
	}
	return attempt, err
}

func (s *staleAfterLaunch) Resolve(
	ctx context.Context,
	a proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	if s.member != "" && s.launched.Load() && in.Receiver.GetObligation() == s.member {
		return proof.ResolvedInputs{}, proof.ErrStale
	}
	return s.groupPlacement.Resolve(ctx, a, in)
}

// releaseRestart is the release stage of one activation on the real store, with the integrated release review
// installed on the daemon's coordinator. Its whole-lint and whole-sockets claims measure one manifest, so one launch
// carries both.
type releaseRestart struct {
	p         *productionStages
	pin       *proof.Pin
	spec      proof.ActivationSpec
	binding   proof.StageBinding
	a         proof.RunAuthority
	placement *staleAfterLaunch
	judge     *heldReleaseJudge
	driver    enginehost.ProofStageDriver
}

func newReleaseRestart(t *testing.T, stale string) *releaseRestart {
	t.Helper()
	p, pin, stages, policy := productionFixture(t)
	row := activationChange(t, p, pin, stages)
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	var binding proof.StageBinding
	for _, b := range policy.Bindings {
		if b.Stage == "release" {
			binding = b
		}
	}
	plan, key := prepareProductionRelease(t, p, req, binding)
	a := plan.Authority
	a.Access.Stage = key
	placement := &staleAfterLaunch{groupPlacement: &groupPlacement{productionStages: p}, member: stale}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	judge := &heldReleaseJudge{}
	runs.Release = judge
	// The daemon's restart paths resume through the host's coordinator.
	p.host.proofRuns = runs
	return &releaseRestart{
		p:         p,
		pin:       pin,
		spec:      plan.Spec,
		binding:   binding,
		a:         a,
		placement: placement,
		judge:     judge,
		driver:    enginehost.ProofStageDriver{StageService: placement, Runs: runs},
	}
}

func (r *releaseRestart) prove(ctx context.Context) error {
	return r.driver.RunBinding(ctx, r.a, r.spec, r.binding, *r.pin, "", groupObligations(), nil)
}

// resumeReleaseStage resumes the stage as its next drive does, before it inspects progress.
func resumeReleaseStage(ctx context.Context, r *releaseRestart) error {
	return r.p.resumeBinding(ctx, r.a)
}

// recoverAtStartup resumes every held stage as the controller does when it starts. It logs failures and returns none.
func recoverAtStartup(ctx context.Context, r *releaseRestart) error {
	r.p.recover(ctx, slog.New(slog.DiscardHandler))
	return nil
}

// withinHangGuard runs run and returns its error. At the hang guard it cancels run and fails the test.
func withinHangGuard(t *testing.T, run func(context.Context) error) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	select {
	case err := <-done:
		return err
	case <-time.After(releaseHangGuard):
		cancel()
		t.Fatal("release drive still waiting on its integrated review at the hang guard")
		return nil
	}
}

// One launch carries both release claims. Its reporter can ask for judgment on the observation it just sealed.
// The reviewer refuses. On resume the retained observation needs fresh input reads. whole-sockets can no longer
// be read, so its delivery ends before judgment while whole-lint waits. whole-lint is reviewed alone and the drive
// returns with both causes. Before, whole-sockets left the review only when its launch returned, and the launch waited
// on whole-lint: the drive never returned.
func TestReleaseOwnerEndingBeforeJudgmentReleasesItsSibling(t *testing.T) {
	t.Parallel()
	r := newReleaseRestart(t, "whole-sockets")
	r.placement.finish = true
	if err := withinHangGuard(t, r.prove); !errors.Is(err, proof.ErrUnavailable) || errors.Is(err, proof.ErrStale) {
		t.Fatalf("first review didn't refuse the sealed observation: %v", err)
	}
	if got := r.judge.reviews(); len(got) != 1 || len(got[0]) != 2 ||
		!slices.Contains(got[0], "whole-lint") || !slices.Contains(got[0], "whole-sockets") {
		t.Fatalf("want one joint review of the fresh report, got %v", got)
	}
	err := withinHangGuard(t, func(ctx context.Context) error { return resumeReleaseStage(ctx, r) })
	if !errors.Is(err, proof.ErrStale) || !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("drive lost a claim's cause: %v", err)
	}
	if got := r.judge.reviews(); len(got) != 2 || !slices.Equal(got[1], []string{"whole-lint"}) {
		t.Fatalf("want one review of whole-lint alone on resume, got %v", got)
	}
	if n := r.placement.launches.Load(); n != 1 {
		t.Fatalf("%d physical launches, want 1", n)
	}
}

// The controller restarts with both release claims outstanding on one held launch. Whether the stage is resumed by
// its next drive or by startup recovery, the claims reach one integrated review: one reviewer start, never one per
// claim. The held launch reports without being launched again.
func TestReleaseRestartReviewsHeldClaimsTogether(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		restart func(context.Context, *releaseRestart) error
		// reports says whether the restart returns the review's refusal to its caller.
		reports bool
	}{
		{name: "stage resume", restart: resumeReleaseStage, reports: true},
		{name: "startup recovery", restart: recoverAtStartup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newReleaseRestart(t, "")
			if err := r.prove(t.Context()); !errors.Is(err, proof.ErrUnavailable) || r.placement.launches.Load() != 1 {
				t.Fatalf("launch did not stop at the controlled observation: %d launches, %v",
					r.placement.launches.Load(), err)
			}
			if got := r.judge.reviews(); len(got) != 0 {
				t.Fatalf("judged before any report: %v", got)
			}
			r.placement.finish = true
			err := withinHangGuard(t, func(ctx context.Context) error { return tc.restart(ctx, r) })
			if tc.reports && !errors.Is(err, proof.ErrUnavailable) {
				t.Fatalf("the refused review did not reach the stage: %v", err)
			}
			want := groupObligations()
			if got := r.judge.reviews(); len(got) != 1 || !slices.Equal(got[0], want) {
				t.Fatalf("restart started %d release reviews %v, want one of %v", len(got), got, want)
			}
			if n := r.placement.launches.Load(); n != 1 {
				t.Fatalf("restart launched the held run again: %d launches", n)
			}
		})
	}
}

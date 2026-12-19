package enginehost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseCalls is a scripted release judge. It records the obligations of every review it is asked for and answers
// each claim with a decision named after its own request, or fails the whole review with err.
type releaseCalls struct {
	mu    sync.Mutex
	calls [][]string
	err   error
	short bool
}

func (r *releaseCalls) JudgeRelease(
	_ context.Context,
	_ proof.RunAuthority,
	claims []ReleaseClaim,
) ([]ReleaseVerdict, error) {
	ids := make([]string, len(claims))
	for i, c := range claims {
		ids[i] = c.Judgment.Request.GetRequest().GetReceiver().GetObligation()
	}
	r.mu.Lock()
	r.calls = append(r.calls, ids)
	r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	out := make([]ReleaseVerdict, len(claims))
	for i, c := range claims {
		out[i] = ReleaseVerdict{Decision: &proof.Record{Id: c.Judgment.Request.Id + "/decision"}}
	}
	if r.short {
		out = out[:len(out)-1]
	}
	return out, nil
}

func (r *releaseCalls) reviews() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// groupClaim is the smallest claim the group needs: a request naming its receiving obligation.
func groupClaim(obligation string) ReleaseClaim {
	return ReleaseClaim{Judgment: proof.Judgment{Request: &proof.Record{
		Id: "apply-" + obligation,
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: &v1.ProofRecord_Consumer{Obligation: obligation},
		}},
	}}}
}

func releaseKey(t *testing.T) proof.StageKey {
	t.Helper()
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "release", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return proof.StageKey{Activation: activation, Stage: releaseStage}
}

func newTestGroup(t *testing.T, judge *releaseCalls, members ...string) *releaseGroup {
	t.Helper()
	return newReleaseGroup(releaseKey(t), members, func(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
		return judge.JudgeRelease(t.Context(), proof.RunAuthority{}, claims)
	})
}

// Claims that arrive concurrently share one review, and each gets back its own verdict.
func TestReleaseGroupJudgesConcurrentClaimsTogether(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	ids := []string{"greeting-test", "accepted-claim"}
	g := newTestGroup(t, judge, ids...)
	ctx := g.scope(t.Context(), ids)
	results := make([]ReleaseVerdict, len(ids))
	joined := make([]bool, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() { results[i], joined[i] = g.join(ctx, groupClaim(id)) })
	}
	wg.Wait()
	g.wait()
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"accepted-claim", "greeting-test"}) {
		t.Fatalf("want one review of both claims in obligation order, got %v", got)
	}
	for i, id := range ids {
		if !joined[i] || results[i].Err != nil || results[i].Decision.GetId() != "apply-"+id+"/decision" {
			t.Fatalf("%s got %v joined=%t", id, results[i], joined[i])
		}
	}
}

// A launched member that ends without reaching judgment releases its sibling, which is reviewed alone.
func TestReleaseGroupJudgesAloneAfterSiblingLeaves(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	g := newTestGroup(t, judge, "accepted-claim", "greeting-test")
	ctx := g.scope(t.Context(), []string{"accepted-claim", "greeting-test"})
	done := make(chan ReleaseVerdict, 1)
	go func() {
		v, _ := g.join(ctx, groupClaim("accepted-claim"))
		done <- v
	}()
	g.leave([]string{"greeting-test"})
	if v := <-done; v.Err != nil || v.Decision.GetId() != "apply-accepted-claim/decision" {
		t.Fatalf("lone claim: %v", v)
	}
	g.wait()
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"accepted-claim"}) {
		t.Fatalf("want one review of the remaining claim, got %v", got)
	}
}

// Sealing a drive releases every member it never launched.
func TestReleaseGroupSealReleasesUnlaunchedMembers(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	g := newTestGroup(t, judge, "accepted-claim", "greeting-test")
	ctx := g.scope(t.Context(), []string{"greeting-test"})
	done := make(chan ReleaseVerdict, 1)
	go func() {
		v, _ := g.join(ctx, groupClaim("greeting-test"))
		done <- v
	}()
	g.seal()
	if v := <-done; v.Err != nil {
		t.Fatalf("launched claim: %v", v)
	}
	g.wait()
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"greeting-test"}) {
		t.Fatalf("want a review of the launched claim only, got %v", got)
	}
}

// A cancelled waiter leaves the group before it fires. Its claim is never reviewed, its sibling is, and nothing
// reports success for the cancelled claim.
func TestReleaseGroupCancelledArrivalLeaves(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	g := newTestGroup(t, judge, "accepted-claim", "greeting-test")
	ctx := g.scope(t.Context(), []string{"accepted-claim", "greeting-test"})
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	v, joined := g.join(cancelled, groupClaim("accepted-claim"))
	if !joined || !errors.Is(v.Err, context.Canceled) || v.Decision != nil {
		t.Fatalf("cancelled claim: %v joined=%t", v, joined)
	}
	if v, joined = g.join(ctx, groupClaim("greeting-test")); !joined || v.Err != nil {
		t.Fatalf("sibling: %v joined=%t", v, joined)
	}
	g.wait()
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"greeting-test"}) {
		t.Fatalf("want a review of the live claim only, got %v", got)
	}
}

// A failed review fails every claim it carried. Nothing is synthesized for any of them.
func TestReleaseGroupFailureReachesEveryClaim(t *testing.T) {
	t.Parallel()
	for name, judge := range map[string]*releaseCalls{
		"review failed":    {err: proof.ErrUnavailable},
		"answer too short": {short: true},
	} {
		ids := []string{"accepted-claim", "greeting-test"}
		g := newTestGroup(t, judge, ids...)
		ctx := g.scope(t.Context(), ids)
		results := make([]ReleaseVerdict, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Go(func() { results[i], _ = g.join(ctx, groupClaim(id)) })
		}
		wg.Wait()
		g.wait()
		for i, v := range results {
			if v.Err == nil || v.Decision != nil || v.Verdicts != nil {
				t.Errorf("%s: claim %s got %v", name, ids[i], v)
			}
		}
	}
}

// A claim arriving after the review started, a repeated claim and an unknown obligation do not join. The caller
// reviews them alone.
func TestReleaseGroupRefusesLateArrivals(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	g := newTestGroup(t, judge, "accepted-claim")
	ctx := g.scope(t.Context(), []string{"accepted-claim"})
	if _, joined := g.join(ctx, groupClaim("unknown")); joined {
		t.Fatal("an unknown obligation joined")
	}
	if v, joined := g.join(ctx, groupClaim("accepted-claim")); !joined || v.Err != nil {
		t.Fatalf("first arrival: %v %t", v, joined)
	}
	if _, joined := g.join(ctx, groupClaim("accepted-claim")); joined {
		t.Fatal("a late arrival joined a finished review")
	}
	g.wait()
}

// Without a group for this exact stage, the coordinator still sends a release claim to the integrated review, alone.
func TestAssessReleaseOutsideAGroupReviewsAlone(t *testing.T) {
	t.Parallel()
	judge := &releaseCalls{}
	h := &ProofCoordinator{Release: judge}
	auth := proof.RunAuthority{}
	auth.Access.Stage = releaseKey(t)
	decision, _, err := h.assessRelease(t.Context(), auth, groupClaim("accepted-claim"))
	if err != nil || decision.GetId() != "apply-accepted-claim/decision" {
		t.Fatalf("lone review: %v %v", decision, err)
	}
	other := newTestGroup(t, judge, "greeting-test")
	other.key.Gate = "another"
	ctx := other.scope(t.Context(), []string{"greeting-test"})
	if _, _, err = h.assessRelease(ctx, auth, groupClaim("greeting-test")); err != nil {
		t.Fatal(err)
	}
	if got := judge.reviews(); len(got) != 2 || len(got[0]) != 1 || len(got[1]) != 1 {
		t.Fatalf("want two lone reviews, got %v", got)
	}
}

// With an integrated release review installed, no other judge may settle a release claim: neither a separate
// applicability service nor a separate review.
func TestIntegratedReleaseRefusesSeparateJudges(t *testing.T) {
	t.Parallel()
	replay := newProofReplay()
	judge := &releaseCalls{}
	replay.host.Release = judge
	replay.auth.Access.Stage = releaseKey(t)
	d := runDriver{host: replay.host, auth: replay.auth, work: replay.work}
	owner := replay.work.Owners[0]
	req, err := d.applicationRequest(owner, replay.work.Observations[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = d.assess(t.Context(), owner, req); !errors.Is(err, proof.ErrUnavailable) || replay.calls != 0 {
		t.Fatalf("a separate applicability judge ran: %v calls=%d", err, replay.calls)
	}
	review := d.record(req.Id+"/review", "Judge execution and assertion separately.", owner.Receiver)
	review.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver:  owner.Receiver,
		Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{}},
	}}
	if _, err = d.reviewDecision(t.Context(), review, nil); !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("a separate review judge ran: %v", err)
	}
	if got := judge.reviews(); len(got) != 0 {
		t.Fatalf("refusals reached the release review: %v", got)
	}
}

// releaseScheduler stands in for the run coordinator. Each offer delivers its consumers to the release review, as a
// finished execution does, unless its request is the one that fails before any judgment.
type releaseScheduler struct {
	proof.UnavailableRuns
	host *ProofCoordinator
	fail string
}

func (s *releaseScheduler) Offer(
	ctx context.Context,
	a proof.RunAuthority,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	var errs []error
	for _, set := range sets {
		if set.RequestID == s.fail {
			errs = append(errs, proof.ErrUnavailable)
			continue
		}
		for _, c := range set.Execution.GetConsumers() {
			claim := groupClaim(c.GetObligation())
			claim.Judgment.Request.GetRequest().Receiver = c
			_, _, err := s.host.assessRelease(ctx, a, claim)
			errs = append(errs, err)
		}
	}
	return make([]proof.RunWork, len(sets)), errors.Join(errs...)
}

// driveRelease drives two release members with different manifests, so each launches its own execution.
func driveRelease(t *testing.T, fail string) (*releaseCalls, error) {
	t.Helper()
	replay := newProofReplay()
	probe := &inventoryProbe{stageProbe: &stageProbe{offers: map[string]proof.RunAuthority{}}}
	probe.answerJSON = `{"status":"done","reason":"reviewed inventory","uncertainties":[],"choices":[` +
		`{"index":1,"action":"run","reason":"alpha reason","uncertainties":[],"basis":"","observation":""},` +
		`{"index":2,"action":"run","reason":"beta reason","uncertainties":[],"basis":"","observation":""}]}`
	replay.host.Services.Model = ProofModel{
		Steps: probe, Reader: probe, Access: replay.auth.Access,
		Start: StepStart{Epic: "yes", Caller: store.EpicCaller{Session: "session"}},
	}
	judge := &releaseCalls{}
	replay.host.Release = judge
	key := releaseKey(t)
	in := StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []StageMember{
			cleanSharedMember("alpha", "alpha-member", replay, sharedManifest("alpha-digest"), false),
			cleanSharedMember("beta", "beta-member", replay, sharedManifest("beta-digest"), false),
		},
	}
	driver := ProofStageDriver{Runs: replay.host, Scheduler: &releaseScheduler{host: replay.host, fail: fail}}
	_, err := driver.Drive(t.Context(), replay.auth, key, in)
	return judge, err
}

// Drive scopes its launches so independently executed release claims reach one review.
func TestReleaseDriveReviewsLaunchedClaimsTogether(t *testing.T) {
	t.Parallel()
	judge, err := driveRelease(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"alpha", "beta"}) {
		t.Fatalf("want one review of both release claims, got %v", got)
	}
}

// A member whose run fails before judgment cannot hold its sibling: the sibling is reviewed alone and the failure is
// returned.
func TestReleaseDriveFailedMemberNeverBlocksItsSibling(t *testing.T) {
	t.Parallel()
	judge, err := driveRelease(t, "beta")
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("lost the failed member: %v", err)
	}
	if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"alpha"}) {
		t.Fatalf("want a review of the surviving claim only, got %v", got)
	}
}

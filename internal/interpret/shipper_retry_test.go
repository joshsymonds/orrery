package interpret

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func shippingTag(t *testing.T) (*releaseWorld, store.NodeCheck) {
	t.Helper()
	w, _, first, second := shippingPair(t)
	ids := []string{runEpic, releaseSecondEpic}
	head := passShippingGates(t, w, ids, first, second)
	for _, id := range ids {
		if err := w.s.ReplaceReleaseSteps(
			t.Context(),
			id,
			[]store.EpicReleaseStep{pushMainStep(), tagKindStep()},
			releaseThen,
		); err != nil {
			t.Fatal(err)
		}
	}
	w.pass()
	carryPush(t, w, 2, head, 0)
	if len(w.fakes.checks.calls) != 4 {
		t.Fatalf("expected a shared tag after the push: %+v %s", w.fakes.checks.calls, w.logs)
	}
	tag := w.fakes.checks.calls[3]
	if _, err := w.runner.releaseLaunch(t.Context(), tag); err != nil {
		t.Fatal(err)
	}
	return w, tag
}

func TestShipperRetriedPeer(t *testing.T) {
	w, tag := shippingTag(t)
	ctx := t.Context()
	// Older controllers copied a failed tag to both Changes. Their next
	// attempts retain the selected merge and the push, but no node revision.
	peer := w.flowOf(releaseSecondEpic).Runs[0]
	if err := w.s.RecordRelease(ctx, releaseSecondEpic, store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 2, Attempt: peer.Attempt, Step: tagKindStep().Step,
		Start: tag.Revision, Head: tag.Revision, End: releaseCheckFailed, Reason: "tag refused", At: runClock(),
	}); err != nil {
		t.Fatal(err)
	}
	w.endCheck(tag.ID, 1, "", "tag refused")
	w.pass()
	ids := []string{runEpic, releaseSecondEpic}
	for _, id := range ids {
		if err := w.s.ReleaseEpic(ctx, id, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
			t.Fatal(err)
		}
	}
	log := w.pass()
	if len(w.fakes.checks.calls) != 5 {
		t.Fatalf("no tag retry after both resumes, publisher park %q: %s", w.flowOf(runEpic).Epic.Parked, log)
	}
	retry := w.fakes.checks.calls[4]
	if retry.ID == tag.ID || retry.Epic != runEpic || !slices.Equal(retry.Argv, tag.Argv) {
		t.Fatalf("expected only a fresh tag attempt: %+v", retry)
	}
	if _, err := w.runner.releaseLaunch(ctx, retry); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(w.ledger.requests, func(r ReleaseRequest) bool {
		return r.Change == releaseSecondEpic && r.Attempt == peer.Attempt+1 && r.Candidate == tag.Revision &&
			!r.AfterRelease
	}) {
		t.Fatal("retried without the peer's own proof")
	}
	w.endCheck(retry.ID, 0, "tag v0.1.1 on origin peels to "+tag.Revision, "")
	w.pass()
	for _, id := range ids {
		flow := w.flowOf(id)
		steps := releaseRunsOf(flow.Releases, store.ReleasePartStep)
		if flow.Epic.Phase != "released" || len(steps) != 3 || !steps[2].Passed ||
			steps[2].Attempt != flow.Runs[0].Attempt {
			t.Fatalf("%s failed to recover: %s %+v %s", id, flow.Epic.Phase, steps, w.logs)
		}
	}
}

func TestShipperStalePeerIsNotRunning(t *testing.T) {
	w, tag := shippingTag(t)
	peer := w.flowOf(releaseSecondEpic).Runs[0]
	if err := w.s.MarkCandidateStale(
		t.Context(),
		releaseSecondEpic,
		peer.Path,
		peer.Attempt,
		tag.Revision,
		"withdrawn",
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	_, err := w.runner.releaseLaunch(t.Context(), tag)
	if !errors.Is(err, proof.ErrStale) || !strings.Contains(err.Error(), releaseSecondEpic) {
		t.Fatalf("want refusal naming the stale peer, got %v", err)
	}
}

func TestShipperRetriedPeerNeedsFirstReview(t *testing.T) {
	t.Parallel()
	w, _, first, second := shippingPair(t)
	ctx := t.Context()
	w.runner.reviewers = &releaseReviewers{}
	execStoreFile(t, w.path, `INSERT INTO epic_reviewers
		(epic,position,name,enabled,stage,must,must_not,prompt,agent,model,tools,effort,limit_seconds,verify)
		VALUES ($1,1,'release',1,'["release"]','[]','[]','','','','[]','',0,0)`, releaseSecondEpic)
	head := passShippingGates(t, w, []string{runEpic, releaseSecondEpic}, first, second)
	w.pass()
	if len(w.fakes.steps.calls) != 2 || len(w.fakes.checks.calls) != 2 {
		t.Fatalf("publisher did not wait for peer review: %s", w.logs)
	}
	w.endStep(w.fakes.steps.calls[1].ID, "done", "done", map[string]any{"status": "done"})
	w.pass()
	if len(w.fakes.checks.calls) != 3 {
		t.Fatalf("no queued push: %s", w.logs)
	}
	push := w.fakes.checks.calls[2]
	peer := w.flowOf(releaseSecondEpic).Runs[0]
	if err := w.s.StopRelease(ctx, releaseSecondEpic, peer.Path, peer.Attempt, "interrupted", runClock()); err != nil {
		t.Fatal(err)
	}
	if err := w.s.ReleaseEpic(ctx, releaseSecondEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	if len(w.fakes.steps.calls) != 3 || w.fakes.steps.calls[2].Revision != head {
		t.Fatalf("no fresh review of %s: %s", head, w.logs)
	}
	if _, err := w.runner.releaseLaunch(ctx, push); err == nil {
		t.Fatal("used a previous attempt's review")
	}
	w.endStep(w.fakes.steps.calls[2].ID, "done", "done", map[string]any{"status": "done"})
	w.pass()
	if _, err := w.runner.releaseLaunch(ctx, push); !errors.Is(err, proof.ErrNotFound) {
		t.Fatalf("expected the new attempt to need its own proof: %v", err)
	}
	if err := w.runner.shipmentPeers(ctx, w.flowOf(runEpic).Epic, 1, head, authorizeShipment); err != nil {
		t.Fatalf("prove the resumed peer: %v", err)
	}
	if _, err := w.runner.releaseLaunch(ctx, push); err != nil {
		t.Fatalf("approved peer did not unblock the push: %v", err)
	}
}

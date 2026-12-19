package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestSelectedPeerFailure(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	peers := projectPeers(t, "", "", []string{store.TakeMainKind, "integrate", "integrate", "integrate"})
	a := peers[0]
	due := []string{"selected-race"}
	a.placement.coverage = map[string][]string{"go-selected": due}
	a.placement.failed = due[0]
	p := &admissionBarrier{groupPlacement: a.placement, queued: make(chan struct{}, 1), release: make(chan struct{})}
	a.runs.Services.Executor = p
	model := a.runs.Services.Model
	prompts := make(chan *proof.Record, len(peers))
	const cause = "race instrumentation failed"
	a.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := model.Decide(ctx, j)
		if review := r.GetDecision().GetReview(); review != nil && j.Request.Scope.Change == a.spec.Change {
			review.Execution.Outcome = v1.ProofRecord_OUTCOME_FAILED
			review.Execution.Reason = cause
			review.Assertion.Outcome = v1.ProofRecord_OUTCOME_FAILED
			review.Assertion.Reason = "race check failed"
			p.reviewed.Store(true)
		}
		if strings.Contains(j.Request.Reason, "Matching producer") {
			prompts <- j.Request
			if strings.Contains(j.Request.Reason, cause) {
				r.GetDecision().GetSelection().Dispositions[0].SeparateSample = proto.Bool(true)
			}
		}
		return r, err
	})
	done := make(chan error, len(peers))
	start := func(s *groupStage) {
		go func() {
			done <- s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
		}()
	}
	start(a)
	select {
	case <-p.queued:
	case err := <-done:
		t.Fatalf("producer never queued: %v", err)
	}
	for _, s := range peers[1:] {
		start(s)
		select {
		case req := <-prompts:
			if req.Scope.Change != s.spec.Change || strings.Contains(req.Reason, cause) {
				t.Fatalf("unexpected initial prompt %v", req)
			}
		case err := <-done:
			t.Fatalf("subscriber did not wait: %v", err)
		}
	}
	p.release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// One subscriber now owns the only available execution. The others
	// choose whether to join it with the failed review in view.
	for range len(peers) - 2 {
		select {
		case req := <-prompts:
			if !strings.Contains(req.Reason, cause) || !strings.Contains(req.Reason, "FAILED") ||
				!strings.Contains(req.Reason, a.spec.Change) ||
				!strings.Contains(strings.Join(req.GetRequest().GetSelection().Risks, " "), cause) {
				t.Errorf("missing earlier outcome in next selection: %s", req.Reason)
			}
		case err := <-done:
			t.Fatalf("unexpected receiver end: %v", err)
		}
	}
	p.failed = ""
	close(p.release)
	for range peers[1:] {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if p.early.Load() || p.launches.Load() != int64(len(peers)) {
		t.Fatalf("expected separately requested samples, launches=%d early=%t", p.launches.Load(), p.early.Load())
	}
}

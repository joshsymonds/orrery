package enginehost

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestConcurrentRecipeDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var d RecipeDiscovery
		var calls atomic.Int32
		gate := make(chan struct{})
		measure := func(ctx context.Context) (*v1.ProofRecord_Manifest, error) {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-gate:
				return &v1.ProofRecord_Manifest{Tree: "original"}, nil
			}
		}
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		end := make(chan error, 1)
		go func() { _, err := d.resolve(first, "suite", "member", measure); end <- err }()
		synctest.Wait()
		results := make(chan *v1.ProofRecord_Manifest, 5)
		for range 5 {
			go func() {
				m, err := d.resolve(t.Context(), "suite", "member", measure)
				if err != nil {
					t.Error(err)
				}
				results <- m
			}()
		}
		synctest.Wait()
		cancel()
		if err := <-end; !errors.Is(err, context.Canceled) {
			t.Fatalf("first caller %v", err)
		}
		close(gate)
		for range 5 {
			m := <-results
			if m.GetTree() != "original" {
				t.Fatalf("aliased result %v", m)
			}
			m.Tree = "changed"
		}
		if calls.Load() != 1 {
			t.Errorf("%d measurements", calls.Load())
		}
		if _, err := d.resolve(t.Context(), "suite", "member", measure); err != nil || calls.Load() != 2 {
			t.Error("live recheck lost", err)
		}
	})
}

type failedDiscovery struct {
	proof.UnavailableRuns
	probe RecipeDiscovery
	ready chan struct{}
	err   error
}

func (f *failedDiscovery) Apply(
	ctx context.Context,
	_ proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	_, err := f.probe.resolve(
		ctx,
		"suite",
		app.Request.GetRequest().GetReceiver().GetConsumerId(),
		func(context.Context) (*v1.ProofRecord_Manifest, error) {
			<-f.ready
			return nil, f.err
		},
	)
	return nil, proof.Receipt{}, err
}

func TestOneDiscoveryFailureAcrossReceivers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProofReplay()
		p.auth.Access.Authorizer = new(proofService)
		candidate := errors.New("remove step worktree example/candidate")
		reviewed := errors.New("remove step worktree example/reviewed")
		f := &failedDiscovery{ready: make(chan struct{}), err: errors.Join(candidate, reviewed)}
		p.host.Services.Application = f
		done := make(chan error, 1)
		go func() { done <- p.host.Resume(t.Context(), p.auth) }()
		synctest.Wait()
		if probe := f.probe.active["suite"]; probe == nil || probe.callers != len(p.work.Owners) {
			t.Fatal("receivers did not share discovery")
		}
		close(f.ready)
		err := <-done
		for _, cause := range []error{candidate, reviewed} {
			if !errors.Is(err, cause) || strings.Count(err.Error(), cause.Error()) != 1 {
				t.Fatalf("expected one copy of each failure: %v", err)
			}
		}
		if !strings.Contains(err.Error(), "yes") || !strings.Contains(err.Error(), "no") {
			t.Fatalf("lost affected receivers: %v", err)
		}
	})
}

type failedOffer struct {
	proof.UnavailableRuns
	err error
}

func (f failedOffer) Offer(context.Context, proof.RunAuthority, []proof.MemberSet) ([]proof.RunWork, error) {
	return []proof.RunWork{{Fence: proof.Fence{WorkID: "shared"}}}, f.err
}

func TestOneOfferFailureAcrossObligations(t *testing.T) {
	p := newProofReplay()
	manifest := sharedManifest("same")
	a, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("remove step worktree example/candidate")
	o := offers{
		d:   ProofStageDriver{Scheduler: failedOffer{err: cause}},
		key: proof.StageKey{Activation: a, Stage: TaskGate, Gate: "lint"},
		in: StageInventory{Members: []StageMember{
			cleanSharedMember("alpha", "a", p, manifest, true),
			cleanSharedMember("beta", "b", p, manifest, true),
		}},
		out: make([]StageOutcome, 2), errs: make([]error, 2),
	}
	for i := range o.out {
		o.out[i].Choice = &v1.ProofRecord_Disposition{Action: "run"}
	}
	o.launch(t.Context(), []int{0, 1})
	o.wg.Wait()
	err = errors.Join(o.errs...)
	if !errors.Is(err, cause) || strings.Count(err.Error(), cause.Error()) != 1 ||
		!strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
		t.Fatalf("expected one failure naming both obligations: %v", err)
	}
	for _, out := range o.out {
		if len(out.Work) != 1 || out.Work[0].WorkID != "shared" {
			t.Fatalf("lost shared work: %+v", out)
		}
	}
}

func TestDistinctDiscoveryFailuresSurviveDelivery(t *testing.T) {
	first, second := errors.New("same message"), errors.New("same message")
	a, b := &recipeProbe{err: first}, &recipeProbe{err: second}
	err := deliveryErrors(
		errors.Join(
			&discoveryError{a, "one"},
			&discoveryError{a, "two"},
			&discoveryError{b, "three"},
			proof.ErrStale,
		),
	)
	if !errors.Is(err, first) || !errors.Is(err, second) || !errors.Is(err, proof.ErrStale) ||
		strings.Count(err.Error(), "same message") != 2 {
		t.Fatalf("distinct failures: %v", err)
	}
}

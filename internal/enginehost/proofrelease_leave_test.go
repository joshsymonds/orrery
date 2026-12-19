package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/proof"
)

// Two owners of one release run end their deliveries before judgment: "no" names a member the observation does not
// report, and "yes" stops before judgment because no applicability service is installed. A claim from another launch
// already waits in the review. It is answered as soon as both owners' deliveries return, while their launch is still
// under way. Before, they left only when the whole launch returned, which waits on every owner of its run: an owner
// waiting in the review beside them never returned. synctest reports that wait as a deadlock.
func TestReleaseDeliveryLeavesAsEachOwnerReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		replay := newProofReplay()
		judge := &releaseCalls{}
		replay.host.Release = judge
		replay.auth.Access.Stage = releaseKey(t)
		for _, owner := range replay.work.Owners {
			owner.Receiver.Obligation = owner.Receiver.ConsumerId
		}
		replay.work.Owners[1].Expectation.GetExpectation().Member = "missing"
		g := newTestGroup(t, judge, "yes", "no", "sibling")
		launch := g.scope(t.Context(), []string{"yes", "no"})
		waiting := make(chan ReleaseVerdict, 1)
		go func() {
			v, _ := g.join(g.scope(t.Context(), []string{"sibling"}), groupClaim("sibling"))
			waiting <- v
		}()
		d := runDriver{host: replay.host, auth: replay.auth, work: replay.work}
		if err := d.deliver(launch); !errors.Is(err, proof.ErrUnavailable) {
			t.Fatalf("the owner stopped before judgment lost its cause: %v", err)
		}
		if v := <-waiting; v.Err != nil || v.Decision.GetId() != "apply-sibling/decision" {
			t.Fatalf("waiting claim: %v", v)
		}
		g.wait()
		if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"sibling"}) {
			t.Fatalf("want one review of the only claim that reached judgment, got %v", got)
		}
	})
}

// A launch whose run another drive already delivers leaves its release review before waiting for that drive. Its
// claims arrive, if at all, through the other drive's context, so its sibling's review never waits on it. Two reviews
// that each waited on a member delivered under the other would otherwise wait forever.
func TestReleaseLaunchLeavesWhenAnotherDriveDelivers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		judge := &releaseCalls{}
		g := newTestGroup(t, judge, "joined", "sibling")
		auth := proof.RunAuthority{}
		auth.Access.Stage = g.key
		auth.Access.Principal.ID = "session"
		fence := proof.Fence{WorkID: "work", Generation: 1}
		running := &proofDrive{stage: g.key, actor: "session", done: make(chan struct{})}
		h := &ProofCoordinator{active: map[proof.Fence]*proofDrive{fence: running}}
		joining := make(chan error, 1)
		go func() { joining <- h.drive(g.scope(t.Context(), []string{"joined"}), auth, fence) }()
		v, joined := g.join(g.scope(t.Context(), []string{"sibling"}), groupClaim("sibling"))
		if !joined || v.Err != nil || v.Decision.GetId() != "apply-sibling/decision" {
			t.Fatalf("sibling waited on a launch another drive delivers: %v joined=%t", v, joined)
		}
		close(running.done)
		if err := <-joining; err != nil {
			t.Fatalf("joining the running drive: %v", err)
		}
		g.wait()
		if got := judge.reviews(); len(got) != 1 || !slices.Equal(got[0], []string{"sibling"}) {
			t.Fatalf("want one review of the sibling alone, got %v", got)
		}
	})
}

type heldListing struct {
	proof.OwnershipStore
	reads   chan string
	unblock chan struct{}
}

func (l *heldListing) Recoverable(ctx context.Context, auth proof.RunAuthority) ([]proof.RunWork, error) {
	l.reads <- auth.Access.Principal.ID
	select {
	case <-l.unblock:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestReleaseRestartListsAfterTheOtherDriver(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		listing := &heldListing{reads: make(chan string, 3), unblock: make(chan struct{})}
		h := &ProofCoordinator{Release: &releaseCalls{}, Services: ProofRunServices{Ownership: listing}}
		var auth proof.RunAuthority
		auth.Access.Stage = releaseKey(t)
		auth.Access.Principal.ID = "director"
		done := make(chan error, 3)
		resume := func(ctx context.Context) { done <- h.ResumeRelease(ctx, []proof.RunAuthority{auth}) }
		go resume(t.Context())
		<-listing.reads
		go resume(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		go resume(ctx)
		synctest.Wait()
		if n := len(listing.reads); n != 0 {
			t.Errorf("same stage began %d overlapping ownership reads", n)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("waiting restart: %v", err)
		}
		close(listing.unblock)
		if err := errors.Join(<-done, <-done); err != nil || len(listing.reads) != 1 {
			t.Fatalf("want one fresh read after resumption, got %d: %v", len(listing.reads), err)
		}
	})
}

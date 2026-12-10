package planner

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkAlertID asserts that the alert id of n, as Notify is given it, and the alert id of the notice RestoreNotice
// rebuilds from n's source data are both want.
func checkAlertID(t *testing.T, n route.Notice, want string) {
	t.Helper()
	if n.AlertID != want {
		t.Errorf("notified alert id = %q, want %q", n.AlertID, want)
	}
	restored, err := RestoreNotice(context.Background(), n.Source.Data, claimedAt().Unix())
	if err != nil {
		t.Fatalf("RestoreNotice: %v", err)
	}
	if restored.AlertID != want {
		t.Errorf("restored alert id = %q, want %q", restored.AlertID, want)
	}
}

// A turn that frees with a park tells the steerer of it, so the notice the park routes carries the tell's notice id.
func TestRouterInboxEpicTurnCarriesItsNoticeID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "credit ran out", Park: "credit ran out",
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	router := &fakeAttentionRouter{}

	attentionOver(s, router).pass(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("notices after one pass = %d, want exactly one", len(router.notices))
	}
	checkAlertID(t, router.notices[0], tellNoticeID(runnerEpicID, 1))
}

func TestRouterInboxEpicTellCarriesItsNoticeID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	endWorkTurn(t, s, claimedAt())
	tellRunner(t, s, "synthetic tell", claimedAt().Add(time.Second))
	tells := untoldTellsOfRunner(t, s)
	if len(tells) != 1 {
		t.Fatalf("untold tells = %+v, want exactly one", tells)
	}
	router := &fakeAttentionRouter{}

	attentionOver(s, router).pass(ctx)

	checkAlertID(t, noticeEndingWith(t, router, "synthetic tell"), tellNoticeID(runnerEpicID, tells[0].Seq))
}

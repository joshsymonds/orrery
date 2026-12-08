package planner

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// finishedAcrossRestart runs one attention pass over refuse, routed to the inbox of a first router that is killed
// before the inbox settles its alert. A restarted router raises the alert again, and the inbox's settle then ends the
// row. It returns the restarted router and the desk and inbox both routers raised into.
func finishedAcrossRestart(t *testing.T, s *store.Store, refuse *refusingMarkStore) (*route.Router, *postedDesk) {
	t.Helper()
	ctx := context.Background()
	desk := &postedDesk{}
	refusedPass(ctx, storedRouter(t, s, desk), refuse)
	if n := desk.raises(); n != 1 {
		t.Fatalf("alerts raised before the restart = %d, want one", n)
	}

	restarted := storedRouter(t, s, desk)
	restarted.Wait()
	if n := desk.raises(); n != 2 {
		t.Fatalf("alerts raised after the restart = %d, want the one raised again", n)
	}
	desk.settle()
	restarted.Wait()
	rows, err := s.Notices(ctx)
	if err != nil {
		t.Fatalf("Notices: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("stored rows after the inbox settled the alert = %d, want none", len(rows))
	}
	return restarted, desk
}

func TestRouterFirstRowWriteOfAMarkedNoticeLeavesItsTurnTold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, askingTurn(), claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	stored := epicNotice{
		ID: turnNoticeID(runnerEpicID, turn, needQuestions), Epic: runnerEpicID, Title: "Plan the runner",
		Body: "Q1: which store?",
	}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	incoming := attentionNotice(stored)
	incoming.Source = route.Source{Kind: EpicSource, Data: data}
	incoming.Told = &store.ToldMark{Epic: runnerEpicID, Seq: turn}
	router := storedRouter(t, s, &postedDesk{})

	router.Notify(ctx, incoming)
	router.Wait()

	if turns := epicOf(t, s).Turns; len(turns) != 1 || !turns[0].Told {
		t.Errorf("turns after the marked notice's first row write = %+v, want the turn told", turns)
	}
}

func TestAttentionMarksTheLatestTurnToldInTheWriteOfItsNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, askingTurn(), claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	refusedPass(ctx, storedRouter(t, s, &postedDesk{}), &refusingMarkStore{Store: s, refuseTurn: true})

	if turns := epicOf(t, s).Turns; len(turns) != 1 || !turns[0].Told {
		t.Errorf("turns after a pass whose MarkTold is refused = %+v, want the turn told by its notice's write", turns)
	}
}

func TestAttentionMarksEachTellToldInTheWriteOfItsNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	endWorkTurn(t, s, claimedAt())
	tellRunner(t, s, "tell", claimedAt().Add(time.Second))

	refusedPass(ctx, storedRouter(t, s, &postedDesk{}), &refusingMarkStore{Store: s, refuseTell: true})

	if tells := untoldTellsOfRunner(t, s); len(tells) != 0 {
		t.Errorf("untold tells after a pass whose MarkTellTold is refused = %+v, want none", tells)
	}
}

func TestAttentionDoesNotRouteATurnAgainAfterARestartFinishedItsNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, askingTurn(), claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	restarted, desk := finishedAcrossRestart(t, s, &refusingMarkStore{Store: s, refuseTurn: true})

	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if n := desk.raises(); n != 2 {
		t.Errorf("alerts raised after the next pass = %d, want still two: the one raised and the one raised again", n)
	}
}

func TestAttentionDoesNotRouteATellAgainAfterARestartFinishedItsNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	endWorkTurn(t, s, claimedAt())
	tellRunner(t, s, "tell", claimedAt().Add(time.Second))
	restarted, desk := finishedAcrossRestart(t, s, &refusingMarkStore{Store: s, refuseTell: true})

	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if n := desk.raises(); n != 2 {
		t.Errorf("alerts raised after the next pass = %d, want still two: the one raised and the one raised again", n)
	}
	if tells := untoldTellsOfRunner(t, s); len(tells) != 0 {
		t.Errorf("untold tells after the next pass = %+v, want none", tells)
	}
}

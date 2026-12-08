package planner

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// refusingMarkStore is the AttentionStore of the restart tests. While refuseTurn is set its MarkTold fails, and while
// refuseTell is set its MarkTellTold fails, as a kill between a route and its told marker leaves them. Its other
// methods are the real store's.
type refusingMarkStore struct {
	*store.Store
	refuseTurn bool
	refuseTell bool
}

// MarkTold marks the turn in the real store, or fails while refuseTurn is set.
func (s *refusingMarkStore) MarkTold(ctx context.Context, epic string, seq int64) error {
	if s.refuseTurn {
		return errors.New("mark refused")
	}
	return s.Store.MarkTold(ctx, epic, seq)
}

// MarkTellTold marks the tell in the real store, or fails while refuseTell is set.
func (s *refusingMarkStore) MarkTellTold(ctx context.Context, epic string, seq int64) error {
	if s.refuseTell {
		return errors.New("mark refused")
	}
	return s.Store.MarkTellTold(ctx, epic, seq)
}

// postedDesk is the desk and the alert inbox of the restart tests. It records each notice posted to the desk and each
// alert raised, including each raise again after a restart. It holds each raise's settled call, so a window a kill
// leaves open stays open until a test runs settle, which the inbox's report that it settled an alert would do.
type postedDesk struct {
	mu      sync.Mutex
	posted  []deskstream.Notice
	raised  []alertinbox.Alert
	settles []func()
}

// Post records dn.
func (d *postedDesk) Post(dn deskstream.Notice) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.posted = append(d.posted, dn)
}

// Desk reports no web input, so the desk is away.
func (d *postedDesk) Desk() int64 {
	return 0
}

// Raise records a and holds settled until settle runs it.
func (d *postedDesk) Raise(_ context.Context, a alertinbox.Alert, settled func()) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.raised = append(d.raised, a)
	d.settles = append(d.settles, settled)
	return nil
}

// SeenKey does nothing: no test of the restart tests sees a notice.
func (d *postedDesk) SeenKey(context.Context, notice.Key, int64) {}

// settle runs the settled calls held so far, outside the lock.
func (d *postedDesk) settle() {
	d.mu.Lock()
	settles := d.settles
	d.settles = nil
	d.mu.Unlock()
	for _, settled := range settles {
		settled()
	}
}

// alertIDs returns the distinct ids of the alerts raised, in the order each was first raised.
func (d *postedDesk) alertIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var ids []string
	for _, a := range d.raised {
		if !slices.Contains(ids, a.ID) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// raises returns how many times an alert was raised, a raise again after a restart included.
func (d *postedDesk) raises() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.raised)
}

// discardLines is the Recorder of the restart tests, which read no notice log.
type discardLines struct{}

// Write discards line.
func (discardLines) Write(route.Line) error {
	return nil
}

// neverFires is the After of the restart tests. A timer it arms never runs.
func neverFires(time.Duration, func()) func() bool {
	return func() bool { return true }
}

// storedRouter returns a route.Router attached to s, as a started daemon has, that raises each notice in desk.
func storedRouter(t *testing.T, s *store.Store, desk *postedDesk) *route.Router {
	t.Helper()
	router := route.New(route.Config{
		Now:     claimedAt,
		After:   neverFires,
		Desk:    desk,
		Log:     discardLines{},
		Rebuild: map[string]route.Rebuild{EpicSource: RestoreNotice},
		// The store-call bound never fires: a row write slower than the real bound under load would read as failed and
		// leave no row for the restarted router to restore.
		StoreAfter: neverFires,
		Inbox:      desk,
	})
	router.Attach(context.Background(), s)
	return router
}

// refusedPass runs one pass of an Attention over refuse, routed to router, and waits for the routing it started.
func refusedPass(ctx context.Context, router *route.Router, refuse *refusingMarkStore) {
	NewAttention(AttentionConfig{Store: refuse, Router: router, Now: claimedAt}).pass(ctx)
	router.Wait()
}

func TestAttentionRoutesALimitOnceAcrossARestartThatFollowsTheRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true,
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	closeRunnerDueRows(ctx, t, s)
	desk := &postedDesk{}
	refusedPass(ctx, storedRouter(t, s, desk), &refusingMarkStore{Store: s, refuseTurn: true})
	if n := len(desk.alertIDs()); n != 1 {
		t.Fatalf("alerts raised before the restart = %d, want exactly one", n)
	}

	restarted := storedRouter(t, s, desk)
	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if ids := desk.alertIDs(); len(ids) != 1 {
		t.Errorf("alerts raised after the restart = %v, want still one", ids)
	}
	if turns := epicOf(t, s).Turns; len(turns) != 1 || !turns[0].Told {
		t.Errorf("turns = %+v, want one turn marked told", turns)
	}
}

func TestAttentionRoutesQuestionsOnceAcrossARestartThatFollowsTheRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, askingTurn(), claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	desk := &postedDesk{}
	refusedPass(ctx, storedRouter(t, s, desk), &refusingMarkStore{Store: s, refuseTurn: true})
	if n := len(desk.alertIDs()); n != 1 {
		t.Fatalf("alerts raised before the restart = %d, want exactly one", n)
	}

	restarted := storedRouter(t, s, desk)
	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if ids := desk.alertIDs(); len(ids) != 1 {
		t.Errorf("alerts raised after the restart = %v, want still one", ids)
	}
	if turns := epicOf(t, s).Turns; len(turns) != 1 || !turns[0].Told {
		t.Errorf("turns = %+v, want one turn marked told", turns)
	}
}

func TestAttentionRoutesATellOnceAcrossARestartThatFollowsTheRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	endWorkTurn(t, s, claimedAt())
	tellRunner(t, s, "tell", claimedAt().Add(time.Second))
	desk := &postedDesk{}
	refusedPass(ctx, storedRouter(t, s, desk), &refusingMarkStore{Store: s, refuseTell: true})
	if n := len(desk.alertIDs()); n != 1 {
		t.Fatalf("alerts raised before the restart = %d, want exactly one", n)
	}

	restarted := storedRouter(t, s, desk)
	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if ids := desk.alertIDs(); len(ids) != 1 {
		t.Errorf("alerts raised after the restart = %v, want still one", ids)
	}
	if tells := untoldTellsOfRunner(t, s); len(tells) != 0 {
		t.Errorf("untold tells after the restart = %+v, want none", tells)
	}
}

func TestAttentionRoutesALaterTurnAfterARestartThatFollowedARoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, turn, askingTurn(), claimedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	desk := &postedDesk{}
	refusedPass(ctx, storedRouter(t, s, desk), &refusingMarkStore{Store: s, refuseTurn: true})
	restarted := storedRouter(t, s, desk)
	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()
	if ids := desk.alertIDs(); len(ids) != 1 {
		t.Fatalf("alerts raised after the restart = %v, want exactly one", ids)
	}

	if _, err := s.AnswerQuestion(
		ctx, runnerEpicID, "answer-1", "use the store", 1, store.ChoiceOther, store.Maker{},
		claimedAt()); err != nil {
		t.Fatalf("AnswerQuestion: %v", err)
	}
	later := claimAttentionTurn(t, s)
	if err := s.CompleteTurn(ctx, runnerEpicID, later, store.EpicPlan{
		Questions: []store.EpicQuestionInput{shapedQuestion("which-ticket", "which ticket?")}, Outcome: "wait",
	}, claimedAt()); err != nil {
		t.Fatalf("CompleteTurn of the later turn: %v", err)
	}

	attentionOver(s, restarted).pass(ctx)
	restarted.Wait()

	if n := len(desk.alertIDs()); n != 2 {
		t.Errorf("alerts raised after the later turn = %d, want the later turn's alert raised", n)
	}
}

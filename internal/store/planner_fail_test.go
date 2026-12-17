package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// failedAt is the second the failure and free tests stamp on an ended turn.
func failedAt() time.Time {
	return time.Unix(1700000700, 0)
}

// triggerRows returns the epic_triggers rows of claimEpic: the created trigger and t2, each in state and turn.
func triggerRows(state string, turn int64) [][]any {
	return [][]any{
		{claimEpic, createdTriggerID, createdTriggerCause, state, turn, int64(1700000000)},
		{claimEpic, "t2", "test trigger", state, turn, int64(1700000000)},
	}
}

// claimAndFail claims a turn of claimEpic and fails it with reason.
func claimAndFail(t *testing.T, s *Store, reason string) {
	t.Helper()
	turn, err := s.ClaimTurn(context.Background(), claimEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.FailTurn(context.Background(), claimEpic, turn.Seq, reason, failedAt()); err != nil {
		t.Fatalf("FailTurn of turn %d: %v", turn.Seq, err)
	}
}

// epicFlags reads the paused flag and the park reason of claimEpic.
func epicFlags(t *testing.T, s *Store) (int64, string) {
	t.Helper()
	var paused int64
	var parked string
	err := s.db.QueryRow(`SELECT paused, parked FROM epics WHERE id = $1`, claimEpic).Scan(&paused, &parked)
	if err != nil {
		t.Fatalf("read paused and parked of %s: %v", claimEpic, err)
	}
	return paused, parked
}

// parkEpic sets the park reason of epic id to reason by writing its row directly, so the fixture adds no turn.
func parkEpic(t *testing.T, s *Store, id, reason string) {
	t.Helper()
	const park = "UPDATE epics SET parked = $1 WHERE id = $2"
	if _, err := s.fixtureExec(context.Background(), park, reason, id); err != nil {
		t.Fatalf("park epic %s: %v", id, err)
	}
}

// storedTurnReason reads the reason of turn seq of epic id.
func storedTurnReason(t *testing.T, s *Store, id string, seq int64) string {
	t.Helper()
	var reason string
	err := s.db.QueryRow(`SELECT reason FROM epic_turns WHERE epic = $1 AND seq = $2`, id, seq).Scan(&reason)
	if err != nil {
		t.Fatalf("read reason of turn %d of %s: %v", seq, id, err)
	}
	return reason
}

func TestFailTurnStoresTheReasonAndFreesItsTriggersToPending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.FailTurn(ctx, id, 1, "return had no outline", failedAt()); err != nil {
		t.Fatalf("FailTurn: %v", err)
	}

	wantTurns := [][]any{
		{id, int64(1), "", "failed", "return had no outline", int64(len(seededDecisions())), "", "",
			int64(1700000500), int64(1700000700), int64(0), int64(0), int64(0)},
	}
	if got := rowsOf(t, s.db.DB, "epic_turns"); !reflect.DeepEqual(got, wantTurns) {
		t.Errorf("epic_turns after FailTurn = %v, want %v", got, wantTurns)
	}
	if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, triggerRows("pending", 0)) {
		t.Errorf("epic_triggers after FailTurn = %v, want %v", got, triggerRows("pending", 0))
	}

	turn, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute))
	if err != nil {
		t.Fatalf("ClaimTurn after FailTurn: %v", err)
	}
	if turn.Seq != 2 {
		t.Errorf("ClaimTurn after FailTurn seq = %d, want 2", turn.Seq)
	}
	if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, triggerRows("claimed", 2)) {
		t.Errorf("epic_triggers after ClaimTurn of turn 2 = %v, want %v", got, triggerRows("claimed", 2))
	}
}

// TestFailTurnCapsTheReasonAt1024Bytes: a reason longer than 1024 bytes keeps its first 256 bytes, the line that counts
// the bytes cut, and its newest bytes, 1024 in all, where it kept its first 1024 bytes.
func TestFailTurnCapsTheReasonAt1024Bytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.FailTurn(ctx, id, 1, strings.Repeat("x", 2000), failedAt()); err != nil {
		t.Fatalf("FailTurn: %v", err)
	}

	want := strings.Repeat("x", 512) + "\n[993 bytes cut]\n" + strings.Repeat("x", 495)
	if got := storedTurnReason(t, s, id, 1); got != want {
		t.Errorf("stored reason of a 2000-byte FailTurn = %q (%d bytes), want its first 512 bytes and its newest 495 "+
			"around the cut line, 1024 bytes", got, len(got))
	}
}

// TestFailTurnCapsTheReasonAtARuneBoundary: each cut of a reason longer than 1024 bytes falls between runes.
func TestFailTurnCapsTheReasonAtARuneBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	// Each 界 is three bytes. The first line keeps 170 runes, 510 bytes, since byte 512 falls inside the 171st, and the
	// end's 496 bytes start inside a rune, so it keeps the 165 runes after it: 1023 bytes with the cut line.
	if err := s.FailTurn(ctx, id, 1, strings.Repeat("界", 700), failedAt()); err != nil {
		t.Fatalf("FailTurn: %v", err)
	}

	want := strings.Repeat("界", 170) + "\n[1095 bytes cut]\n" + strings.Repeat("界", 165)
	if got := storedTurnReason(t, s, id, 1); got != want {
		t.Errorf("stored reason of a 2100-byte FailTurn = %q (%d bytes), want 170 runes of 界, the cut line and 165 "+
			"runes (1023 bytes)", got, len(got))
	}
}

func TestPlannerInfoThreeFailedTurnsInARowLeaveTheEpicUnparked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)

	claimAndFail(t, s, "first failure")
	claimAndFail(t, s, "second failure")
	claimAndFail(t, s, "third failure")
	if _, parked := epicFlags(t, s); parked != "" {
		t.Errorf("parked after three failed turns = %q, want unparked", parked)
	}
	if _, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute)); err != nil {
		t.Errorf("ClaimTurn after three failed turns: %v, want the epic claimable", err)
	}

	history, err := s.EpicHistory(ctx, id)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	texts := make([]string, 0, len(history.Tells))
	for _, tell := range history.Tells {
		texts = append(texts, tell.Text)
	}
	want := []string{
		"planner turn 1 failed: first failure",
		"planner turn 2 failed: second failure",
		"planner turn 3 failed: third failure",
	}
	if !reflect.DeepEqual(texts, want) {
		t.Errorf("tells after three failed turns = %q, want %q", texts, want)
	}
}

func TestFreeTurnFreesItsTriggersAndStoresItsReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.FreeTurn(ctx, id, 1, TurnFree{Reason: "rate limited"}, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}

	wantTurns := [][]any{
		{id, int64(1), "", "free", "rate limited", int64(len(seededDecisions())), "", "",
			int64(1700000500), int64(1700000700), int64(0), int64(0), int64(0)},
	}
	if got := rowsOf(t, s.db.DB, "epic_turns"); !reflect.DeepEqual(got, wantTurns) {
		t.Errorf("epic_turns after FreeTurn = %v, want %v", got, wantTurns)
	}
	if got := rowsOf(t, s.db.DB, "epic_triggers"); !reflect.DeepEqual(got, triggerRows("pending", 0)) {
		t.Errorf("epic_triggers after FreeTurn = %v, want %v", got, triggerRows("pending", 0))
	}
	if paused, parked := epicFlags(t, s); paused != 0 || parked != "" {
		t.Errorf("epic after FreeTurn with no Pause or Park: paused = %d, parked = %q, want 0 and empty",
			paused, parked)
	}
	if turn, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute)); err != nil || turn.Seq != 2 {
		t.Errorf("ClaimTurn after FreeTurn = seq %d, %v, want seq 2 and no error", turn.Seq, err)
	}
}

func TestFreeTurnWithPausePausesTheEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.FreeTurn(ctx, id, 1, TurnFree{Reason: "stopped", Pause: true}, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}

	if paused, parked := epicFlags(t, s); paused != 1 || parked != "" {
		t.Errorf("epic after FreeTurn with Pause: paused = %d, parked = %q, want 1 and empty", paused, parked)
	}
	if _, err := s.ClaimTurn(ctx, id, claimedAt().Add(time.Minute)); !errors.Is(err, ErrNotClaimable) {
		t.Errorf("ClaimTurn of a paused epic err = %v, want ErrNotClaimable", err)
	}
}

func TestFreeTurnWithParkParksTheEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	free := TurnFree{Reason: "agent unresolved", Park: "no planner role"}
	if err := s.FreeTurn(ctx, id, 1, free, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}

	if paused, parked := epicFlags(t, s); paused != 0 || parked != "no planner role" {
		t.Errorf("epic after FreeTurn with Park: paused = %d, parked = %q, want 0 and %q", paused, parked,
			"no planner role")
	}
}

// TestFreeTurnWithParkCapsTheParkReasonAt1024Bytes: a park reason longer than 1024 bytes keeps its first 256 bytes and
// its end around the cut line, as a turn's reason does.
func TestFreeTurnWithParkCapsTheParkReasonAt1024Bytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}

	if err := s.FreeTurn(ctx, id, 1, TurnFree{Park: strings.Repeat("y", 2000)}, failedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}

	want := strings.Repeat("y", 512) + "\n[993 bytes cut]\n" + strings.Repeat("y", 495)
	if _, parked := epicFlags(t, s); parked != want {
		t.Errorf("parked reason of a 2000-byte FreeTurn Park = %q (%d bytes), want its first 512 bytes and its newest "+
			"495 around the cut line", parked, len(parked))
	}
}

func TestFailAndFreeTurnRefuseATurnThatIsNotRunningAndWriteNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	before := planRowsOf(t, s)
	pausedBefore, parkedBefore := epicFlags(t, s)

	calls := map[string]func() error{
		"FailTurn of succeeded turn": func() error {
			return s.FailTurn(ctx, id, 1, "late", failedAt())
		},
		"FailTurn of missing turn": func() error {
			return s.FailTurn(ctx, id, 9, "late", failedAt())
		},
		"FreeTurn of succeeded turn": func() error {
			return s.FreeTurn(ctx, id, 1, TurnFree{Reason: "late", Pause: true, Park: "late"}, failedAt())
		},
		"FreeTurn of missing turn": func() error {
			return s.FreeTurn(ctx, id, 9, TurnFree{Reason: "late", Pause: true, Park: "late"}, failedAt())
		},
	}
	for name, call := range calls {
		if err := call(); !errors.Is(err, ErrTurnNotRunning) {
			t.Errorf("%s err = %v, want ErrTurnNotRunning", name, err)
		}
	}

	if got := planRowsOf(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("plan rows after refused turn ends = %v, want %v", got, before)
	}
	if paused, parked := epicFlags(t, s); paused != pausedBefore || parked != parkedBefore {
		t.Errorf("epic after refused turn ends: paused = %d, parked = %q, want %d and %q", paused, parked,
			pausedBefore, parkedBefore)
	}
}

package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// dueResetA is the earlier known reset of the due tests and dueResetB a later one, as unix seconds.
const (
	dueResetA int64 = 1_700_003_600
	dueResetB int64 = 1_700_007_200
)

// The ids of the due rows the tests expect. Each is the lowercase sha256 of the namespace, kind, target and reset
// joined with NUL, computed outside the package so the tests do not repeat the derivation they check.
const (
	dueStepS1A = "a871c9616a431ad87493113e632ebf69edfd845012f6fdf868f02f3d545944c2"
	dueStepS1B = "c6140e4389c001be725377d4a78e54c2343968b8a12322214048f22518eaf926"
	dueStepS2A = "1cc74325c6ffbd12c23f3ac9bd2f64b2a13238c4f2711be3054bc883ab4a266d"
)

// stepLimitAt is the StepLoop that limits step id by a usage limit that resets at the unix second resets.
func stepLimitAt(id string, resets int64) StepLoop {
	return StepLoop{ID: id, Limited: true, LimitKind: "usage", LimitResets: time.Unix(resets, 0)}
}

// openDueStore opens a migrated store that holds the steps s1 and s2.
func openDueStore(t *testing.T) *Store {
	t.Helper()
	s := openSyncStore(t)
	applyDue(t, s, stepAddOf("s1"), stepAddOf("s2"))
	return s
}

// applyDue applies ops to s in one write at the engine's test time, failing the test on error.
func applyDue(t *testing.T, s *Store, ops ...EngineOp) {
	t.Helper()
	if err := s.ApplyEngine(context.Background(), ops, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// dueIDs returns the ids of the due rows of s in listing order, failing the test on error.
func dueIDs(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.DueResumes(context.Background())
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

// dueStateOf returns the state of the due row id, failing the test when there is no such row.
func dueStateOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	row, err := s.fixtureQueries().GetDueResume(context.Background(), id)
	if err != nil {
		t.Fatalf("GetDueResume %s: %v", id, err)
	}
	return row.State
}

func TestLimitedStepLoopStoresItsDueRowInTheSameWrite(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1A}) {
		t.Fatalf("due rows after the limit = %v, want [%s]", got, dueStepS1A)
	}
	row, err := s.fixtureQueries().GetDueResume(context.Background(), dueStepS1A)
	if err != nil {
		t.Fatalf("GetDueResume: %v", err)
	}
	want := sqlcgen.DueResume{ID: dueStepS1A, Kind: "step", Target: "s1", Resets: dueResetA, State: "due"}
	if row != want {
		t.Fatalf("GetDueResume = %+v, want %+v", row, want)
	}
}

func TestDueRowRollsBackWithAFailedLimitWrite(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	err := s.ApplyEngine(context.Background(), []EngineOp{
		stepLimitAt("s1", dueResetA),
		stepLimitAt("missing", dueResetA),
	}, engineNowAt())
	if !errors.Is(err, ErrNoStep) {
		t.Fatalf("ApplyEngine with a missing step = %v, want ErrNoStep", err)
	}
	if got := dueIDs(t, s); len(got) != 0 {
		t.Fatalf("due rows after the failed write = %v, want none", got)
	}
}

func TestLimitedStepLoopWithSameResetAddsNoSecondDueRow(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	applyDue(t, s, stepLimitAt("s1", dueResetA))

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1A}) {
		t.Fatalf("due rows after the same limit twice = %v, want [%s]", got, dueStepS1A)
	}
}

func TestLimitedStepLoopWithEarlierOrEqualResetAddsNoDueRow(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetB))
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1B}) {
		t.Fatalf("due rows after an earlier reset = %v, want [%s]", got, dueStepS1B)
	}

	applyDue(t, s, stepLimitAt("s1", dueResetB))
	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1B}) {
		t.Fatalf("due rows after an equal reset = %v, want [%s]", got, dueStepS1B)
	}
}

func TestLimitedStepLoopWithLaterResetAddsSecondDueRow(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	applyDue(t, s, stepLimitAt("s1", dueResetB))

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1A, dueStepS1B}) {
		t.Fatalf("due rows after a later reset = %v, want [%s %s]", got, dueStepS1A, dueStepS1B)
	}
}

// TestStepLoopWithUnknownResetAddsOneProbeRow: a limit with no known reset stores the step's probe row, stored at the
// write's time, once however often the loop state is stored while the limit holds, and a loop state with no limit adds
// none.
func TestStepLoopWithUnknownResetAddsOneProbeRow(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, StepLoop{ID: "s1", Limited: true, LimitKind: "usage"})
	applyDue(t, s, StepLoop{ID: "s1", Limited: true, LimitKind: "usage"})
	applyDue(t, s, StepLoop{ID: "s2", LimitResets: time.Unix(dueResetA, 0)})

	rows, err := s.DueResumes(context.Background())
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	want := []DueResume{{
		ID: probeDueID(dueKindStep, "s1", 1), Kind: dueKindStep, Target: "s1", Probe: true,
		Since: time.Unix(engineNowAt().Unix(), 0), Attempt: 1, Chain: 1,
	}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("due rows for an unknown reset and no limit = %+v, want %+v", rows, want)
	}
}

// TestClosedDueRowStaysClosedForItsReset is the once-per-reset rule: a limit that repeats a reset whose row was
// closed adds no row, so the step is not resumed again before its real reset.
func TestClosedDueRowStaysClosedForItsReset(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	if err := s.CloseDueResume(context.Background(), dueStepS1A); err != nil {
		t.Fatalf("CloseDueResume: %v", err)
	}
	applyDue(t, s, stepLimitAt("s1", dueResetA))

	if got := dueIDs(t, s); len(got) != 0 {
		t.Fatalf("due rows after closing and repeating the reset = %v, want none", got)
	}
	if state := dueStateOf(t, s, dueStepS1A); state != "done" {
		t.Fatalf("state of the closed row = %q, want done", state)
	}
}

func TestDueResumesListOnlyDueRowsOldestResetFirst(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetB))
	applyDue(t, s, stepLimitAt("s2", dueResetA))

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS2A, dueStepS1B}) {
		t.Fatalf("due rows = %v, want the oldest reset first [%s %s]", got, dueStepS2A, dueStepS1B)
	}

	if err := s.CloseDueResume(context.Background(), dueStepS2A); err != nil {
		t.Fatalf("CloseDueResume: %v", err)
	}
	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS1B}) {
		t.Fatalf("due rows after closing %s = %v, want [%s]", dueStepS2A, got, dueStepS1B)
	}
	if state := dueStateOf(t, s, dueStepS2A); state != "done" {
		t.Fatalf("state of %s after close = %q, want done", dueStepS2A, state)
	}
}

func TestStepEndClosesOnlyThatStepsDueRows(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	applyDue(t, s, stepLimitAt("s1", dueResetB))
	applyDue(t, s, stepLimitAt("s2", dueResetA))
	applyDue(t, s, StepEnd{ID: "s1", End: "done", Status: "passed", Reason: "gate green"})

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS2A}) {
		t.Fatalf("due rows after s1 ends = %v, want [%s]", got, dueStepS2A)
	}
	for _, id := range []string{dueStepS1A, dueStepS1B} {
		if state := dueStateOf(t, s, id); state != "done" {
			t.Fatalf("state of s1's row %s = %q, want done", id, state)
		}
	}
}

// TestStepDueClosedByEngineOpMarksOnlyThatStepsRowsDone is the step-close engine op: it closes every due row of the
// step without naming their ids, and leaves another step's rows due.
func TestStepDueClosedByEngineOpMarksOnlyThatStepsRowsDone(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, stepLimitAt("s1", dueResetA))
	applyDue(t, s, stepLimitAt("s1", dueResetB))
	applyDue(t, s, stepLimitAt("s2", dueResetA))
	applyDue(t, s, StepDueResumesClosed{ID: "s1"})

	if got := dueIDs(t, s); !reflect.DeepEqual(got, []string{dueStepS2A}) {
		t.Fatalf("due rows after closing s1's rows = %v, want [%s]", got, dueStepS2A)
	}
	for _, id := range []string{dueStepS1A, dueStepS1B} {
		if state := dueStateOf(t, s, id); state != "done" {
			t.Fatalf("state of s1's row %s = %q, want done", id, state)
		}
	}
}

// TestLimitAfterStepEndAddsNoDueRow covers a limit that reaches the store after the step has ended: StepEnd already
// closed the step's rows, so a row stored now would stay due for a step that is finished.
func TestLimitAfterStepEndAddsNoDueRow(t *testing.T) {
	t.Parallel()
	s := openDueStore(t)
	applyDue(t, s, StepEnd{ID: "s1", End: "done", Status: "passed", Reason: "gate green"})
	applyDue(t, s, stepLimitAt("s1", dueResetA))

	if got := dueIDs(t, s); len(got) != 0 {
		t.Fatalf("due rows for a limit after the step ended = %v, want none", got)
	}
}

func TestEpicPauseSourceIsSetAndClearedByResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedEpic(t, fixtureDB{s: s})
	q := s.fixtureQueries()

	if err := q.PauseEpic(ctx, seededEpic); err != nil {
		t.Fatalf("PauseEpic: %v", err)
	}
	source := sqlcgen.SetEpicPauseSourceParams{PauseSource: "limit", ID: seededEpic}
	if err := q.SetEpicPauseSource(ctx, source); err != nil {
		t.Fatalf("SetEpicPauseSource: %v", err)
	}
	epic, err := q.GetEpic(ctx, seededEpic)
	if err != nil {
		t.Fatalf("GetEpic: %v", err)
	}
	if epic.PauseSource != "limit" || epic.Paused != 1 {
		t.Fatalf("epic after set = paused %d source %q, want paused 1 source limit", epic.Paused, epic.PauseSource)
	}

	if err := q.ResumeEpic(ctx, seededEpic); err != nil {
		t.Fatalf("ResumeEpic: %v", err)
	}
	epic, err = q.GetEpic(ctx, seededEpic)
	if err != nil {
		t.Fatalf("GetEpic after resume: %v", err)
	}
	if epic.PauseSource != "" || epic.Paused != 0 {
		t.Fatalf("epic after resume = paused %d source %q, want paused 0 source empty", epic.Paused, epic.PauseSource)
	}
}

func TestEpicPauseSourceRejectsAnUnknownSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedEpic(t, fixtureDB{s: s})

	err := s.fixtureQueries().SetEpicPauseSource(ctx, sqlcgen.SetEpicPauseSourceParams{
		PauseSource: "weekly", ID: seededEpic,
	})
	if err == nil {
		t.Fatalf("SetEpicPauseSource with source weekly: nil error, want the CHECK to reject it")
	}
}

// limitS1Again resumes step s1 of s, closing its due rows, limits it again with no known reset, and returns its one
// probe row that is due.
func limitS1Again(t *testing.T, s *Store) DueResume {
	t.Helper()
	applyDue(t, s, StepDueResumesClosed{ID: "s1"}, StepLoop{ID: "s1"})
	applyDue(t, s, StepLoop{ID: "s1", Limited: true})
	rows, err := s.DueResumes(context.Background())
	if err != nil || len(rows) != 1 {
		t.Fatalf("due rows = %+v, %v; want one probe row", rows, err)
	}
	return rows[0]
}

// TestProbeRowAfterABlindResumeIsStuck is the no-progress check of a limit with no reset: a probe row whose previous
// probe row was resumed blind is stuck, with that row's account, and a stuck row's told mark carries to the next stuck
// row of the same limit. A limit after a resume that was not blind starts a fresh chain, neither stuck nor told.
func TestProbeRowAfterABlindResumeIsStuck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openDueStore(t)
	applyDue(t, s, StepLoop{ID: "s1", Limited: true})
	first, err := s.DueResumes(ctx)
	if err != nil || len(first) != 1 || first[0].Stuck {
		t.Fatalf("first probe row = %+v, %v; want one row, not stuck", first, err)
	}
	if err = s.MarkProbeBlind(ctx, first[0].ID, "acct-a"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	second := limitS1Again(t, s)
	if !second.Stuck || second.Told || second.Account != "acct-a" {
		t.Fatalf("row after a blind resume = %+v, want stuck, untold, naming acct-a", second)
	}
	if err = s.MarkDueResumeTold(ctx, second.ID); err != nil {
		t.Fatalf("MarkDueResumeTold: %v", err)
	}
	if err = s.MarkProbeBlind(ctx, second.ID, "acct-a"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	if third := limitS1Again(t, s); !third.Stuck || !third.Told {
		t.Fatalf("row after a second blind resume = %+v, want stuck and already told", third)
	}
	if fourth := limitS1Again(t, s); fourth.Stuck || fourth.Told {
		t.Errorf("row after a resume that was not blind = %+v, want a fresh chain", fourth)
	}
}

// TestProbeChainCountsBlindResumesAndProgressEndsIt: each limit after a blind resume with no turn end between is one
// more in its chain, which the backoff and the notice read, and a turn end the step makes after a blind resume, a round
// past the stored one, clears the blind mark, so the next limit starts a chain of one, neither stuck nor told.
func TestProbeChainCountsBlindResumesAndProgressEndsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openDueStore(t)
	applyDue(t, s, StepLoop{ID: "s1", Limited: true})
	for want := int64(2); want <= 3; want++ {
		rows, err := s.DueResumes(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatalf("due rows = %+v, %v; want one probe row", rows, err)
		}
		if err = s.MarkProbeBlind(ctx, rows[0].ID, "acct-a"); err != nil {
			t.Fatalf("MarkProbeBlind: %v", err)
		}
		if again := limitS1Again(t, s); again.Chain != want || !again.Stuck {
			t.Fatalf("limit after %d blind resumes = %+v, want a stuck row of chain %d", want-1, again, want)
		}
	}
	rows, err := s.DueResumes(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due rows = %+v, %v; want one probe row", rows, err)
	}
	if err = s.MarkProbeBlind(ctx, rows[0].ID, "acct-a"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	// The chain was told, so a limit inherited the told mark while the chain went on.
	if err = s.MarkDueResumeTold(ctx, rows[0].ID); err != nil {
		t.Fatalf("MarkDueResumeTold: %v", err)
	}
	applyDue(t, s, StepDueResumesClosed{ID: "s1"}, StepLoop{ID: "s1"})
	applyDue(t, s, StepLoop{ID: "s1", Round: 1})
	applyDue(t, s, StepLoop{ID: "s1", Round: 1, Limited: true})
	rows, err = s.DueResumes(ctx)
	if err != nil || len(rows) != 1 || rows[0].Stuck || rows[0].Told || rows[0].Chain != 1 {
		t.Errorf("limit after a turn end past a blind resume = %+v, %v; want a fresh chain of one", rows, err)
	}
}

// TestRearmProbeDueResumeKeepsALimitedStepsRowOpen: a probe row whose step is still limited with no known reset is kept
// open, with its since at the time given and its chain one higher, its attempt unchanged, and the call reports true.
func TestRearmProbeDueResumeKeepsALimitedStepsRowOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openDueStore(t)
	applyDue(t, s, StepLoop{ID: "s1", Limited: true, Stage: StepStageLimited})
	rows, err := s.DueResumes(ctx)
	if err != nil || len(rows) != 1 || !rows[0].Probe || rows[0].Chain != 1 {
		t.Fatalf("due rows = %+v, %v; want one probe row of chain 1", rows, err)
	}
	at := engineNowAt().Add(time.Minute)
	rearmed, err := s.RearmProbeDueResume(ctx, rows[0].ID, at)
	if err != nil || !rearmed {
		t.Fatalf("RearmProbeDueResume = %v, %v; want true, nil", rearmed, err)
	}
	got, err := s.DueResumes(ctx)
	if err != nil || len(got) != 1 || got[0].ID != rows[0].ID || got[0].Since.Unix() != at.Unix() ||
		got[0].Chain != 2 || got[0].Attempt != rows[0].Attempt {
		t.Fatalf("due rows after the rearm = %+v, %v; want the same row, since %d, chain 2", got, err, at.Unix())
	}
}

// TestRearmProbeDueResumeChangesNothingElse: a row is left as it is, and the call reports false, when its step has
// ended, is no longer limited, or belongs to a reset rather than a probe, and an id with no row reports false with no
// error.
func TestRearmProbeDueResumeChangesNothingElse(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"ended", "not limited", "reset"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			checkRearmLeavesRow(t, kind)
		})
	}

	s := openDueStore(t)
	rearmed, err := s.RearmProbeDueResume(context.Background(), "no-such-due-row", engineNowAt())
	if err != nil || rearmed {
		t.Fatalf("RearmProbeDueResume of no row = %v, %v; want false, nil", rearmed, err)
	}
}

// checkRearmLeavesRow leaves the row of kind open in a store, calls RearmProbeDueResume on it, and checks that the call
// reports false and changes nothing in the row. The kinds are "ended", a step that has ended while its row stays open,
// "not limited", a step that is no longer limited, and "reset", a row of a known reset rather than a probe.
func checkRearmLeavesRow(t *testing.T, kind string) {
	t.Helper()
	ctx := context.Background()
	s := openDueStore(t)
	id := rearmCaseRow(t, s, kind)
	before, err := s.fixtureQueries().GetDueResume(ctx, id)
	if err != nil {
		t.Fatalf("GetDueResume %s: %v", id, err)
	}
	rearmed, err := s.RearmProbeDueResume(ctx, id, engineNowAt().Add(time.Minute))
	if err != nil || rearmed {
		t.Fatalf("RearmProbeDueResume = %v, %v; want false, nil", rearmed, err)
	}
	after, err := s.fixtureQueries().GetDueResume(ctx, id)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Errorf("due row after the call = %+v, %v; want it as it was, %+v", after, err, before)
	}
}

// rearmCaseRow leaves the row of the kind checkRearmLeavesRow names open in s, and returns its id.
func rearmCaseRow(t *testing.T, s *Store, kind string) string {
	t.Helper()
	switch kind {
	case "ended":
		applyDue(t, s, StepLoop{ID: "s1", Limited: true, Stage: StepStageLimited})
		// StepEnd closes the row, so the end is written alone, as a step that ends while its row stays open.
		if _, err := s.db.ExecContext(
			context.Background(), `UPDATE steps SET end_value = 'done' WHERE id = 's1'`,
		); err != nil {
			t.Fatalf("end step s1: %v", err)
		}
	case "not limited":
		applyDue(t, s, StepLoop{ID: "s1", Limited: true, Stage: StepStageLimited})
		applyDue(t, s, StepLoop{ID: "s1", Stage: StepStageTurn})
	case "reset":
		applyDue(t, s, StepLoop{
			ID: "s1", Limited: true, Stage: StepStageLimited, LimitKind: "usage",
			LimitResets: time.Unix(dueResetA, 0),
		})
	default:
		t.Fatalf("unknown rearm case %q", kind)
	}
	return dueIDs(t, s)[0]
}

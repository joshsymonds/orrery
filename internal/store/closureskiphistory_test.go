package store

import (
	"reflect"
	"testing"
)

// The designs the closure skip history test stores, all invented: one whose log holds no line, one whose log holds two
// lines of other kinds, and one whose log already holds a closure skipped line. skipHistorySession is the session every
// row of the test names, which the log allows without a sessions row.
const (
	skipHistoryPlain    = "design-skipped-plain"
	skipHistoryNumbered = "design-skipped-numbered"
	skipHistoryLogged   = "design-skipped-logged"
	skipHistorySession  = "skip-history-session"
)

// seedSkipHistory writes into s, a store at version 175, the rows the closure skip history test starts from: a closure
// skip row for each of three designs, and the log lines the numbered and the logged design already hold.
func seedSkipHistory(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	skips := []struct {
		design, reason, maker string
		at                    int64
	}{
		{skipHistoryPlain, "The design is settled.", StageMakerOwnerServe, 1700001000},
		{skipHistoryNumbered, "Nothing left to check.", StageMakerOwnerConversation, 1700002300},
		{skipHistoryLogged, "A different reason.", StageMakerConversation, 1700003500},
	}
	for _, skip := range skips {
		if _, err := s.fixtureExec(ctx,
			`INSERT INTO design_closure_skips (design, reason, maker, quote, maker_reason, delegation, session, at)
			VALUES (?, ?, ?, 'skip the closure', 'nothing is left', '', ?, ?)`,
			skip.design, skip.reason, skip.maker, skipHistorySession, skip.at); err != nil {
			t.Fatalf("insert closure skip of %s: %v", skip.design, err)
		}
	}
	lines := []struct {
		design, maker, what, words string
		seq, at                    int64
	}{
		{skipHistoryNumbered, "conversation", "asked", "Should it stay?", 1, 1700002100},
		{skipHistoryNumbered, "owner", "answered", "Keep it", 2, 1700002200},
		{skipHistoryLogged, "owner", "closure skipped", "Already logged.", 1, 1700003000},
	}
	for _, line := range lines {
		if _, err := s.fixtureExec(ctx,
			`INSERT INTO design_log (design, seq, at, maker, session, what, ids, words)
			VALUES (?, ?, ?, ?, ?, ?, '[]', ?)`,
			line.design, line.seq, line.at, line.maker, skipHistorySession, line.what, line.words); err != nil {
			t.Fatalf("insert log line %d of %s: %v", line.seq, line.design, err)
		}
	}
}

// TestSteelmanNoBudgetStoredSkipReadsAsHistory checks 00178_closure_skip_history.sql on a store at version 175 that
// holds closure skip rows. Up leaves the table gone, and each design's log then holds exactly one closure skipped line
// with the skip's reason, at the skip's time and session: a design whose log had none gets one, a design whose log had
// other lines gets its line after them, and a design whose log already held a closure skipped line keeps that line alone.
func TestSteelmanNoBudgetStoredSkipReadsAsHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 175)
	seedSkipHistory(t, s)
	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00178: %v", err)
	}

	var tables int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'design_closure_skips'`).
		Scan(&tables); err != nil {
		t.Fatalf("count design_closure_skips: %v", err)
	}
	if tables != 0 {
		t.Fatal("design_closure_skips survives the Up, want the table gone")
	}

	want := map[string][]DesignLogLine{
		skipHistoryPlain: {
			{
				Design: skipHistoryPlain, Seq: 1, At: 1700001000, Maker: LogMakerOwner, Session: skipHistorySession,
				What: "closure skipped", Words: "The design is settled.",
			},
		},
		skipHistoryNumbered: {
			{
				Design: skipHistoryNumbered, Seq: 1, At: 1700002100, Maker: LogMakerConversation,
				Session: skipHistorySession, What: "asked", Words: "Should it stay?",
			},
			{
				Design: skipHistoryNumbered, Seq: 2, At: 1700002200, Maker: LogMakerOwner, Session: skipHistorySession,
				What: "answered", Words: "Keep it",
			},
			{
				Design: skipHistoryNumbered, Seq: 3, At: 1700002300, Maker: LogMakerOwner, Session: skipHistorySession,
				What: "closure skipped", Words: "Nothing left to check.",
			},
		},
		skipHistoryLogged: {
			{
				Design: skipHistoryLogged, Seq: 1, At: 1700003000, Maker: LogMakerOwner, Session: skipHistorySession,
				What: "closure skipped", Words: "Already logged.",
			},
		},
	}
	for design, lines := range want {
		got, err := s.DesignLog(ctx, design)
		if err != nil {
			t.Fatalf("DesignLog of %s: %v", design, err)
		}
		if !reflect.DeepEqual(got, lines) {
			t.Fatalf("DesignLog of %s = %+v, want %+v", design, got, lines)
		}
	}
}

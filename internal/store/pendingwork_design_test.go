package store

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The pending-work tests use invented work: a kind named for the tests, and works and events named for their role.
const pendingWorkKind = "invented_kind"

// pendingWorkBegin records work as running under session, at pendingAt, in a write of its own.
func pendingWorkBegin(t *testing.T, s *Store, session, work, event string) PendingWork {
	t.Helper()
	ctx := context.Background()
	row := PendingWork{Session: session, Kind: pendingWorkKind, Work: work, Event: event, Started: pendingAt()}
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return BeginWork(ctx, queries, row)
	}); err != nil {
		t.Fatalf("BeginWork %s: %v", work, err)
	}
	return row
}

// pendingWorkOpen returns the work OpenWork lists for session, failing the test on an error.
func pendingWorkOpen(t *testing.T, s *Store, session string) []PendingWork {
	t.Helper()
	open, err := s.OpenWork(context.Background(), session)
	if err != nil {
		t.Fatalf("OpenWork %s: %v", session, err)
	}
	return open
}

// pendingWorkWorks returns the works of rows, in order.
func pendingWorkWorks(rows []PendingWork) []string {
	works := make([]string, 0, len(rows))
	for _, row := range rows {
		works = append(works, row.Work)
	}
	return works
}

func TestPendingWorkDesignBeginWorkIsListedByOpenWork(t *testing.T) {
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-begin")

	begun := pendingWorkBegin(t, s, "eng-begin", "work-begin", "work-begin:ended")

	open := pendingWorkOpen(t, s, "eng-begin")
	if len(open) != 1 {
		t.Fatalf("OpenWork listed %d rows, want the begun row alone: %v", len(open), pendingWorkWorks(open))
	}
	row := open[0]
	if row.Session != begun.Session || row.Kind != begun.Kind || row.Work != begun.Work || row.Event != begun.Event {
		t.Errorf("OpenWork row = %+v, want the begun row %+v", row, begun)
	}
	if !row.Started.Equal(pendingAt()) {
		t.Errorf("Started = %v, want %v", row.Started, pendingAt())
	}
	if !row.Ended.IsZero() {
		t.Errorf("Ended = %v for running work, want zero", row.Ended)
	}
}

func TestPendingWorkDesignEndWorkSetsEndedOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-once")
	pendingWorkBegin(t, s, "eng-once", "work-once", "work-once:ended")

	first := pendingAt().Add(30 * time.Second)
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return EndWork(ctx, queries, pendingWorkKind, "work-once", first)
	}); err != nil {
		t.Fatalf("EndWork: %v", err)
	}
	later := first.Add(time.Minute)
	if err := s.RecordWorkEnd(ctx, pendingWorkKind, "work-once", later); err != nil {
		t.Fatalf("RecordWorkEnd: %v", err)
	}

	// The ended row is owed to its caller and unmarked, so OpenWork lists it with the end it was given.
	open := pendingWorkOpen(t, s, "eng-once")
	if len(open) != 1 {
		t.Fatalf("OpenWork listed %d rows, want the ended row alone: %v", len(open), pendingWorkWorks(open))
	}
	if !open[0].Ended.Equal(first) {
		t.Errorf("Ended = %v, want the first end %v: a later end must leave it", open[0].Ended, first)
	}
}

func TestPendingWorkDesignOpenWorkDropsEndedRowOnceMarked(t *testing.T) {
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-marked")
	pendingWorkBegin(t, s, "eng-marked", "work-done", "work-done:ended")
	pendingWorkBegin(t, s, "eng-marked", "work-running", "work-running:ended")
	if err := s.RecordWorkEnd(ctx, pendingWorkKind, "work-done", pendingAt()); err != nil {
		t.Fatalf("RecordWorkEnd: %v", err)
	}
	if got := pendingWorkWorks(pendingWorkOpen(t, s, "eng-marked")); len(got) != 2 {
		t.Fatalf("OpenWork before the mark = %v, want the ended row and the running row", got)
	}

	if err := s.MarkCallerEvent(ctx, "work-done:ended", "eng-marked", pendingAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}

	got := pendingWorkWorks(pendingWorkOpen(t, s, "eng-marked"))
	if len(got) != 1 || got[0] != "work-running" {
		t.Errorf("OpenWork after the mark = %v, want the running row alone", got)
	}
}

func TestPendingWorkDesignOwedWorkListsEndedUnmarkedRowsWithCaller(t *testing.T) {
	ctx := context.Background()
	s, _ := openPendingStore(t)
	addPendingEngines(t, s, "eng-owed", "eng-marked-owed")
	pendingWorkBegin(t, s, "eng-owed", "work-owed", "work-owed:ended")
	pendingWorkBegin(t, s, "eng-owed", "work-still-running", "work-still-running:ended")
	pendingWorkBegin(t, s, "eng-marked-owed", "work-marked", "work-marked:ended")
	if err := s.RecordWorkEnd(ctx, pendingWorkKind, "work-owed", pendingAt()); err != nil {
		t.Fatalf("RecordWorkEnd work-owed: %v", err)
	}
	if err := s.RecordWorkEnd(ctx, pendingWorkKind, "work-marked", pendingAt()); err != nil {
		t.Fatalf("RecordWorkEnd work-marked: %v", err)
	}
	if err := s.MarkCallerEvent(ctx, "work-marked:ended", "eng-marked-owed", pendingAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}

	owed, err := s.OwedWork(ctx)
	if err != nil {
		t.Fatalf("OwedWork: %v", err)
	}
	if len(owed) != 1 {
		t.Fatalf("OwedWork listed %d rows, want the ended unmarked row alone", len(owed))
	}
	row := owed[0]
	if row.Work.Work != "work-owed" || row.Work.Event != "work-owed:ended" || !row.Work.Ended.Equal(pendingAt()) {
		t.Errorf("OwedWork work = %+v, want work-owed ended at %v", row.Work, pendingAt())
	}
	want := CallerSession{ID: "eng-owed", Kind: KindEngine, State: "idle"}
	if row.Caller != want {
		t.Errorf("OwedWork caller = %+v, want %+v", row.Caller, want)
	}
}

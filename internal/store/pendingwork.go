package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PendingWork is a piece of work a session waits on, as the pending_work table records it. Session is the session that
// waits. Kind and Work name the work, and a work is unique under its kind. Event is the caller event that tells Session
// the work has ended: a mark of caller_events holds it under Session once it is delivered. Started is when the work
// began. Ended is when it ended, and zero while it runs.
type PendingWork struct {
	Session string
	Kind    string
	Work    string
	Event   string
	Started time.Time
	Ended   time.Time
}

// OwedWork is an ended piece of work whose end is owed to its caller: Work is the work, and Caller is the sessions row
// of Work.Session.
type OwedWork struct {
	Work   PendingWork
	Caller CallerSession
}

// BeginWork records work as running, with queries, which belong to a write the caller runs: the row commits with that
// write.
func BeginWork(ctx context.Context, queries *sqlcgen.Queries, work PendingWork) error {
	if err := queries.InsertPendingWork(ctx, sqlcgen.InsertPendingWorkParams{
		Session: work.Session, Kind: work.Kind, Work: work.Work, Event: work.Event, Started: work.Started.Unix(),
	}); err != nil {
		return fmt.Errorf("begin work %s %s: %w", work.Kind, work.Work, err)
	}
	return nil
}

// EndWork sets the end of the work of kind named work to at, with queries, which belong to a write the caller runs. The
// end is set once: a later call for the same work leaves the first end. The statement runs with withEpicEvent, so the
// write's commit calls the OnCallerEvent hook.
func EndWork(ctx context.Context, queries *sqlcgen.Queries, kind, work string, at time.Time) error {
	if err := queries.EndPendingWork(withEpicEvent(ctx), sqlcgen.EndPendingWorkParams{
		Ended: at.Unix(), Kind: kind, Work: work,
	}); err != nil {
		return fmt.Errorf("end work %s %s: %w", kind, work, err)
	}
	return nil
}

// RecordWorkBegin records work as running, in a write of its own. It is for a kind whose work has no store row of its own
// to begin in; a kind with its own row calls BeginWork in that row's write.
func (s *Store) RecordWorkBegin(ctx context.Context, work PendingWork) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return BeginWork(ctx, queries, work)
	})
}

// RecordWorkEnd sets the end of the work of kind named work to at, in a write of its own. See EndWork.
func (s *Store) RecordWorkEnd(ctx context.Context, kind, work string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return EndWork(ctx, queries, kind, work, at)
	})
}

// OpenWork returns the work of session that its caller still waits on, oldest start first and then by kind and work: the
// work not yet ended, and the ended work with no caller_events mark for its event under session.
func (s *Store) OpenWork(ctx context.Context, session string) ([]PendingWork, error) {
	rows, err := sqlcgen.New(s.read).ListOpenPendingWork(ctx, session)
	if err != nil {
		return nil, fmt.Errorf("list open work of session %s: %w", session, err)
	}
	out := make([]PendingWork, 0, len(rows))
	for _, row := range rows {
		out = append(out, pendingWorkOf(row))
	}
	return out, nil
}

// OwedWork returns the ended work whose event has no caller_events mark under its session, with the sessions row of
// that session as its caller. It orders them by end time, then by kind and work. Work whose session has no sessions row
// has no caller to send to, and is not listed.
func (s *Store) OwedWork(ctx context.Context) ([]OwedWork, error) {
	s.commandWaitMu.Lock()
	defer s.commandWaitMu.Unlock()
	rows, err := sqlcgen.New(s.read).ListOwedPendingWork(ctx)
	if err != nil {
		return nil, fmt.Errorf("list owed work: %w", err)
	}
	out := make([]OwedWork, 0, len(rows))
	for _, row := range rows {
		if row.PendingWork.Kind == CommandWork &&
			s.commandWaits[commandWaitKey{row.PendingWork.Session, row.PendingWork.Work}] > 0 {
			continue
		}
		out = append(out, OwedWork{Work: pendingWorkOf(row.PendingWork), Caller: CallerSession{
			ID: row.CallerID, Kind: row.CallerKind, Server: row.CallerServer, Pane: row.CallerPane,
			State: row.CallerState,
		}})
	}
	return out, nil
}

// pendingWorkOf returns the pending_work row as a PendingWork. A row with no end has a zero Ended.
func pendingWorkOf(row sqlcgen.PendingWork) PendingWork {
	work := PendingWork{
		Session: row.Session, Kind: row.Kind, Work: row.Work, Event: row.Event, Started: time.Unix(row.Started, 0),
	}
	if row.Ended != 0 {
		work.Ended = time.Unix(row.Ended, 0)
	}
	return work
}

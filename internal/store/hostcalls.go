package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The outcomes a host call ends with. A call under way has the outcome "" until it ends with one of these.
const (
	// HostCallDone means the call ended and its work, or its read, completed.
	HostCallDone = "done"
	// HostCallFailed means the call ended without completing, with its reason as Detail.
	HostCallFailed = "failed"
)

// HostCall is one host call an epic's host work runs off the interpreter's pass, numbered by Seq within its Epic. Call
// says what the call does, such as 'work integrate prepare' or 'stranded tasks'. Key is the identity of a read whose
// result is kept, and "" for work. Host is the host the call runs on. Started is when the call started, and Ended when
// it ended, which is zero while it is under way. Outcome is "" while the call is under way, then HostCallDone or
// HostCallFailed, with Detail its reason and Result what a read returned.
type HostCall struct {
	Epic    string
	Seq     int64
	Call    string
	Key     string
	Host    string
	Started time.Time
	Ended   time.Time
	Outcome string
	Detail  string
	Result  []byte
}

// HostCallEnd is how a host call ends: Outcome is HostCallDone or HostCallFailed, Detail its reason, and Result what a
// read returned.
type HostCallEnd struct {
	Build   *BuildPass
	Outcome string
	Detail  string
	Result  []byte
}

// StartHostCall stores call as under way at at and returns its seq, one past the epic's last. It reads the Epic, Call,
// Key and Host of call; its other fields are not read, since a call starts with no outcome.
func (s *Store) StartHostCall(ctx context.Context, call HostCall, at time.Time) (int64, error) {
	var seq int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		seq, err = queries.InsertHostCall(ctx, sqlcgen.InsertHostCallParams{
			Epic: call.Epic, Call: call.Call, Key: call.Key, Host: call.Host, StartedAt: at.Unix(),
		})
		if err != nil {
			return fmt.Errorf("insert host call row: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("start host call %s of epic %s: %w", call.Call, call.Epic, err)
	}
	return seq, nil
}

// EndHostCall ends the call seq of epic, which is under way, at at with end. It fails when end's Outcome is neither
// HostCallDone nor HostCallFailed, and when no call under way has that seq, such as one that a restart already ended.
func (s *Store) EndHostCall(ctx context.Context, epic string, seq int64, end HostCallEnd, at time.Time) error {
	if end.Outcome != HostCallDone && end.Outcome != HostCallFailed {
		return fmt.Errorf("end host call %d of epic %s: outcome %q is neither done nor failed", seq, epic, end.Outcome)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		ended, err := queries.EndHostCall(ctx, sqlcgen.EndHostCallParams{
			EndedAt: sql.NullInt64{Int64: at.Unix(), Valid: true},
			Outcome: end.Outcome,
			Detail:  end.Detail,
			Result:  end.Result,
			Epic:    epic,
			Seq:     seq,
		})
		if err != nil {
			return fmt.Errorf("end host call %d of epic %s: %w", seq, epic, err)
		}
		if ended != 1 {
			return fmt.Errorf("end host call %d of epic %s: no call under way has that seq", seq, epic)
		}
		if end.Build != nil && end.Outcome == HostCallDone {
			return recordBuild(ctx, queries, epic, seq, *end.Build, at)
		}
		return nil
	})
}

// OpenHostCalls returns the host calls under way, in epic and seq order.
func (s *Store) OpenHostCalls(ctx context.Context) ([]HostCall, error) {
	rows, err := sqlcgen.New(s.read).ListOpenHostCalls(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open host calls: %w", err)
	}
	calls := make([]HostCall, 0, len(rows))
	for _, row := range rows {
		calls = append(calls, hostCallOf(row))
	}
	return calls, nil
}

// OpenHostCall returns the newest host call of epic under way, and false when the epic has none under way.
func (s *Store) OpenHostCall(ctx context.Context, epic string) (HostCall, bool, error) {
	row, err := sqlcgen.New(s.read).GetOpenHostCall(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return HostCall{}, false, nil
	}
	if err != nil {
		return HostCall{}, false, fmt.Errorf("get open host call of epic %s: %w", epic, err)
	}
	return hostCallOf(row), true, nil
}

// HostCall returns the host call seq of epic, under way or ended, and false when the epic has no call of that seq.
func (s *Store) HostCall(ctx context.Context, epic string, seq int64) (HostCall, bool, error) {
	row, err := sqlcgen.New(s.read).GetHostCall(ctx, sqlcgen.GetHostCallParams{Epic: epic, Seq: seq})
	if errors.Is(err, sql.ErrNoRows) {
		return HostCall{}, false, nil
	}
	if err != nil {
		return HostCall{}, false, fmt.Errorf("get host call %d of epic %s: %w", seq, epic, err)
	}
	return hostCallOf(row), true, nil
}

// HostCallResult returns the newest host call of epic that ended HostCallDone under key, which is the result a read
// under key stored, and false when none has. key must not be "", which is work's key and keeps no result.
func (s *Store) HostCallResult(ctx context.Context, epic, key string) (HostCall, bool, error) {
	if key == "" {
		return HostCall{}, false, fmt.Errorf("host call result of epic %s: a read needs a key", epic)
	}
	row, err := sqlcgen.New(s.read).GetHostCallResult(ctx, sqlcgen.GetHostCallResultParams{Epic: epic, Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return HostCall{}, false, nil
	}
	if err != nil {
		return HostCall{}, false, fmt.Errorf("get host call result of epic %s under %s: %w", epic, key, err)
	}
	return hostCallOf(row), true, nil
}

// EndOpenHostCalls ends every host call under way that owns no unsettled inbox item as HostCallFailed at at, with
// reason as its Detail. It is how calls a restart left under way are settled. A call that owns an unsettled item stays
// under way: its Result is still to come, and the Result ends the call (see interpret's SettleOwned).
// Ignore legacy ownership on follows, just as ownerOf does when routing a late Result.
func (s *Store) EndOpenHostCalls(ctx context.Context, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		err := queries.EndOpenHostCalls(ctx, sqlcgen.EndOpenHostCallsParams{
			EndedAt:    sql.NullInt64{Int64: at.Unix(), Valid: true},
			Detail:     reason,
			FollowKind: int64(fleetv1.WorkKind_WORK_KIND_FOLLOW),
		})
		if err != nil {
			return fmt.Errorf("end open host calls: %w", err)
		}
		return nil
	})
}

// hostCallOf returns the HostCall a stored row holds. Its Ended is zero when the row has no ended time.
func hostCallOf(row sqlcgen.EpicHostCall) HostCall {
	call := HostCall{
		Epic:    row.Epic,
		Seq:     row.Seq,
		Call:    row.Call,
		Key:     row.Key,
		Host:    row.Host,
		Started: time.Unix(row.StartedAt, 0),
		Outcome: row.Outcome,
		Detail:  row.Detail,
		Result:  row.Result,
	}
	if row.EndedAt.Valid {
		call.Ended = time.Unix(row.EndedAt.Int64, 0)
	}
	return call
}

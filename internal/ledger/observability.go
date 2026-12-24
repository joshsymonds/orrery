package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

const usageMissing = "missing"
const usagePartial = "partial"

// Attempt records boundary observations. Aggregate reports never have timing intervals.
type Attempt struct {
	MissingInput, MissingOutput, MissingRead, MissingWrite bool
	Kind, Provider, Billing                                string
	StartedMS                                              int64
	DispatchMS, FirstMS                                    *int64
	EndedMS                                                int64
	Status                                                 int
	Outcome, Failure, Usage                                string
	Reasoning                                              *int64
}

// Track failures outside the failed transaction. A broken database may also reject
// the counter, so callers must still surface the original failure independently.
func (l *Ledger) track(ctx context.Context, operation string, err *error) {
	if *err == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if _, writeErr := l.db.ExecContext(ctx, `INSERT INTO llm_failures VALUES(?,1,?)
 ON CONFLICT(operation) DO UPDATE SET failures=failures+1,last_ms=excluded.last_ms`, operation, time.Now().UnixMilli()); writeErr != nil {
		*err = fmt.Errorf("%w (failure counter unavailable: %w)", *err, writeErr)
	}
}

// Reject records a request that never resolved, without creating a spend row.
func (l *Ledger) Reject(ctx context.Context, a Attempt, model, effort, thread string) (err error) {
	defer l.track(ctx, "reject", &err)
	_, err = l.db.ExecContext(
		ctx,
		`INSERT INTO llm_events(kind,model,effort,observed_ms,started_ms,ended_ms,http_status,outcome,failure,session_id)
 VALUES(?,nullif(?,''),nullif(?,''),?,?,?,?,?,?,(SELECT min(session_id) FROM llm_bindings WHERE thread=? HAVING count(*)=1))`,
		a.Kind,
		model,
		effort,
		a.StartedMS,
		a.StartedMS,
		a.EndedMS,
		a.Status,
		a.Outcome,
		a.Failure,
		thread,
	)
	if err != nil {
		return fmt.Errorf("record rejection: %w", err)
	}
	return nil
}

// Dispatch marks the HTTP client boundary before waiting for a response.
func (l *Ledger) Dispatch(ctx context.Context, id, at int64) (err error) {
	defer l.track(ctx, "dispatch", &err)
	_, err = l.db.ExecContext(
		ctx,
		`UPDATE llm_events SET kind='gateway',dispatch_ms=? WHERE request_id=? AND outcome='open'`,
		at,
		id,
	)
	if err != nil {
		return fmt.Errorf("record dispatch: %w", err)
	}
	return nil
}

func recordReport(
	ctx context.Context,
	tx *sql.Tx,
	id int64,
	s Start,
	harness, kind string,
	reasoning *int64,
	u *session.TurnUsage,
) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO llm_sessions(session_id,step_id,role,harness,model,effort)
 VALUES(?,nullif(?,''),nullif(?,''),?,?,?) ON CONFLICT DO NOTHING`, s.Context, s.AgentID, s.AgentType, harness, s.RequestedModel, s.ReasoningEffort)
	if err != nil {
		return fmt.Errorf("record report session: %w", err)
	}
	state := "complete"
	if u == nil {
		u = &session.TurnUsage{}
	}
	if u.MissingReasoning {
		reasoning = nil
	}
	if u.MissingInput || u.MissingOutput {
		state = usagePartial
		if u.MissingInput && u.MissingOutput && u.MissingRead && u.MissingWrite && u.MissingReasoning {
			state = usageMissing
		}
	}
	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO llm_events(request_id,session_id,kind,provider,harness,observed_ms,reasoning_tokens,usage_state,outcome,billing,
 turn_id,provider_turn,missing_input,missing_output,missing_read,missing_write)
 VALUES(?,?,?,?,?,nullif(?,0),?,?,'reported','subscription',nullif(?,''),nullif(?,''),?,?,?,?)`,
		id,
		s.Context,
		kind,
		harness,
		harness,
		s.ObservedMS,
		reasoning,
		state,
		u.WriteID,
		u.Turn,
		u.MissingInput,
		u.MissingOutput,
		u.MissingRead,
		u.MissingWrite,
	)
	if err != nil {
		return fmt.Errorf("record report: %w", err)
	}
	return nil
}

package ledger

import (
	"context"
	"errors"
	"fmt"
)

// Execution is an allow-listed projection of a committed engine operation.
// Ref holds an existing write, request or tool use ID, never its payload.
type Execution struct {
	Session, Action, Ref, Parent, Role, Harness, Model, Effort, Thread, Outcome, Failure string
	At, From                                                                             int64
	Retry                                                                                bool
	Answered                                                                             []string
}

// Observe applies one ordered batch. Open spans belong to the execution, so a
// new controller can close them without reconstructing an in-memory clock.
func (l *Ledger) Observe(ctx context.Context, batch []Execution) (resultErr error) {
	if l == nil || len(batch) == 0 {
		return nil
	}
	defer l.track(ctx, "execution", &resultErr)
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin observation: %w", err)
	}
	for _, e := range batch {
		w := executionWriter{Execution: e, exec: func(query string, args ...any) error {
			_, execErr := tx.ExecContext(ctx, query, args...)
			return errors.Join(execErr)
		}}
		w.apply()
		if w.err != nil {
			return errors.Join(fmt.Errorf("observe %s: %w", e.Action, w.err), tx.Rollback())
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit observations: %w", err)
	}
	return nil
}

type executionWriter struct {
	Execution
	exec func(string, ...any) error
	err  error
}

func (w *executionWriter) write(query string, args ...any) {
	if w.err == nil {
		w.err = w.exec(query, args...)
	}
}

func (w *executionWriter) apply() {
	switch w.Action {
	case "restore":
		w.restore()
	case "session":
		w.write(`INSERT INTO llm_sessions(session_id,harness,model,effort) VALUES(?,?,?,?)
 ON CONFLICT(session_id) DO UPDATE SET harness=excluded.harness,model=excluded.model,effort=excluded.effort`, w.Session, w.Harness, w.Model, w.Effort)
	case "step":
		w.write(
			`UPDATE llm_sessions SET step_id=session_id,parent_id=nullif(?,''),role=? WHERE session_id=?`,
			w.Parent,
			w.Role,
			w.Session,
		)
		w.open("step")
	case "end":
		w.write(`UPDATE llm_sessions SET step_outcome=? WHERE session_id=?`, w.Outcome, w.Session)
		w.closeStages("")
		w.close("step", "finished")
		w.abandon()
	case "bind":
		if w.Thread != "" {
			w.write(`INSERT INTO llm_bindings VALUES(?,?) ON CONFLICT DO NOTHING`, w.Thread, w.Session)
		}
		if w.Model != "" {
			w.write(`UPDATE llm_sessions SET resolved=? WHERE session_id=?`, w.Model, w.Session)
		}
	case "checks", "limited", "held", "working":
		w.closeStages(w.Action)
		if w.Action != "working" {
			w.write(`INSERT INTO llm_events(session_id,kind,observed_ms,started_ms)
 SELECT session_id,?,?,? FROM llm_sessions WHERE session_id=? AND step_stage IS NOT ?`, w.Action, w.At, w.At, w.Session, w.Action)
		}
		w.write(`UPDATE llm_sessions SET step_stage=? WHERE session_id=?`, w.Action, w.Session)
	case "check_result":
		w.close("checks", w.Outcome)
	case "exit":
		w.abandon()
	case "interval":
		w.write(`INSERT INTO llm_events(session_id,kind,harness,model,observed_ms,started_ms,ended_ms,outcome,failure)
 VALUES(nullif(?,''),?,nullif(?,''),nullif(?,''),?,?,?,?,?)`, w.Session, w.Role, w.Harness, w.Model, w.From, w.From, w.At, w.Outcome, w.Failure)
	default:
		w.activity()
	}
}

func (w *executionWriter) activity() {
	switch w.Action {
	case "prompt":
		w.write(`INSERT INTO llm_events(session_id,kind,ref,turn_id,observed_ms,started_ms,retry_of)
 VALUES(?,'turn',?,?,?,?,(SELECT max(id) FROM llm_events WHERE session_id=? AND kind='turn' AND ?))
 ON CONFLICT DO NOTHING`, w.Session, w.Ref, w.Ref, w.At, w.At, w.Session, w.Retry)
		w.open("queue")
	case "taken", "canceled", "discarded":
		w.close("queue", w.Action)
		if w.Action == "taken" {
			w.write(
				`UPDATE llm_events SET dispatch_ms=? WHERE session_id=? AND kind='turn' AND ref=? AND outcome='open' AND dispatch_ms IS NULL`,
				w.At,
				w.Session,
				w.Ref,
			)
		} else {
			w.write(
				`UPDATE llm_events SET ended_ms=?,outcome=? WHERE session_id=? AND ref=? AND kind='turn' AND outcome='open'
 AND EXISTS(SELECT 1 FROM llm_events WHERE session_id=? AND ref=? AND kind='queue' AND outcome=?)`,
				w.At,
				w.Action,
				w.Session,
				w.Ref,
				w.Session,
				w.Ref,
				w.Action,
			)
		}
	case "output", "tool", "command":
		w.write(
			`UPDATE llm_events SET first_ms=? WHERE session_id=? AND outcome='open' AND kind='turn' AND first_ms IS NULL AND dispatch_ms IS NOT NULL
 AND id=(SELECT min(t.id) FROM llm_events t WHERE t.session_id=llm_events.session_id AND t.kind='turn' AND t.outcome='open' AND t.dispatch_ms IS NOT NULL HAVING count(*)=1)`,
			w.At,
			w.Session,
		)
		ref := w.Ref
		w.Ref = ""
		w.close("retry", "resumed")
		w.Ref = ref
		if w.Action != "output" {
			w.open(w.Action)
		}
	case "retry", "wait":
		w.open(w.Action)
	case "answer":
		w.close("wait", w.Outcome)
	case "result":
		w.close("command", w.Outcome)
		w.close("tool", w.Outcome)
	case "turn_end":
		w.turnEnd()
	}
}

func (w *executionWriter) turnEnd() {
	w.close("retry", "ended")
	w.close("wait", "ended")
	for _, ref := range w.Answered {
		w.Ref = ref
		w.close("turn", w.Outcome)
		w.close("queue", "unknown")
	}
	if w.Answered == nil {
		// Self-started turns can finish while owner writes are still queued.
		w.write(`UPDATE llm_events SET ended_ms=?,outcome=?,failure=? WHERE id=(
 SELECT min(id) FROM llm_events WHERE session_id=? AND kind='turn' AND outcome='open' AND dispatch_ms IS NOT NULL HAVING count(*)=1)`, w.At, w.Outcome, w.Failure, w.Session)
	}
}

func (w *executionWriter) open(kind string) {
	w.write(`INSERT INTO llm_events(session_id,kind,ref,parent_ref,observed_ms,started_ms,turn_id,retry_of)
 SELECT ?,?,nullif(?,''),nullif(?,''),?,?,
 CASE WHEN ?='queue' THEN ? ELSE (SELECT min(turn_id) FROM llm_events WHERE session_id=? AND kind='turn' AND outcome='open' AND dispatch_ms IS NOT NULL HAVING count(*)=1) END,
 (SELECT min(id) FROM llm_events WHERE session_id=? AND kind='turn' AND outcome='open' AND dispatch_ms IS NOT NULL AND ?='retry' HAVING count(*)=1)
 WHERE NOT EXISTS (SELECT 1 FROM llm_events WHERE session_id=? AND kind=? AND outcome='open' AND ref IS nullif(?,''))
 ON CONFLICT DO NOTHING`, w.Session, kind, w.Ref, w.Parent, w.At, w.At, kind, w.Ref, w.Session, w.Session, kind, w.Session, kind, w.Ref)
}

func (w *executionWriter) close(kind, outcome string) {
	w.write(
		`UPDATE llm_events SET ended_ms=CASE WHEN ?<>'unknown' THEN ? END,outcome=?,failure=? WHERE session_id=? AND kind=? AND outcome='open' AND (?='' OR ref=?)`,
		outcome,
		w.At,
		outcome,
		w.Failure,
		w.Session,
		kind,
		w.Ref,
		w.Ref,
	)
}

func (w *executionWriter) closeStages(except string) {
	w.write(
		`UPDATE llm_events SET ended_ms=?,outcome='ended' WHERE session_id=? AND kind IN ('checks','limited','held') AND kind<>? AND outcome='open'`,
		w.At,
		w.Session,
		except,
	)
}

func (w *executionWriter) abandon() {
	w.write(`UPDATE llm_events SET ended_ms=?,outcome='abandoned' WHERE session_id=? AND outcome='open'
 AND kind IN ('turn','command','tool','wait','queue','retry')`, w.At, w.Session)
}

func (w *executionWriter) restore() {
	w.write(`INSERT INTO llm_sessions(session_id,harness,model,effort,step_id,parent_id,role)
 VALUES(?,?,?,?,CASE WHEN ?<>'' THEN ? END,nullif(?,''),nullif(?,'')) ON CONFLICT(session_id) DO UPDATE SET
 parent_id=coalesce(llm_sessions.parent_id,excluded.parent_id),role=coalesce(llm_sessions.role,excluded.role),step_id=coalesce(llm_sessions.step_id,excluded.step_id)`, w.Session, w.Harness, w.Model, w.Effort, w.Role, w.Session, w.Parent, w.Role)
	if w.Thread != "" {
		w.write(`INSERT INTO llm_bindings VALUES(?,?) ON CONFLICT DO NOTHING`, w.Thread, w.Session)
	}
}

package ledger

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// RecordClaude stores a non-additive report independently of gateway spend.
// A stable write ID distinguishes turns when an SDK reuses a result ID.
func (l *Ledger) RecordClaude(ctx context.Context, id string, at int64, r *session.Report) (err error) {
	defer l.track(ctx, "claude", &err)
	kind, ref := "claude_completion", r.ID
	if r.Summary {
		kind = "claude_summary"
		if r.WriteID != "" {
			ref = r.WriteID
		}
	}
	if ref == "" {
		return nil
	}
	state := usageMissing
	if r.Input != nil || r.Output != nil || r.CacheRead != nil || r.CacheWrite != nil {
		state = usagePartial
	}
	if r.Input != nil && r.Output != nil {
		state = "complete"
	}
	outcome := "reported"
	if r.Failed {
		outcome = "failed"
	}
	_, err = l.db.ExecContext(ctx, `INSERT INTO llm_events(session_id,kind,ref,parent_ref,turn_id,harness,observed_ms,
 outcome,usage_state,reported_model,reported_input,reported_output,reported_read,reported_write,reasoning_tokens,reported_ms,reported_api_ms,report_uuid)
 VALUES(?,?,?,nullif(?,''),nullif(?,''),'claude',?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT DO NOTHING`, id, kind, ref, r.Parent, r.WriteID, at, outcome, state, r.Model, r.Input, r.Output, r.CacheRead, r.CacheWrite, r.Reasoning, r.DurationMS, r.APIMS, r.UUID)
	if err != nil {
		return fmt.Errorf("record Claude report: %w", err)
	}
	for _, prior := range r.Supersedes {
		_, err = l.db.ExecContext(
			ctx,
			`UPDATE llm_events SET superseded_by=? WHERE session_id=? AND kind='claude_completion' AND (ref=? OR report_uuid=?)`,
			ref,
			id,
			prior,
			prior,
		)
		if err != nil {
			return fmt.Errorf("mark superseded message: %w", err)
		}
	}
	return nil
}

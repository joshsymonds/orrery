package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/providercli"
	"github.com/joshsymonds/orrery/internal/roles"
)

// RecordCompletion records provider deltas only. Subscription prices are unknown,
// including for models that also have an unrelated gateway rate.
func (l *Ledger) RecordCompletion(ctx context.Context, h, host string, s Start, u session.TurnUsage) (resultErr error) {
	defer l.track(ctx, "provider", &resultErr)
	if invalidCompletion(h, u) {
		return errors.New("invalid native provider completion")
	}
	s.Account = h + "-native:" + host
	s.Seat = s.Account
	s.ClaudeSession = u.Thread
	s.Source = Attribution{Kind: SourceNative, Provider: Provider(h), Host: host}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin completion: %w", err)
	}
	id, err := startRequest(ctx, tx, s)
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	result, err := tx.ExecContext(
		ctx,
		`INSERT INTO provider_completions(request_id,provider,session_id,completion_id,reasoning_tokens)
 VALUES(?,?,?,?,?) ON CONFLICT(provider,session_id,completion_id) DO NOTHING`,
		id,
		h,
		s.Context,
		u.ID,
		u.Reasoning,
	)
	if err != nil {
		return fmt.Errorf("record completion: %w", errors.Join(err, tx.Rollback()))
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return errors.Join(err, tx.Rollback())
	}
	// Only subscription reports establish membership. A completion has no
	// provider group and would introduce a second, empty usage row.
	if err = finishIn(
		ctx,
		tx,
		id,
		Finish{
			ResolvedModel:    u.Model,
			CompletedAt:      s.StartedAt,
			InputTokens:      u.Input,
			CacheReadTokens:  u.CacheRead,
			CacheWriteTokens: u.CacheWrite,
			OutputTokens:     u.Output,
		},
	); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	kind := "model_completion"
	if h == roles.HarnessAntigravity {
		kind = "turn_summary"
	}
	if err = recordReport(ctx, tx, id, s, h, kind, &u.Reasoning, &u); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return errors.Join(tx.Commit())
}

// RecordSubscription replaces one node's complete provider inventory atomically.
// Provider CLIs expose no verified account key. Scope to host and reported group.
func (l *Ledger) RecordSubscription(ctx context.Context, host string, q *fleet.ProviderQuota) error {
	if !roles.Bridged(q.GetProvider()) || host == "" || q.SampledAt <= 0 || !q.Unavailable && len(q.Windows) == 0 {
		return errors.New("invalid provider quota report")
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin subscription: %w", err)
	}
	if err = beginUsageIn(ctx, tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	var latest int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(updated_at),0) FROM usage_sources WHERE provider=? AND host=? AND kind='native'`, q.Provider, host).
		Scan(&latest); err != nil {
		return fmt.Errorf("read last subscription: %w", errors.Join(err, tx.Rollback()))
	}
	if latest >= q.SampledAt {
		return errors.Join(tx.Rollback())
	}
	if q.Unavailable && latest != 0 {
		err = markUnavailable(ctx, tx, host, q)
	} else {
		err = replaceSubscription(ctx, tx, host, q)
	}
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return errors.Join(tx.Commit())
}

func markUnavailable(ctx context.Context, tx *sql.Tx, host string, q *fleet.ProviderQuota) error {
	_, err := tx.ExecContext(
		ctx,
		`UPDATE usage_windows SET status='unavailable', stale_at=?,updated_at=? WHERE provider=? AND scope_key IN
 (SELECT scope_key FROM usage_sources WHERE provider=? AND host=? AND kind='native')`,
		q.SampledAt,
		q.SampledAt,
		q.Provider,
		q.Provider,
		host,
	)
	if err == nil {
		_, err = tx.ExecContext(
			ctx,
			`UPDATE usage_sources SET updated_at=? WHERE provider=? AND host=? AND kind='native'`,
			q.SampledAt,
			q.Provider,
			host,
		)
	}
	if err != nil {
		return fmt.Errorf("mark subscription unavailable: %w", err)
	}
	return nil
}

func replaceSubscription(ctx context.Context, tx *sql.Tx, host string, q *fleet.ProviderQuota) error {
	for _, stmt := range []string{`DELETE FROM usage_windows WHERE provider=? AND scope_key IN (SELECT scope_key FROM usage_sources WHERE host=? AND kind='native' AND scope_key=source_key)`, `DELETE FROM usage_sources WHERE provider=? AND host=? AND kind='native' AND scope_key=source_key`} {
		if _, err := tx.ExecContext(ctx, stmt, q.Provider, host); err != nil {
			return fmt.Errorf("clear subscription: %w", err)
		}
	}
	windows := q.Windows
	if q.Unavailable {
		windows = []*fleet.ProviderQuota_Window{{Claim: "current"}}
	}
	changes := UsageChanges{}
	seen := map[string]bool{}
	for _, w := range windows {
		if w == nil || w.Claim == "" || strings.ContainsAny(w.Group+w.Claim, "\n\r\x00") ||
			w.Used != nil && (*w.Used < 0 || *w.Used > 1 || math.IsNaN(*w.Used)) {
			return fmt.Errorf("invalid %s window", q.Provider)
		}
		src := Attribution{Kind: SourceNative, Host: host, Seat: w.Group}.Membership(Provider(q.Provider), q.SampledAt)
		if !seen[src.Key] {
			changes.Sources = append(changes.Sources, src)
			seen[src.Key] = true
		}
		slot := sampleWindow(
			src,
			0,
			Claim{
				Slot:        w.Claim,
				Utilization: w.Used,
				Reset:       w.ResetAt,
				StaleAt:     new(q.SampledAt + int64(2*providercli.Refresh/time.Second)),
			},
		)
		if w.Used == nil {
			slot.ObservedAt = nil
		}
		if q.Unavailable {
			slot.Status = new("unavailable")
		}
		changes.Windows = append(changes.Windows, slot)
	}
	return writeUsageIn(ctx, tx, changes)
}

func invalidCompletion(h string, u session.TurnUsage) bool {
	return !roles.Bridged(h) || u.Thread == "" || u.ID == "" || u.Model == "" ||
		min(u.Input, u.Output, u.CacheRead, u.CacheWrite, u.Reasoning) < 0 ||
		(!u.MissingOutput && u.Reasoning > u.Output)
}

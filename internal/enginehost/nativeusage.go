package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/roles"
)

// recordNativeUsage writes before the holder cursor advances. Only the attached driver identifies
// the harness. Gateway requests are already accounted for, even when they use the very same model.
func (m *Manager) recordNativeUsage(ctx context.Context, live *liveSession, event session.Event) {
	if m.nativeUsage == nil || live.sess == nil || live.sess.Harness != roles.HarnessCodex {
		return
	}
	switch ev := event.(type) {
	case session.Usage:
		if ev.Model == "" && live.rec != nil && live.rec.threadID == ev.ThreadID {
			ev.Model = live.rec.model
		}
		account := ledger.CodexAccount(live.hostName)
		start := ledger.Start{
			Account: account, Seat: account, Context: live.id, Directory: live.dir, StartedAt: m.now().Unix(),
			RequestedModel: live.model, ReasoningEffort: live.effort,
		}
		if live.step {
			start.AgentID, start.AgentType = live.id, live.agent
		}
		if err := m.nativeUsage.RecordCodex(ctx, start, ev); err != nil {
			m.logger.WarnContext(ctx, "record native Codex usage", "session", live.id, "err", err)
		}
	case session.RateLimit:
		claim := ledger.Claim{Name: ev.Kind, Status: ev.Status, Utilization: ev.Utilization}
		if !ev.ResetsAt.IsZero() {
			claim.Reset = new(ev.ResetsAt.Unix())
		}
		account := ledger.CodexAccount(live.hostName)
		if err := m.nativeUsage.RecordCodexLimit(ctx, account, m.now().Unix(), claim); err != nil {
			m.logger.WarnContext(ctx, "record native Codex quota", "session", live.id, "err", err)
		}
	}
}

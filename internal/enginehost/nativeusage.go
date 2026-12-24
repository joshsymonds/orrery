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
	if m.nativeUsage == nil {
		return
	}
	if u, ok := event.(session.TurnUsage); ok && live.sess != nil && roles.Bridged(live.sess.Harness) {
		now := m.now()
		s := ledger.Start{ObservedMS: now.UnixMilli(),
			Context:         live.id,
			Directory:       live.dir,
			StartedAt:       now.Unix(),
			RequestedModel:  live.model,
			ReasoningEffort: live.effort,
		}
		if live.step {
			s.AgentID, s.AgentType = live.id, live.agent
		}
		if err := m.nativeUsage.RecordCompletion(ctx, live.sess.Harness, live.hostName, s, u); err != nil {
			m.logger.WarnContext(ctx, "record provider usage", "session", live.id, "err", err)
		}
		return
	}
	m.writeNativeUsage(ctx, m.nativeUsage, live, event)
}

type nativeWriter interface {
	RecordCodex(context.Context, ledger.Start, session.Usage) error
	RecordCodexLimit(context.Context, string, int64, ledger.Claim) error
}

func (m *Manager) writeNativeUsage(ctx context.Context, writer nativeWriter, live *liveSession, event session.Event) {
	if live.sess == nil || live.sess.Harness != roles.HarnessCodex {
		return
	}
	switch ev := event.(type) {
	case session.Usage:
		if ev.Model == "" && live.rec != nil && live.rec.threadID == ev.ThreadID {
			ev.Model = live.rec.model
		}
		now := m.now()
		start := ledger.NativeStart(live.hostName, ledger.Start{ObservedMS: now.UnixMilli(),
			Context: live.id, Directory: live.dir, StartedAt: now.Unix(),
			RequestedModel: live.model, ReasoningEffort: live.effort,
		}, ev)
		if live.step {
			start.AgentID, start.AgentType = live.id, live.agent
		}
		if err := writer.RecordCodex(ctx, start, ev); err != nil {
			m.logger.WarnContext(ctx, "record native Codex usage", "session", live.id, "err", err)
		}
	case session.RateLimit:
		claim := ledger.NativeClaim(live.hostName, ev)
		account := ledger.CodexAccount(live.hostName)
		if err := writer.RecordCodexLimit(ctx, account, m.now().Unix(), claim); err != nil {
			m.logger.WarnContext(ctx, "record native Codex quota", "session", live.id, "err", err)
		}
	}
}

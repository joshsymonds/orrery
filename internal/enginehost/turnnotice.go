package enginehost

import (
	"context"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Use committed answers, including held and followed turns, so a later
// prompt or a holder re-adoption cannot change the audience.
func (m *Manager) notifyDone(ctx context.Context, live *liveSession, reply string) {
	if m.notifier == nil {
		return
	}
	prompts, err := m.store.NoticePrompts(ctx, live.id)
	if err != nil {
		// Retry while the turn is still ordered. A failed read is not
		// evidence of a legacy turn and must not publish internal text.
		prompts, err = m.store.NoticePrompts(context.WithoutCancel(ctx), live.id)
		if err != nil {
			m.logger.WarnContext(ctx, "read answered prompts for notice", "session", live.id, "err", err)
			return
		}
	}
	if len(prompts) > 0 {
		first := slices.IndexFunc(prompts, func(p store.NoticePrompt) bool { return !internalPrompt(p) })
		if first < 0 {
			return
		}
		if prompts[first].TurnSeq != prompts[0].TurnSeq {
			// An internal turn followed the owner's turn. Keep its text private.
			reply = m.ownerReply(ctx, live.id, prompts[first].TurnSeq)
		}
	}
	m.notify(ctx, live.id, live.dir, string(protocol.StateDone), reply)
}

func (m *Manager) ownerReply(ctx context.Context, id string, turn int64) string {
	body, err := m.store.DeferredReply(ctx, id, turn)
	if err != nil {
		body, err = m.store.DeferredReply(context.WithoutCancel(ctx), id, turn)
		if err != nil {
			m.logger.WarnContext(ctx, "read owner reply for notice", "session", id, "err", err)
			return ""
		}
	}
	return body
}

// The manager assigns the sender. Event IDs vary across callers, including
// Director notices. A client can choose a similar ID for its own message.
func internalPrompt(p store.NoticePrompt) bool {
	return p.Sender == store.PromptSenderEvent ||
		p.Sender == store.PromptSenderCron && strings.HasPrefix(p.PromptID, "goal:")
}

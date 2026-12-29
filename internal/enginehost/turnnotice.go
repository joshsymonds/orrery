package enginehost

import (
	"context"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Notify on the ordinary done path unless every answered prompt was
// internal. Use committed answers, including held and followed turns, so a
// later prompt or a holder re-adoption cannot change the audience.
func (m *Manager) notifyDone(ctx context.Context, live *liveSession, reply string) {
	if m.notifier == nil {
		return
	}
	prompts, err := m.store.NoticePrompts(ctx, live.id)
	if err != nil {
		m.logger.WarnContext(ctx, "read answered prompts for notice", "session", live.id, "err", err)
	}
	// Legacy turns and failed reads cannot establish internal provenance.
	if err == nil && len(prompts) > 0 {
		first := slices.IndexFunc(prompts, func(p store.NoticePrompt) bool { return !internalPrompt(p) })
		if first < 0 {
			return
		}
		if prompts[first].TurnSeq != prompts[0].TurnSeq {
			// An internal turn followed the owner's turn. Keep its text private.
			reply, err = m.store.DeferredReply(ctx, live.id, prompts[first].TurnSeq)
			if err != nil {
				m.logger.WarnContext(ctx, "read owner reply for notice", "session", live.id, "err", err)
			}
		}
	}
	m.notify(ctx, live.id, live.dir, string(protocol.StateDone), reply)
}

// A client can choose a prompt ID. Its prefix alone cannot silence a reply.
func internalPrompt(p store.NoticePrompt) bool {
	kind, key, _ := strings.Cut(p.PromptID, ":")
	if key == "" {
		return false
	}
	switch kind {
	case "step", "wake", "command", "digest":
		return p.Sender == store.PromptSenderEvent
	case "goal":
		return p.Sender == store.PromptSenderCron || p.Sender == store.PromptSenderEvent
	}
	return false
}

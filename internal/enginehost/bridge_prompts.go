package enginehost

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// An older bridge ignores interrupt targets. Keep successors in the existing
// durable prompt queue until the bridge can accept them safely. On restart
// sealPrompts finds these same write IDs absent from the holder's applied set.
type bridgePrompts struct {
	mu      sync.Mutex
	pending []store.HolderPrompt
}

func (live *liveSession) prompt(p store.HolderPrompt) error {
	if !live.step && roles.Bridged(live.sess.Harness) {
		q := &live.bridge
		q.mu.Lock()
		defer q.mu.Unlock()
		if len(q.pending) > 0 || live.sess.BridgeBusy() {
			q.pending = append(q.pending, p)
			return nil
		}
	}
	if err := live.sess.Prompt(p.WriteID, p.Text); err != nil {
		return fmt.Errorf("send prompt: %w", err)
	}
	return nil
}

func advancesBridge(event session.Event) bool {
	switch ev := event.(type) {
	case session.TurnEnded:
		return true
	case session.Lifecycle:
		return ev.TargetedInterrupt || ev.State == session.LifecycleCancelled || ev.State == session.LifecycleDiscarded
	}
	return false
}

func (m *Manager) advanceBridge(ctx context.Context, live *liveSession) {
	q := &live.bridge
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.pending) > 0 && !live.sess.BridgeBusy() {
		if m.detaching(live) {
			return
		}
		p := q.pending[0]
		q.pending[0] = store.HolderPrompt{}
		q.pending = q.pending[1:]
		if err := live.sess.Prompt(p.WriteID, p.Text); err != nil {
			if m.detaching(live) {
				return
			}
			for _, remaining := range q.pending {
				live.sess.DropPrompt(remaining.WriteID)
			}
			q.pending = nil
			failure := m.failSend(ctx, live, err)
			m.logger.WarnContext(ctx, "send queued bridge prompt", "session", live.id, "err", failure)
			return
		}
	}
}

// A local prompt will get no cancellation receipt from the provider. Commit
// its cancellation with the owner's interrupt, or alone for a withdrawal.
func (m *Manager) cancelBridgePrompts(
	ctx context.Context,
	live *liveSession,
	write string,
	ops ...store.EngineOp,
) ([]string, error) {
	q := &live.bridge
	q.mu.Lock()
	defer q.mu.Unlock()
	match := func(p store.HolderPrompt) bool { return write == "" || p.WriteID == write }
	var ids []string
	for _, p := range q.pending {
		if match(p) {
			ids = append(ids, p.WriteID)
			ops = append(ops, store.EnginePromptState{ID: live.id, WriteID: p.WriteID, State: store.PromptCancelled})
		}
	}
	if len(ops) > 0 {
		if err := m.writer.Commit(ctx, live.id, ops...); err != nil {
			return nil, err
		}
	}
	for _, id := range ids {
		live.sess.DropPrompt(id)
	}
	q.pending = slices.DeleteFunc(q.pending, match)
	return ids, nil
}

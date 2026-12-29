package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Use committed answers, including held and followed turns, so a later
// prompt or a holder re-adoption cannot change the audience.
func (m *Manager) notifyDone(ctx context.Context, live *liveSession, reply string) {
	if m.notifier == nil {
		return
	}
	n := Notice{Session: live.id, Dir: live.dir, State: string(protocol.StateDone), Body: reply}
	p := &replyRead{notice: n}
	p.mu.Lock()
	defer p.mu.Unlock()
	m.replyReads.Store(n.Session, p)
	if err := m.routeReply(ctx, n, m.store); err == nil {
		m.replyReads.CompareAndDelete(n.Session, p)
		return
	}
	// Give a committed turn another chance even on a cancelled caller.
	ctx = context.WithoutCancel(ctx)
	if err := m.routeReply(ctx, n, m.store); err != nil {
		m.logger.WarnContext(ctx, "retry session notice read", "session", n.Session, "err", err)
		select {
		case <-m.idleQuit:
		default:
			p.stop = m.armReply(ctx, p, defaultRetry)
			return
		}
	}
	m.replyReads.CompareAndDelete(n.Session, p)
}

type replyReader interface {
	NoticePrompts(context.Context, string) ([]store.NoticePrompt, error)
	DeferredReply(context.Context, string, int64) (string, error)
}

func (m *Manager) routeReply(ctx context.Context, n Notice, reader replyReader) error {
	prompts, err := reader.NoticePrompts(ctx, n.Session)
	if err != nil {
		return errors.Join(err)
	}
	if len(prompts) > 0 {
		first := firstVisiblePrompt(prompts)
		if first < 0 {
			return nil
		}
		if prompts[first].TurnSeq != prompts[0].TurnSeq {
			// An internal turn followed the owner's turn. Keep its text private.
			n.Body, err = reader.DeferredReply(ctx, n.Session, prompts[first].TurnSeq)
			if err != nil {
				return errors.Join(err)
			}
		}
	}
	m.notifier.Notify(ctx, n)
	return nil
}

// Only failed reads need a timer. Serialize it with the next turn end and
// owner actions for this session without holding the manager lock during I/O.
type replyRead struct {
	mu     sync.Mutex
	notice Notice
	stop   func() bool
}

func (m *Manager) armReply(ctx context.Context, p *replyRead, delay time.Duration) func() bool {
	retry := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		id := p.notice.Session
		if current, _ := m.replyReads.Load(id); current != p {
			return
		}
		if err := m.routeReply(ctx, p.notice, m.store); err != nil {
			p.stop = m.armReply(ctx, p, min(delay+delay, time.Second))
			return
		}
		m.replyReads.CompareAndDelete(id, p)
	}
	if m.afterFunc == nil {
		return time.AfterFunc(delay, retry).Stop
	}
	return m.afterFunc(delay, retry)
}

// Fall back to the writer only when another commit would change the
// audience under a pending read. The next turn needs this same writer.
type replyWriter struct{ writer *Writer }

func (r replyWriter) NoticePrompts(ctx context.Context, id string) ([]store.NoticePrompt, error) {
	snapshot := &store.NoticeSnapshot{ID: id}
	if err := r.writer.Commit(ctx, id, snapshot); err != nil {
		return nil, errors.Join(err)
	}
	return snapshot.Prompts, nil
}

func (r replyWriter) DeferredReply(ctx context.Context, id string, seq int64) (string, error) {
	snapshot := &store.NoticeSnapshot{ID: id, TurnSeq: seq}
	if err := r.writer.Commit(ctx, id, snapshot); err != nil {
		return "", errors.Join(err)
	}
	return snapshot.Body, nil
}

// NoticePrompts describes the latest turn. Finish reading before a new end.
// Seen and superseding state changes simply retire the retry.
func (m *Manager) finishReply(ctx context.Context, id string, deliver bool) {
	value, _ := m.replyReads.Load(id)
	p, ok := value.(*replyRead)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if current, _ := m.replyReads.Load(id); current != p {
		return
	}
	defer m.replyReads.CompareAndDelete(id, p)
	p.stop()
	if !deliver {
		return
	}
	err := m.routeReply(ctx, p.notice, m.store)
	if err != nil && m.writer != nil {
		err = m.routeReply(ctx, p.notice, replyWriter{m.writer})
	}
	if err != nil {
		m.logger.WarnContext(ctx, "session notice unreadable at final attempt", "session", id, "err", err)
	}
}

// Give outstanding reads a final attempt on shutdown, before the router closes.
func (m *Manager) finishReplies(ctx context.Context) {
	m.replyReads.Range(func(key, _ any) bool {
		if id, ok := key.(string); ok {
			m.finishReply(ctx, id, true)
		}
		return true
	})
}

// The manager assigns the sender. Event IDs vary across callers, including
// Director notices. A client can choose a similar ID for its own message.
func internalPrompt(sender, promptID string) bool {
	return sender == store.PromptSenderEvent ||
		sender == store.PromptSenderCron && strings.HasPrefix(promptID, "goal:")
}

// An internal prompt has no done notice of its own to replace a reply the
// router is still delivering. Keep that reply until a normal change or Seen.
func (m *Manager) promptChanged(ctx context.Context, prompt store.EnginePrompt) {
	if !internalPrompt(prompt.Sender, prompt.PromptID) {
		m.changed(ctx, prompt.ID)
	}
}

func firstVisiblePrompt(prompts []store.NoticePrompt) int {
	return slices.IndexFunc(prompts, func(p store.NoticePrompt) bool {
		return !internalPrompt(p.Sender, p.PromptID)
	})
}

// A background agent can reopen a held turn without a new prompt. Its
// continuation inherits the audience of the committed answers. If that
// audience is unknown, keep the pending notice until a new notice or Seen.
func (m *Manager) openedTurnChanged(ctx context.Context, id string) {
	if m.notifier == nil {
		return
	}
	prompts, err := m.store.NoticePrompts(ctx, id)
	if err != nil {
		m.logger.WarnContext(ctx, "read reopened turn audience", "session", id, "err", err)
		return
	}
	if len(prompts) == 0 || firstVisiblePrompt(prompts) >= 0 {
		m.changed(ctx, id)
	}
}

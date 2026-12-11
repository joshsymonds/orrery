package enginehost

import (
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// callLongs is the stuck clocks of a Director's main-conversation tool calls, held by its liveSession. armed holds the clock
// armed for each open call that is counting, by tool use id (see syncCallLongsLocked). noticed holds the ids of the calls
// whose engine_call_long is queued, or was stored before a re-adoption, so a call is noticed at most once. The manager's lock
// guards both.
type callLongs struct {
	armed   map[string]*longTimer
	noticed map[string]bool
}

// longTimer is one armed clock, whose stop stops its timer. A clock notices its call only while it is still the armed clock of
// that call, so a clock disarmed before it fires notices nothing.
type longTimer struct {
	stop func() bool
}

// arm records timer as the armed clock of call id.
func (c *callLongs) arm(id string, timer *longTimer) {
	if c.armed == nil {
		c.armed = map[string]*longTimer{}
	}
	c.armed[id] = timer
}

// notice records that call id has been noticed, so no clock is armed for it again.
func (c *callLongs) notice(id string) {
	if c.noticed == nil {
		c.noticed = map[string]bool{}
	}
	c.noticed[id] = true
}

// syncCallLongsLocked brings the stuck clocks of live in line with its open calls at the reading at. A Director's open call
// that is counting, which is not paused and has not been noticed, has a clock armed for watchToolStuck less its counted time.
// A clock whose call has closed or is paused is disarmed. A step keeps its own watch and has no clock here. The caller holds
// the lock.
func (m *Manager) syncCallLongsLocked(live *liveSession, at time.Time) {
	if live.step {
		return
	}
	for id := range live.longs.armed {
		if _, paused, open := live.calls.counted(at, id); !open || paused {
			disarmCallLongLocked(live, id)
		}
	}
	for _, call := range live.calls.open() {
		if _, armed := live.longs.armed[call.id]; armed || live.longs.noticed[call.id] {
			continue
		}
		counted, paused, _ := live.calls.counted(at, call.id)
		if !paused {
			m.armCallLongLocked(live, call.id, watchToolStuck-counted)
		}
	}
}

// armCallLongLocked arms the clock of call id to fire after remaining, or at once when none remains. The caller holds the lock.
func (m *Manager) armCallLongLocked(live *liveSession, id string, remaining time.Duration) {
	timer := &longTimer{}
	live.longs.arm(id, timer)
	timer.stop = m.afterFunc(max(remaining, 0), func() { m.noticeCallLong(live, id, timer) })
}

// disarmCallLongLocked stops the clock of call id, if one is armed. A clock that has fired cannot be stopped, but it notices
// nothing once it is disarmed (see noticeCallLong). The caller holds the lock.
func disarmCallLongLocked(live *liveSession, id string) {
	timer, armed := live.longs.armed[id]
	if !armed {
		return
	}
	delete(live.longs.armed, id)
	timer.stop()
}

// disarmAllCallLongsLocked disarms every clock of live, as its turn ends, its process exits or it is stopped. The caller holds
// the lock.
func disarmAllCallLongsLocked(live *liveSession) {
	for id := range live.longs.armed {
		disarmCallLongLocked(live, id)
	}
}

// noticeCallLong is the function a clock calls when it fires. A clock that is no longer the armed clock of its call notices
// nothing. Otherwise the call has run for watchToolStuck, not counting its pauses, and it is noticed once: its engine_call_long
// is queued for the session, and the call is marked noticed, so no clock is armed for it again. Nothing else follows.
func (m *Manager) noticeCallLong(live *liveSession, id string, timer *longTimer) {
	m.mu.Lock()
	if live.longs.armed[id] != timer {
		m.mu.Unlock()
		return
	}
	delete(live.longs.armed, id)
	call := live.calls.calls[id]
	if call == nil {
		m.mu.Unlock()
		return
	}
	live.longs.notice(id)
	notice := store.EngineCallLong{
		ID: live.id, ToolUseID: id, Tool: call.name, Label: callLabel(call.name, call.input), Start: call.started,
	}
	m.mu.Unlock()
	if err := m.writer.Queue(live.id, notice); err != nil {
		m.logger.Warn("queue engine_call_long", "session", live.id, "tool_use_id", id, "err", err)
	}
}

// restoreCallLongsLocked settles the stuck clocks of live once its open calls are restored (see restoreCallsLocked). The clocks
// the replay armed were for the tracker it replaced, so each is disarmed. A call whose engine_call_long is stored in long is
// noticed already, and each other open call is armed for what remains of watchToolStuck. The caller holds the lock.
func (m *Manager) restoreCallLongsLocked(live *liveSession, long []string, at time.Time) {
	disarmAllCallLongsLocked(live)
	for _, id := range long {
		live.longs.notice(id)
	}
	m.syncCallLongsLocked(live, at)
}

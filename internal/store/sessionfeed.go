package store

type sessionChange struct {
	seq      int64
	sessions []string
}

// OnSessionEvents sets fn as the hook a store write that commits calls, once, after it commits and its connection is
// free again. seq is the largest seq of the events rows the write inserted, 0 when it inserted none, so a write that
// changed owed state with no event appended has seq 0. sessions is the sorted, distinct session ids the write names:
// the session of each events row it inserted, each engine text row it inserted, updated or deleted, each caller event,
// put-off mark and prompt state it inserted, updated or deleted, the caller of each step it inserted or updated when
// the caller is set, the working conversation of the design of each design step it updated, the session of each epic
// session it inserted or updated, and the steerer session of each epic
// whose revision it moved, when the epic has one. The prune of old events, which names no session, calls nothing for
// its deletes. A write that rolls back, fails to commit or names no session calls nothing. A nil fn clears the hook.
// It is safe to call while writes run.
func (s *Store) OnSessionEvents(fn func(seq int64, sessions []string)) {
	if fn == nil {
		s.sessionEvents.Store(nil)
		return
	}
	s.sessionEvents.Store(&fn)
}

// fireSessionEvents calls the hook OnSessionEvents set with change's seq and sessions, when one is set and change names
// a session.
func (s *Store) fireSessionEvents(change sessionChange) {
	if len(change.sessions) == 0 {
		return
	}
	if fn := s.sessionEvents.Load(); fn != nil {
		(*fn)(change.seq, change.sessions)
	}
}

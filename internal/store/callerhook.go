package store

import "context"

// callerEventKey is the context key withCallerEvent sets.
type callerEventKey struct{}

// withCallerEvent returns ctx marked for a statement that creates a caller event: the end of work a session waits on.
// The write's writeConn records the mark when such a statement runs and succeeds, so the write calls the OnCallerEvent
// hook once it commits. A helper passes the marked context to its own statement only.
func withCallerEvent(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerEventKey{}, true)
}

// OnCallerEvent sets fn as the hook that a store write creating a caller event calls. Such a write ends work a session
// waits on, and it calls the hook once, synchronously, right after it commits. A write that rolls back or fails to
// commit calls nothing. A nil fn clears the hook. It is safe to call while writes run.
func (s *Store) OnCallerEvent(fn func()) {
	if fn == nil {
		s.callerEvent.Store(nil)
		return
	}
	s.callerEvent.Store(&fn)
}

// fireCallerEvent calls the hook OnCallerEvent set, when one is set. It takes no store lock.
func (s *Store) fireCallerEvent() {
	if fn := s.callerEvent.Load(); fn != nil {
		(*fn)()
	}
}

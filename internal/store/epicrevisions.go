package store

import (
	"slices"
	"sync"
	"sync/atomic"
)

// sortedKeys returns the keys of set, sorted.
func sortedKeys[V any](set map[string]V) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// epicsListener is one listener ListenEpicsChanged added. stopped is set once its stop has run, so a write that took
// the listeners before the stop does not call it after.
type epicsListener struct {
	fn      func(epics []string)
	stopped atomic.Bool
}

// epicsListeners is the store's epics-changed listeners, in the order they were added. mu guards list.
type epicsListeners struct {
	mu   sync.Mutex
	list []*epicsListener
}

// ListenEpicsChanged adds fn as a listener that a store write which moved any epic's revision calls, once, after it
// commits and its connection is free again, with the ids of the epics it moved, sorted. Each listener is called in the
// order it was added, and a write that rolls back, fails to commit or moves no epic calls none. It returns stop, which
// removes fn alone and so leaves the other listeners as they are. stop may be called more than once, and it is safe to
// call while writes run: a write that has not yet called fn after stop returns does not call it, though a call already
// under way may finish. A nil fn adds nothing and stop does nothing.
func (s *Store) ListenEpicsChanged(fn func(epics []string)) (stop func()) {
	if fn == nil {
		return func() {}
	}
	listener := &epicsListener{fn: fn}
	s.epicsChanged.mu.Lock()
	s.epicsChanged.list = append(s.epicsChanged.list, listener)
	s.epicsChanged.mu.Unlock()
	return func() {
		listener.stopped.Store(true)
		s.epicsChanged.mu.Lock()
		defer s.epicsChanged.mu.Unlock()
		s.epicsChanged.list = slices.DeleteFunc(
			s.epicsChanged.list, func(x *epicsListener) bool { return x == listener },
		)
	}
}

// fireEpicsChanged calls each listener ListenEpicsChanged added, in the order added, with epics, when epics is not
// empty. The listeners are taken under the lock and called outside it, so a listener may add or stop a listener.
func (s *Store) fireEpicsChanged(epics []string) {
	if len(epics) == 0 {
		return
	}
	s.epicsChanged.mu.Lock()
	listeners := slices.Clone(s.epicsChanged.list)
	s.epicsChanged.mu.Unlock()
	for _, listener := range listeners {
		if !listener.stopped.Load() {
			listener.fn(epics)
		}
	}
}

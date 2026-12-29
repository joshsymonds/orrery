package store

import "sync"

// The one controller writer records invalidations before waking the scheduler.
// Readers own independent cursors. Losing the window costs one fresh read of
// the open members. Neither startup nor correctness relies on retaining it.
type wakeChanges struct {
	mu  sync.Mutex
	seq uint64
	ids [1024]string
}

func (w *wakeChanges) record(ops []EngineOp) {
	for _, op := range ops {
		switch v := op.(type) {
		case StepEnd:
			w.changed(v.ID)
		case *StepEnd:
			w.changed(v.ID)
		case StepLoop:
			w.changed(v.ID)
		case *StepLoop:
			w.changed(v.ID)
		case GoalWrite:
			w.changed(v.ID)
		case *GoalWrite:
			w.changed(v.ID)
		}
	}
}

func (w *wakeChanges) changed(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ids[w.seq%uint64(len(w.ids))] = id
	w.seq++
}

// WakeStepChanges returns possible changes since the last read. The zero
// cursor and an overrun both require reloading all outstanding steps.
func (s *Store) WakeStepChanges(after uint64) (next uint64, ids []string, refresh bool) {
	w := &s.wakeChanges
	w.mu.Lock()
	defer w.mu.Unlock()
	next = w.seq + 1
	if after == 0 || next-after > uint64(len(w.ids)) {
		return next, nil, true
	}
	for i := after; i < next; i++ {
		ids = append(ids, w.ids[(i-1)%uint64(len(w.ids))])
	}
	return next, ids, false
}

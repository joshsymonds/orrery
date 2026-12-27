package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
)

// record caches one committed Storage version under Ledger.mu. Keep the active
// JSON separate so mutations and returned snapshots get private copies without
// parsing every account. The settled map and its values are immutable.
type record struct {
	version int64
	active  []byte
	settled map[string]json.RawMessage
	history []byte
	live    map[string]json.RawMessage
}

// load always consults Storage. A different controller, or a save whose reply
// was lost, can have advanced the version since our last successful write.
func (l *Ledger) load(ctx context.Context) (*record, error) {
	version, data, err := l.storage.Load(ctx)
	if err != nil {
		return nil, fmt.Errorf("load fleet record: %w", err)
	}
	if l.cached != nil && l.cached.version == version {
		return l.cached, nil
	}
	s, err := decode(data)
	if err != nil {
		return nil, err
	}
	rec, err := s.encode(version, nil)
	if err != nil {
		return nil, err
	}
	l.cached = rec
	return rec, nil
}

func (r *record) state() (*state, error) {
	s, err := decode(r.active)
	if err != nil {
		return nil, err
	}
	s.Settled = r.settled
	return s, nil
}

// editHistory copies the index only on the first change in this transaction.
// An unsuccessful save must leave the previous version intact.
func (s *state) editHistory() map[string]json.RawMessage {
	if !s.historyChanged {
		s.Settled = maps.Clone(s.Settled)
		s.historyChanged = true
	}
	return s.Settled
}

func (s *state) encode(version int64, previous *record) (*record, error) {
	r := &record{version: version, settled: s.Settled}
	s.Settled = nil
	var err error
	r.active, err = json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("encode fleet record: %w", err)
	}
	if previous != nil && !s.historyChanged {
		r.history = previous.history
	} else {
		r.history, err = json.Marshal(r.settled)
		if err != nil {
			return nil, fmt.Errorf("encode fleet history: %w", err)
		}
	}
	return r, nil
}

// Storage still requires one complete schema-1 JSON object per changed version.
func (r *record) data() []byte {
	const field = `,"settled":`
	data := make([]byte, 0, len(r.active)+len(field)+len(r.history))
	data = append(data, r.active[:len(r.active)-1]...)
	data = append(data, field...)
	data = append(data, r.history...)
	return append(data, '}')
}

// Lookup reads one live or settled reservation. Queued requests have none.
// Build the live index lazily once per version, even for a whole queue of misses.
func (l *Ledger) Lookup(ctx context.Context, id string) (Reservation, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec, err := l.load(ctx)
	if err != nil {
		return Reservation{}, false, err
	}
	if rec.live == nil {
		var index struct {
			Live map[string]json.RawMessage `json:"live"`
		}
		if err = json.Unmarshal(rec.active, &index); err != nil {
			return Reservation{}, false, fmt.Errorf("index live reservations: %w", err)
		}
		rec.live = index.Live
	}
	if data, ok := rec.live[id]; ok {
		var r Reservation
		if err = json.Unmarshal(data, &r); err != nil {
			return Reservation{}, false, fmt.Errorf("decode live %s: %w", id, err)
		}
		return r, true, nil
	}
	return (&state{Settled: rec.settled}).history(id)
}

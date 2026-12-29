package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
)

// record caches one committed Storage version under Ledger.mu. Keep the active
// JSON separate so mutations and returned snapshots get private copies without
// parsing every account. The settled map and its values are immutable.
type record struct {
	version        int64
	historyVersion int64
	active         []byte
	settled        map[string]json.RawMessage
	history        []byte
	live           map[string]json.RawMessage
	projects       []string
}

// Parts is an optional Storage extension. Both versions come from one snapshot.
// A matching version omits its payload. History version zero means inline history.
// SaveFleetParts applies the same CAS as Save and stamps non-nil history with
// that version. Nil history keeps the previous history row untouched.
type Parts interface {
	LoadFleetParts(
		ctx context.Context,
		active, history int64,
	) (version, historyVersion int64, data, settled []byte, err error)
	SaveFleetParts(ctx context.Context, version int64, active, history []byte) error
}

// Older controllers must fail closed instead of reading a partial schema-1 record.
const splitHeader = "fleet/2\n"

// LoadCombined implements Storage.Load for wrappers that only understand whole records.
func LoadCombined(ctx context.Context, p Parts) (int64, []byte, error) {
	r, err := loadParts(ctx, p, nil)
	if err != nil || r.version == 0 {
		return 0, nil, err
	}
	return r.version, r.data(), nil
}

// SaveCombined implements Storage.Save for the same wrappers.
func SaveCombined(ctx context.Context, p Parts, version int64, data []byte) error {
	r, err := inlineRecord(version, data)
	if err != nil {
		return err
	}
	return r.saveParts(ctx, p, true)
}

// Always check the durable version, including after a lost commit reply.
func (l *Ledger) load(ctx context.Context) (*record, error) {
	var r *record
	var err error
	if p, ok := l.storage.(Parts); ok {
		r, err = currentParts(ctx, p, l.cached)
	} else {
		var version int64
		var data []byte
		version, data, err = l.storage.Load(ctx)
		if err == nil {
			if l.cached != nil && l.cached.version == version {
				return l.cached, nil
			}
			r, err = inlineRecord(version, data)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("load fleet record: %w", err)
	}
	l.cached = r
	return r, nil
}

func currentParts(ctx context.Context, p Parts, cached *record) (*record, error) {
	r, err := loadParts(ctx, p, cached)
	if err != nil {
		return nil, err
	}
	if u, ok := p.(projectRecovery); ok && u.PendingProjects() {
		return r.recoverProjects(ctx, p, u)
	}
	return r, nil
}

func inlineRecord(version int64, data []byte) (*record, error) {
	s, err := decode(data)
	if err != nil {
		return nil, err
	}
	return s.encode(version, nil)
}

func loadParts(ctx context.Context, p Parts, cached *record) (*record, error) {
	var v, h int64
	if cached != nil {
		v, h = cached.version, cached.historyVersion
	}
	version, hv, data, history, err := p.LoadFleetParts(ctx, v, h)
	if err != nil {
		return nil, fmt.Errorf("load fleet parts: %w", err)
	}
	if version == v && hv != h {
		return nil, fmt.Errorf("%w: history changed without fleet CAS", ErrInvalid)
	}
	if cached != nil && version == v {
		return cached, nil
	}
	if hv == 0 {
		return inlineRecord(version, data)
	}
	active, ok := bytes.CutPrefix(data, []byte(splitHeader))
	if !ok || hv > version || len(active) == 0 {
		return nil, fmt.Errorf("%w: inconsistent fleet parts", ErrInvalid)
	}
	if _, err = decode(active); err != nil {
		return nil, err
	}
	r := &record{version: version, historyVersion: hv, active: active, history: history}
	if hv == h {
		r.history, r.settled = cached.history, cached.settled
	} else if err = json.Unmarshal(history, &r.settled); err != nil || r.settled == nil {
		return nil, fmt.Errorf("%w: invalid settled fleet accounts", ErrInvalid)
	}
	return r, nil
}

func (r *record) save(ctx context.Context, storage Storage, changed bool) error {
	if parts, ok := storage.(Parts); ok {
		return r.saveParts(ctx, parts, changed)
	}
	if err := storage.Save(ctx, r.version, r.data()); err != nil {
		return fmt.Errorf("save combined fleet: %w", err)
	}
	return nil
}

func (r *record) saveParts(ctx context.Context, p Parts, changed bool) error {
	var history []byte
	if changed || r.historyVersion == 0 {
		history = r.history
		r.historyVersion = r.version
	}
	if err := p.SaveFleetParts(ctx, r.version, append([]byte(splitHeader), r.active...), history); err != nil {
		return fmt.Errorf("save fleet parts: %w", err)
	}
	return nil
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
		r.historyVersion = previous.historyVersion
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
	r, found, err := rec.lookup(id)
	u, ok := l.storage.(projectRecovery)
	if err != nil || !found || !ok || rec.settled[id] == nil || !u.UnresolvedProject(r.Request.Project) {
		return r, found, err
	}
	// The caller needs this account. Retry its worktree without polling
	// other settled projects, then read the committed result of the CAS.
	changed, err := u.RecoverProjects(ctx, []string{r.Request.Project}, true)
	if err != nil {
		return Reservation{}, false, fmt.Errorf("recover settled project: %w", err)
	}
	if !changed {
		return r, true, nil
	}
	rec, err = l.load(ctx)
	if err != nil {
		return Reservation{}, false, err
	}
	return rec.lookup(id)
}

func (r *record) lookup(id string) (Reservation, bool, error) {
	if r.live == nil {
		var index struct {
			Live map[string]json.RawMessage `json:"live"`
		}
		if err := json.Unmarshal(r.active, &index); err != nil {
			return Reservation{}, false, fmt.Errorf("index live reservations: %w", err)
		}
		r.live = index.Live
	}
	if data, ok := r.live[id]; ok {
		var live Reservation
		if err := json.Unmarshal(data, &live); err != nil {
			return Reservation{}, false, fmt.Errorf("decode live %s: %w", id, err)
		}
		return live, true, nil
	}
	return (&state{Settled: r.settled}).history(id)
}

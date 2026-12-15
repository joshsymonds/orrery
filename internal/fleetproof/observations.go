package fleetproof

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// ErrSourceGap distinguishes an intact partial snapshot from damaged storage.
var ErrSourceGap = fmt.Errorf("incomplete observation source: %w", ErrUnpublished)

// ObservationLog has one writer (the installed controller). Only notifications
// live in memory. A successor is acknowledged by asking for the cut after it.
type ObservationLog struct {
	StateDir   string
	Key        [32]byte
	Now        func() time.Time
	ValidUntil func() time.Time
	mu         sync.Mutex
	changed    chan struct{}
	failed     map[string]bool
}

type observationState struct {
	Exercise string             `json:"exercise"`
	Position uint64             `json:"position"`
	Events   []observationEvent `json:"events"`
}
type observationEvent struct {
	Source     v1.ProofSource `json:"source"`
	Generation uint64         `json:"generation"`
	Snapshot   string         `json:"snapshot"`
	Facts      [][]byte       `json:"facts"`
	Gap        v1.ProofSource `json:"gap"`
	End        bool           `json:"end"`
}

func (l *ObservationLog) signature(data []byte) []byte {
	mac := hmac.New(sha256.New, l.Key[:])
	mac.Write([]byte("orrery-proof-observations-v1\x00"))
	mac.Write(data)
	return mac.Sum(nil)
}

// The authenticated image covers end markers, source gaps and the consumed
// prefix as well as exact protobuf bytes. Never repair an unreadable image.
func (l *ObservationLog) update(id string, create bool, change func(*observationState) (bool, error)) error {
	if id == "" || l.failed[id] || l.Key == [32]byte{} {
		return ErrUnavailable
	}
	dir, err := openState(l.StateDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if unix.Flock(fd, unix.LOCK_EX) != nil {
		return ErrUnavailable
	}
	name := "proof-observations-" + checksum([]byte(id))
	state, missing, err := l.read(dir, name, id)
	if err != nil || missing && !create {
		return ErrUnavailable
	}
	write, err := change(state)
	if err != nil || (!missing && !write) {
		return err
	}
	return l.save(dir, name, state)
}

func (l *ObservationLog) read(dir *os.File, name, id string) (*observationState, bool, error) {
	raw, err := readPrivate(dir, name, math.MaxInt64-1)
	if errors.Is(err, fs.ErrNotExist) {
		return &observationState{Exercise: id, Position: 1}, true, nil
	}
	if err != nil || len(raw) < sha256.Size || !hmac.Equal(raw[:sha256.Size], l.signature(raw[sha256.Size:])) {
		return nil, false, ErrUnavailable
	}
	var state observationState
	if json.Unmarshal(raw[sha256.Size:], &state) != nil || state.Exercise != id || state.Position == 0 ||
		state.Position > uint64(len(state.Events))+1 {
		return nil, false, ErrUnavailable
	}
	return &state, false, nil
}

func (l *ObservationLog) save(dir *os.File, name string, state *observationState) error {
	fd := int(dir.Fd())
	data, err := json.Marshal(state)
	if err != nil {
		return ErrUnavailable
	}
	tmp := name + ".new"
	if err = unix.Unlinkat(fd, tmp, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrUnavailable
	}
	f, err := openAt(dir, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL)
	if err != nil {
		return err
	}
	_, w := f.Write(append(l.signature(data), data...))
	if errors.Join(w, f.Sync(), f.Close()) != nil || unix.Renameat(fd, tmp, fd, name) != nil || dir.Sync() != nil {
		return ErrUnavailable
	}
	return nil
}

func (l *ObservationLog) fresh() fleet.Freshness {
	return fleet.Freshness{Authenticated: true, ObservedAt: l.Now(), ValidUntil: l.ValidUntil()}
}

// Open restores the last acknowledged prefix, initially empty.
func (l *ObservationLog) Open(ctx context.Context, id string) (CollectionCut, fleet.Freshness, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := CollectionCut{ExerciseID: id}
	err := l.update(id, true, func(state *observationState) (bool, error) {
		cut.Generation = state.Position
		return false, ctx.Err()
	})
	return cut, l.fresh(), err
}

// Next waits only when the prefix has no committed successor.
func (l *ObservationLog) Next(ctx context.Context, after CollectionCut) (CollectionCut, fleet.Freshness, bool, error) {
	for {
		l.mu.Lock()
		if l.changed == nil {
			l.changed = make(chan struct{})
		}
		wake := l.changed
		more, end := false, false
		err := l.update(after.ExerciseID, false, func(state *observationState) (bool, error) {
			if ctx.Err() != nil || after.Generation == 0 || after.Generation > uint64(len(state.Events))+1 {
				return false, ErrUnavailable
			}
			more = after.Generation <= uint64(len(state.Events))
			end = !more && len(state.Events) > 0 && state.Events[len(state.Events)-1].End
			if after.Generation > state.Position {
				state.Position = after.Generation
				return true, nil
			}
			return false, nil
		})
		l.mu.Unlock()
		if err != nil || more || end {
			if more {
				after.Generation++
			}
			return after, l.fresh(), more, err
		}
		select {
		case <-ctx.Done():
			return after, fleet.Freshness{}, false, fmt.Errorf("wait for observation: %w", ctx.Err())
		case <-wake:
		}
	}
}

func (event *observationEvent) unique(previous []observationEvent) error {
	seen := map[string]*v1.ProofObservation{}
	for _, old := range previous {
		for _, data := range old.Facts {
			fact := new(v1.ProofObservation)
			if proto.Unmarshal(data, fact) != nil {
				return ErrUnavailable
			}
			seen[fact.ObservationId] = fact
		}
	}
	unique := event.Facts[:0]
	for _, data := range event.Facts {
		fact := new(v1.ProofObservation)
		if proto.Unmarshal(data, fact) != nil {
			return ErrUnavailable
		}
		if prev := seen[fact.ObservationId]; prev != nil {
			if fact.Source != provider && fact.Source != billing {
				prev.Observed = fact.Observed
			}
			if !proto.Equal(prev, fact) {
				return ErrUnavailable
			}
			continue
		}
		seen[fact.ObservationId] = fact
		unique = append(unique, data)
	}
	event.Facts = unique
	return nil
}

func (l *ObservationLog) appendEvent(id string, event observationEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.update(id, false, func(state *observationState) (bool, error) {
		if len(state.Events) > 0 && state.Events[len(state.Events)-1].End {
			return false, ErrUnavailable
		}
		if event.Generation != 0 {
			if seen, checkErr := event.replayed(state.Events); seen || checkErr != nil {
				return false, checkErr
			}
		}
		if len(event.Facts) > 0 {
			if err := event.unique(state.Events); err != nil {
				return false, err
			}
			if len(event.Facts) == 0 && event.Gap == 0 && event.Generation == 0 {
				return false, nil
			}
		}
		state.Events = append(state.Events, event)
		return true, nil
	})
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
	return err
}

// Record is called synchronously by the authenticated adapter. A single
// notification may contain several facts from the same service operation.
func (l *ObservationLog) Record(id string, facts ...*v1.ProofObservation) error {
	return l.RecordBatch(id, 0, facts...)
}

// RecordBatch commits partial facts and their source failure together.
func (l *ObservationLog) RecordBatch(id string, gap v1.ProofSource, facts ...*v1.ProofObservation) error {
	return l.record(id, observationEvent{Gap: gap}, facts)
}

// Import freezes the original source generation and snapshot identity even
// when the source is empty or repeats facts from an earlier notification.
func (l *ObservationLog) Import(source, gap v1.ProofSource, batch ObservationBatch) error {
	if batch.Cut.Generation == 0 || source == 0 || gap != 0 && gap != source {
		return ErrUnavailable
	}
	for _, fact := range batch.Facts {
		if fact.GetSource() != source {
			return ErrUnavailable
		}
	}
	return l.record(
		batch.Cut.ExerciseID,
		observationEvent{Source: source, Generation: batch.Cut.Generation, Gap: gap},
		batch.Facts,
	)
}

// ImportProviderPrefix preserves the single generation shared by the
// provider list, its guard budget and independently acquired billing reads.
func (l *ObservationLog) ImportProviderPrefix(gap v1.ProofSource, batch ObservationBatch) error {
	if batch.Cut.Generation == 0 || gap != 0 && gap != provider && gap != billing {
		return ErrUnavailable
	}
	for _, fact := range batch.Facts {
		if fact.GetSource() != provider && fact.GetSource() != billing &&
			(fact.GetSource() != policy || fact.GetCost() == nil) {
			return ErrUnavailable
		}
	}
	return l.record(
		batch.Cut.ExerciseID,
		observationEvent{Source: provider, Generation: batch.Cut.Generation, Gap: gap},
		batch.Facts,
	)
}

func (event *observationEvent) replayed(previous []observationEvent) (bool, error) {
	for _, old := range previous {
		if old.Source != event.Source {
			continue
		}
		if old.Generation == event.Generation && old.Snapshot == event.Snapshot {
			return true, nil
		}
		if old.Generation >= event.Generation {
			return false, ErrUnavailable
		}
	}
	return false, nil
}

func (l *ObservationLog) record(id string, event observationEvent, facts []*v1.ProofObservation) error {
	for _, fact := range facts {
		if fact.GetObservationId() == "" || fact.Source == 0 || fact.Fact == nil || !fact.Observed.IsValid() ||
			fact.Provenance == 0 {
			return ErrUnavailable
		}
		data, err := proto.MarshalOptions{Deterministic: true}.Marshal(fact)
		if err != nil {
			return ErrUnavailable
		}
		event.Facts = append(event.Facts, data)
	}
	if event.Generation != 0 {
		data, err := json.Marshal(event)
		if err != nil {
			return ErrUnavailable
		}
		event.Snapshot = checksum(data)
	}
	return l.appendEvent(id, event)
}

// End is explicit even for a collection that produced no facts.
func (l *ObservationLog) End(id string) error { return l.appendEvent(id, observationEvent{End: true}) }

// Gap records an unresolved source failure.
func (l *ObservationLog) Gap(id string, source v1.ProofSource) error {
	if source == 0 {
		return ErrUnavailable
	}
	return l.appendEvent(id, observationEvent{Gap: source})
}

// Producer returns a read-only snapshot adapter for one source.
func (l *ObservationLog) Producer(source v1.ProofSource) ObservationProducer {
	return func(ctx context.Context, cut CollectionCut) (ObservationBatch, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		batch := ObservationBatch{Cut: cut}
		gap := false
		err := l.update(cut.ExerciseID, false, func(state *observationState) (bool, error) {
			if cut.Generation == 0 || cut.Generation > uint64(len(state.Events))+1 {
				return false, ErrUnavailable
			}
			for _, event := range state.Events[:cut.Generation-1] {
				gap = gap || event.Gap == source
				if err := event.project(source, &batch); err != nil {
					return false, err
				}
			}
			return false, ctx.Err()
		})
		if err != nil {
			return ObservationBatch{}, err
		}
		if gap {
			return batch, ErrSourceGap
		}
		return batch, nil
	}
}

// Order verifies the assembled snapshot against the same durable prefix.
// Source reads may be grouped differently, particularly on restart.
func (l *ObservationLog) Order(cut CollectionCut, facts []*v1.ProofObservation) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.update(cut.ExerciseID, false, func(state *observationState) (bool, error) {
		if cut.Generation == 0 || cut.Generation > uint64(len(state.Events))+1 {
			return false, ErrUnavailable
		}
		byID := make(map[string]*v1.ProofObservation, len(facts))
		for _, fact := range facts {
			byID[fact.GetObservationId()] = fact
		}
		ordered := make([]*v1.ProofObservation, 0, len(facts))
		for _, event := range state.Events[:cut.Generation-1] {
			for _, data := range event.Facts {
				original := new(v1.ProofObservation)
				if proto.Unmarshal(data, original) != nil || !proto.Equal(original, byID[original.ObservationId]) {
					return false, ErrUnavailable
				}
				ordered = append(ordered, original)
			}
		}
		if len(ordered) != len(facts) {
			return false, ErrUnavailable
		}
		copy(facts, ordered)
		return false, nil
	})
}

// Fail wakes readers when even the gap could not be made durable.
// Failure of the observation store must never block remote disposal.
func (l *ObservationLog) Fail(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed == nil {
		l.failed = make(map[string]bool)
	}
	l.failed[id] = true
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
}

func (event *observationEvent) project(source v1.ProofSource, batch *ObservationBatch) error {
	for _, data := range event.Facts {
		fact := new(v1.ProofObservation)
		if proto.Unmarshal(data, fact) != nil {
			return ErrUnavailable
		}
		if fact.Source == source {
			batch.Facts = append(batch.Facts, fact)
		}
	}
	return nil
}

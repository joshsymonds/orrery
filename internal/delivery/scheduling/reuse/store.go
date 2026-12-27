package reuse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	recordFormat = 1
	// private is the mode of directories and executables, and regular of other files.
	private     = 0o700
	regular     = 0o600
	attemptsDir = "attempts"
	contentDir  = "content"
	incomingDir = "incoming"
)

// Options bounds a store. Every bound is required.
type Options struct {
	// Now is the clock. A nil Now is time.Now.
	Now func() time.Time
	// Retain is how long content lasts after the last claim on it, or completion, whichever is later.
	// Outstanding deliveries extend retention until acknowledged or detached.
	Retain time.Duration
	// History is how much longer the record of an attempt and its consumers lasts.
	History time.Duration
	// MaxBytes bounds retained content.
	MaxBytes int64
	// MaxAttempts bounds recorded attempts.
	MaxAttempts int
}

// Store is one durable set of attempts and their results. Its methods can be called concurrently.
type Store struct {
	dir     string
	policy  Policy
	options Options
	lease   *os.File

	mu sync.Mutex
	// attempts and consumers index what is on disk. A record is replaced and never changed in place, so one that was
	// read under mu stays valid after it.
	attempts  map[string]*record
	consumers map[string]string
	damaged   map[string]bool
	// pins counts readers of each digest, whose content must outlast them.
	pins     map[string]int
	sequence int64
	// kept is an upper bound on distinct content bytes since the last collection.
	kept     int64
	unusable error
}

// record is the whole durable state of one attempt.
type record struct {
	Attempt  string `json:"attempt"`
	Sequence int64  `json:"sequence"`
	Origin   string `json:"origin"`
	Launch   int    `json:"launch"`
	// Key, Boundary and Version are empty for private work.
	Key         string       `json:"key"`
	Boundary    string       `json:"boundary"`
	Version     string       `json:"version"`
	Outputs     []output     `json:"outputs"`
	OutputBytes int64        `json:"outputBytes"`
	Closed      bool         `json:"closed"`
	Subscribers []subscriber `json:"subscribers"`
	Result      *settled     `json:"result"`
	// Expires is when content may go, and Stripped records that it has.
	Expires  time.Time `json:"expires"`
	Stripped bool      `json:"stripped"`
}

type output struct {
	Path     string `json:"path"`
	Optional bool   `json:"optional"`
}

type subscriber struct {
	Consumer    string    `json:"consumer"`
	Fingerprint string    `json:"fingerprint"`
	Kind        Kind      `json:"kind"`
	Reason      string    `json:"reason"`
	Claimed     time.Time `json:"claimed"`
	Detached    bool      `json:"detached"`
	Collected   bool      `json:"collected"`
}

type settled struct {
	// Fingerprint identifies the receipt that completed the attempt.
	Fingerprint string     `json:"fingerprint"`
	Outcome     Outcome    `json:"outcome"`
	Withheld    string     `json:"withheld"`
	Evidence    Evidence   `json:"evidence"`
	Text        Artifact   `json:"text"`
	Artifacts   []Artifact `json:"artifacts"`
	Recorded    time.Time  `json:"recorded"`
	// Finished is the earlier of the worker's end time and Recorded.
	Finished time.Time `json:"finished"`
}

// envelope exposes a record that was cut short or partly edited.
type envelope struct {
	Format   int             `json:"format"`
	Checksum string          `json:"checksum"`
	Record   json.RawMessage `json:"record"`
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return digestPrefix + hex.EncodeToString(sum[:])
}

func (r *record) clone() *record {
	c := *r
	c.Subscribers = slices.Clone(r.Subscribers)
	return &c
}

func (r *record) find(consumer string) *subscriber {
	for i := range r.Subscribers {
		if r.Subscribers[i].Consumer == consumer {
			return &r.Subscribers[i]
		}
	}
	return nil
}

func (r *record) active() []string {
	names := make([]string, 0, len(r.Subscribers))
	for i := range r.Subscribers {
		if !r.Subscribers[i].Detached {
			names = append(names, r.Subscribers[i].Consumer)
		}
	}
	return names
}

func (r *record) expired(now time.Time) bool {
	return r.Result != nil && (r.Stripped || !now.Before(r.Expires) && r.released())
}

// released reports a completed attempt that no consumer still has to collect.
func (r *record) released() bool {
	return r.Result != nil && !slices.ContainsFunc(r.Subscribers, func(s subscriber) bool {
		return !s.Detached && !s.Collected
	})
}

// content lists everything the result keeps, its evidence text included.
func (r *record) content() []Artifact {
	if r.Result == nil {
		return nil
	}
	return append([]Artifact{r.Result.Text}, r.Result.Artifacts...)
}

func (r *record) live() Live {
	waiting := r.active()
	return Live{
		Attempt:   r.Attempt,
		Launch:    r.Launch,
		Consumers: waiting,
		Draining:  r.Closed,
		Stop:      r.Result == nil && len(waiting) == 0,
	}
}

// Open holds dir for this process and recovers what it records. Only its parent has to exist.
func Open(dir string, policy Policy, options Options) (*Store, error) {
	if policy == nil || options.Retain <= 0 || options.History <= 0 || options.MaxBytes <= 0 ||
		options.MaxAttempts <= 0 {
		return nil, fmt.Errorf("%w: supply a policy and every bound", ErrInvalid)
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	s := &Store{
		dir:       filepath.Clean(dir),
		policy:    policy,
		options:   options,
		attempts:  map[string]*record{},
		consumers: map[string]string{},
		damaged:   map[string]bool{},
		pins:      map[string]int{},
	}
	for _, name := range []string{"", attemptsDir, contentDir, incomingDir} {
		path := filepath.Join(s.dir, name)
		if err := os.Mkdir(path, private); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("reuse: create store: %w", err)
		}
		if err := os.Chmod(path, private); err != nil {
			return nil, fmt.Errorf("reuse: protect store: %w", err)
		}
	}
	lease, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, regular)
	if err != nil {
		return nil, fmt.Errorf("reuse: open lease: %w", err)
	}
	s.lease = lease
	if err = unix.Flock(int(lease.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = ErrBusy
		}
		return nil, errors.Join(fmt.Errorf("take lease: %w", err), lease.Close())
	}
	if err = s.recover(); err != nil {
		return nil, errors.Join(err, lease.Close())
	}
	return s, nil
}

// Close releases the directory. Later calls fail.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unusable = fmt.Errorf("reuse: %w", os.ErrClosed)
	if err := s.lease.Close(); err != nil {
		return fmt.Errorf("reuse: release lease: %w", err)
	}
	return nil
}

// Damaged lists the record files that could not be trusted when the store opened. Their physical IDs are refused.
func (s *Store) Damaged() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.damaged))
}

func (s *Store) recover() error {
	entries, err := os.ReadDir(filepath.Join(s.dir, attemptsDir))
	if err != nil {
		return fmt.Errorf("reuse: list attempts: %w", err)
	}
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(s.dir, attemptsDir, entry.Name()))
		if readErr != nil {
			return fmt.Errorf("reuse: read attempt: %w", readErr)
		}
		r := decode(data)
		if r == nil || recordName(r.Attempt) != entry.Name() || s.claimed(r) {
			s.damaged[entry.Name()] = true
			continue
		}
		s.index(r)
	}
	incoming := filepath.Join(s.dir, incomingDir)
	partial, err := os.ReadDir(incoming)
	if err != nil {
		return fmt.Errorf("reuse: list partial writes: %w", err)
	}
	for _, entry := range partial {
		if err = os.RemoveAll(filepath.Join(incoming, entry.Name())); err != nil {
			return fmt.Errorf("reuse: remove partial write: %w", err)
		}
	}
	return s.collect()
}

func (s *Store) claimed(r *record) bool {
	return slices.ContainsFunc(r.Subscribers, func(sub subscriber) bool { return s.consumers[sub.Consumer] != "" })
}

func (s *Store) index(r *record) {
	s.attempts[r.Attempt] = r
	s.sequence = max(s.sequence, r.Sequence)
	for i := range r.Subscribers {
		s.consumers[r.Subscribers[i].Consumer] = r.Attempt
	}
}

func recordName(attempt string) string {
	sum := sha256.Sum256([]byte(attempt))
	return hex.EncodeToString(sum[:]) + ".json"
}

// decode returns nil for anything but an intact record in the current format.
func decode(data []byte) *record {
	var e envelope
	if json.Unmarshal(data, &e) != nil || e.Format != recordFormat || e.Checksum != checksum(e.Record) {
		return nil
	}
	var r record
	if json.Unmarshal(e.Record, &r) != nil {
		return nil
	}
	return &r
}

// save replaces the attempt's file, then the index. An error other than ErrUncertain means nothing changed.
func (s *Store) save(r *record) error {
	body, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("%w: encode attempt: %w", ErrInvalid, err)
	}
	data, err := json.Marshal(envelope{Format: recordFormat, Checksum: checksum(body), Record: body})
	if err != nil {
		return fmt.Errorf("reuse: encode attempt: %w", err)
	}
	f, err := os.CreateTemp(filepath.Join(s.dir, incomingDir), "attempt-*")
	if err != nil {
		return fmt.Errorf("reuse: write attempt: %w", err)
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(s.dir, attemptsDir, recordName(r.Attempt)))
	}
	if err != nil {
		return fmt.Errorf("reuse: write attempt: %w", errors.Join(err, os.Remove(f.Name())))
	}
	if err = syncDir(filepath.Join(s.dir, attemptsDir)); err != nil {
		s.unusable = fmt.Errorf("%w: %w", ErrUncertain, err)
		return s.unusable
	}
	s.index(r)
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("sync directory: %w", err)
	}
	return nil
}

// usable reports why no call can proceed. The caller holds mu.
func (s *Store) usable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("reuse: %w", err)
	}
	return s.unusable
}

// subscription finds a consumer. The caller holds mu.
func (s *Store) subscription(ctx context.Context, consumer string) (*record, *subscriber, error) {
	if err := s.usable(ctx); err != nil {
		return nil, nil, err
	}
	r := s.attempts[s.consumers[consumer]]
	if r == nil {
		return nil, nil, fmt.Errorf("%w consumer", ErrUnknown)
	}
	sub := r.find(consumer)
	return r, sub, nil
}

// attempt finds an attempt. The caller holds mu.
func (s *Store) attempt(ctx context.Context, id string) (*record, error) {
	if err := s.usable(ctx); err != nil {
		return nil, err
	}
	r := s.attempts[id]
	if r == nil {
		return nil, fmt.Errorf("%w attempt", ErrUnknown)
	}
	return r, nil
}

// Available reports whether the in-memory index can still serve requests.
func (s *Store) Available() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unusable
}

// Subscribers returns one pending execution without enumerating the store.
func (s *Store) Subscribers(attempt string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.attempts[attempt]; s.unusable == nil && r != nil && r.Result == nil {
		return r.active()
	}
	return nil
}

// WaitingConsumers identifies consumers to wake after the physical receipt lands.
// Completion can precede that receipt, so include settled results.
func (s *Store) WaitingConsumers(attempt string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var waiting []string
	if r := s.attempts[attempt]; r != nil {
		for _, sub := range r.Subscribers {
			if !sub.Detached && !sub.Collected {
				waiting = append(waiting, sub.Consumer)
			}
		}
	}
	return waiting
}

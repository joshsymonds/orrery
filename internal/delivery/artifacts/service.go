package artifacts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
)

// Config supplies what a Service works with.
type Config struct {
	Ledger   Ledger
	Commands Commands
	// Source is trusted storage. It may be nil where every artifact is built.
	Source Source
	// Holdings keeps the verified content on the controller. Preserve it across upgrades.
	Holdings *Directory
	// Staging is an existing private directory, on the host that builds, where a build leaves its output.
	Staging string
	// Clock is the wall clock when nil.
	Clock clock.Clock
	// Turns is shared by every Service that uses the same Holdings. It is private to this one when nil.
	Turns *Turns
}

// Turns lets one Service at a time work on one key, so one request retrieves and the others find the content held.
// The zero value is ready to use.
type Turns struct {
	mu   sync.Mutex
	keys map[string]chan struct{}
}

// Service coordinates artifacts.
type Service struct{ Config }

// New returns a Service. It holds no state that a restart would lose.
func New(c Config) (*Service, error) {
	if c.Ledger == nil || c.Commands == nil || c.Holdings == nil {
		return nil, errors.New("artifacts: supply a ledger, a command service and holdings")
	}
	if err := existing(c.Staging); err != nil {
		return nil, err
	}
	if c.Clock == nil {
		c.Clock = clock.System{}
	}
	if c.Turns == nil {
		c.Turns = new(Turns)
	}
	return &Service{c}, nil
}

// Request records that a consumer wants the artifact of one Input, and joins whatever is already known or under way
// for it. It has no effect but the record. Call Advance next. A request never repeats a failed or uncertain build.
// One that brings an accepted artifact replaces such a build by a retrieval.
func (s *Service) Request(ctx context.Context, r Request) (Record, error) {
	if err := r.validate(); err != nil {
		return Record{}, err
	}
	key, err := r.Input.Key()
	if err != nil {
		return Record{}, err
	}
	return s.update(ctx, key, func(rec *Record) error {
		if rec.Phase == "" {
			*rec = Record{
				Key: key, Input: r.Input, Repository: r.Repository, TimeoutMillis: r.Timeout.Milliseconds(),
			}
			if r.Artifact == nil {
				s.decide(rec)
			}
		}
		if r.Artifact != nil {
			if conflict := rec.expect(r.Artifact); conflict != nil {
				return conflict
			}
		}
		return rec.join(Consumer{ID: r.Consumer, Acceptance: r.Acceptance})
	})
}

// expect sets the accepted artifact a Record is to obtain. One Input has one accepted artifact.
func (r *Record) expect(a *Artifact) error {
	if r.Artifact != nil && r.Artifact.Blob != a.Blob {
		return fmt.Errorf("%w: this input already has %s, not %s", ErrMismatch, r.Artifact.Digest, a.Digest)
	}
	switch r.Phase {
	case Ready, Retrieving:
		return nil
	case Building:
		if r.Artifact != nil {
			return nil
		}
		return fmt.Errorf("%w: a build of this input is under way; ask again when it has ended", ErrNotReady)
	default:
		r.Phase, r.Reason, r.Artifact = Retrieving, "", a
		return nil
	}
}

func (r *Record) join(c Consumer) error {
	n := slices.IndexFunc(r.Consumers, func(known Consumer) bool { return known.ID == c.ID })
	if n < 0 {
		r.Consumers = append(r.Consumers, c)
		return nil
	}
	if known := r.Consumers[n].Acceptance; known.Candidate != c.Acceptance.Candidate {
		return fmt.Errorf("%w: consumer %s already relies on Candidate %s", ErrMismatch, c.ID, known.Candidate)
	}
	return nil
}

// Advance performs what the Record owes and returns the Record as it then stands. It never waits for a build. Call it
// after Request, when the command service reports a change, and for every outstanding Record after a restart. An error
// means that calling again is safe and still needed. A settled failure is a phase and not an error. On a settled Record
// it only removes build output that a crash left in staging.
func (s *Service) Advance(ctx context.Context, key string) (Record, error) {
	release, err := s.turn(ctx, key)
	if err != nil {
		return Record{}, err
	}
	defer release()
	rec, err := s.read(ctx, key)
	if err != nil {
		return rec, err
	}
	switch rec.Phase {
	case Retrieving:
		return s.retrieve(ctx, rec)
	case Building:
		return s.build(ctx, rec)
	default:
		return rec, s.clear(rec)
	}
}

// Retry permits one new build after the one named by build failed or stayed uncertain. The caller has decided that the
// earlier one is over and that its effects do not matter. build is empty when none ran. A second retry of the same
// build is ErrStale, so a repeated decision starts nothing.
func (s *Service) Retry(ctx context.Context, key, build string) (Record, error) {
	return s.change(ctx, key, func(rec *Record) error {
		last := ""
		if n := len(rec.Builds); n > 0 {
			last = rec.Builds[n-1].ID
		}
		if last != build || rec.Phase != Failed && rec.Phase != Uncertain {
			return fmt.Errorf("%w: the record is %s after build %q", ErrStale, rec.Phase, last)
		}
		s.decide(rec)
		return nil
	})
}

// Distribute makes each named destination hold the ready artifact, whose digest the caller decided to publish, and
// records what each one holds. Destinations proceed independently and the error names each that is not verified. A
// destination that already holds the content is sent nothing. A lost reply is settled by reading the content back.
func (s *Service) Distribute(
	ctx context.Context, key, digest string, targets map[string]Destination,
) (Record, error) {
	release, err := s.turn(ctx, key)
	if err != nil {
		return Record{}, err
	}
	defer release()
	rec, err := s.ready(ctx, key, digest)
	if err != nil {
		return rec, err
	}
	blob := rec.Artifact.Blob
	if failure := s.hold(ctx, key, blob); failure != nil {
		return rec, failure
	}
	var wg sync.WaitGroup
	failures := make(chan error, len(targets))
	for name, target := range targets {
		wg.Go(func() {
			if sendErr := s.send(ctx, key, name, blob, target); sendErr != nil {
				failures <- fmt.Errorf("destination %s: %w", name, sendErr)
			}
		})
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		err = errors.Join(err, failure)
	}
	rec, readErr := s.read(ctx, key)
	return rec, errors.Join(err, readErr)
}

// Open returns the ready artifact for a publisher, at its start. The content was verified through this same open file.
// The caller closes it.
func (s *Service) Open(ctx context.Context, key, digest string) (*os.File, error) {
	release, err := s.turn(ctx, key)
	if err != nil {
		return nil, err
	}
	defer release()
	rec, err := s.ready(ctx, key, digest)
	if err != nil {
		return nil, err
	}
	if failure := s.hold(ctx, key, rec.Artifact.Blob); failure != nil {
		return nil, failure
	}
	return s.Holdings.verified(ctx, rec.Artifact.Blob)
}

func (s *Service) ready(ctx context.Context, key, digest string) (Record, error) {
	rec, err := s.read(ctx, key)
	if err != nil {
		return rec, err
	}
	if rec.Phase != Ready {
		return rec, fmt.Errorf("%w: the record is %s", ErrNotReady, rec.Phase)
	}
	if rec.Artifact.Digest != digest {
		return rec, fmt.Errorf("%w: the artifact is %s, not %s", ErrStale, rec.Artifact.Digest, digest)
	}
	return rec, nil
}

// retrieve obtains the accepted bytes. When storage has none and nothing was built yet, one build can still supply
// them, and settle refuses any other bytes it makes.
func (s *Service) retrieve(ctx context.Context, rec Record) (Record, error) {
	err := s.hold(ctx, rec.Key, rec.Artifact.Blob)
	missing := errors.Is(err, ErrMissing)
	if err != nil && !missing && !errors.Is(err, ErrMismatch) {
		return rec, err
	}
	return s.change(ctx, rec.Key, func(now *Record) error {
		switch {
		case now.Phase != Retrieving:
		case err == nil:
			now.Phase, now.Reason = Ready, ""
		case missing && len(now.Builds) == 0:
			s.decide(now)
		default:
			now.Phase, now.Reason = Failed, "accepted artifact: "+err.Error()
		}
		return nil
	})
}

// hold leaves verified content in the holdings. It retrieves only what is not already there.
func (s *Service) hold(ctx context.Context, key string, blob Blob) error {
	err := s.Holdings.Verify(ctx, blob)
	if err == nil || !errors.Is(err, ErrMissing) && !errors.Is(err, ErrMismatch) {
		return err
	}
	if s.Source == nil {
		return fmt.Errorf("%w: %s, and there is no trusted storage", ErrMissing, blob.Digest)
	}
	if _, err = s.change(ctx, key, func(rec *Record) error { rec.Fetches++; return nil }); err != nil {
		return err
	}
	content, err := s.Source.Open(ctx, blob.Digest)
	if err != nil {
		return fmt.Errorf("artifacts: retrieve %s: %w", blob.Digest, err)
	}
	return errors.Join(s.Holdings.Receive(ctx, blob, content), closed(content))
}

// send makes one destination hold blob and records what it holds.
func (s *Service) send(ctx context.Context, key, name string, blob Blob, target Destination) error {
	err := target.Verify(ctx, blob)
	if errors.Is(err, ErrMissing) || errors.Is(err, ErrMismatch) {
		if _, err = s.transfer(ctx, key, name, blob, func(t *Transfer) { t.Sends++ }); err != nil {
			return err
		}
		var content *os.File
		if content, err = s.Holdings.open(blob.Digest); err != nil {
			return err
		}
		sent := &counter{from: content}
		sendErr := errors.Join(target.Receive(ctx, blob, sent), closed(content))
		// The reply decides nothing. A receive can report a failure after it took effect, or miss one.
		if err = target.Verify(ctx, blob); err != nil {
			err = errors.Join(err, sendErr)
		}
		return s.checked(ctx, key, name, blob, sent.size, err)
	}
	return s.checked(ctx, key, name, blob, 0, err)
}

// checked records the last look at a destination and returns what was found.
func (s *Service) checked(ctx context.Context, key, name string, blob Blob, sent int64, found error) error {
	_, err := s.transfer(ctx, key, name, blob, func(t *Transfer) {
		t.Sent += sent
		t.Verified, t.Checked, t.Reason = found == nil, s.Clock.Now().UnixMilli(), ""
		if found != nil {
			t.Reason = found.Error()
		}
	})
	return errors.Join(found, err)
}

func (s *Service) transfer(
	ctx context.Context, key, name string, blob Blob, edit func(*Transfer),
) (Record, error) {
	return s.change(ctx, key, func(rec *Record) error {
		n := slices.IndexFunc(rec.Transfers, func(t Transfer) bool { return t.Destination == name })
		if n < 0 {
			n = len(rec.Transfers)
			rec.Transfers = append(rec.Transfers, Transfer{Destination: name, Blob: blob})
		}
		edit(&rec.Transfers[n])
		return nil
	})
}

// change edits a Record that must exist.
func (s *Service) change(ctx context.Context, key string, edit func(*Record) error) (Record, error) {
	return s.update(ctx, key, func(rec *Record) error {
		if rec.Phase == "" {
			return fmt.Errorf("%w: nothing was requested under %q", ErrStale, key)
		}
		return edit(rec)
	})
}

func (s *Service) read(ctx context.Context, key string) (Record, error) {
	return s.change(ctx, key, func(*Record) error { return nil })
}

func (s *Service) update(ctx context.Context, key string, edit func(*Record) error) (Record, error) {
	var out Record
	err := s.Ledger.Update(ctx, key, func(rec *Record) error {
		if err := edit(rec); err != nil {
			return err
		}
		out = *rec
		return nil
	})
	if err != nil {
		return Record{}, fmt.Errorf("artifacts: record: %w", err)
	}
	return out, nil
}

// turn waits for other work on key to end, and returns the release.
func (s *Service) turn(ctx context.Context, key string) (func(), error) {
	t := s.Turns
	t.mu.Lock()
	gate := t.keys[key]
	if gate == nil {
		if t.keys == nil {
			t.keys = map[string]chan struct{}{}
		}
		gate = make(chan struct{}, 1)
		t.keys[key] = gate
	}
	t.mu.Unlock()
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("artifacts: wait for %s: %w", key, context.Cause(ctx))
	}
}

func (s *Service) now() time.Time { return s.Clock.Now() }

// counter counts the bytes a destination really read.
type counter struct {
	from io.Reader
	size int64
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.from.Read(p)
	c.size += int64(n)
	return n, err //nolint:wrapcheck // io.EOF must stay as it is
}

package reuse

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	// maxSubscribers bounds one record, which is rewritten for each subscriber. The next claim launches again.
	maxSubscribers = 4096
	noMatch        = "no equivalent execution this principal can use is live or recent enough"
	damagedMatch   = "the equivalent result failed verification"
)

// claim is one request on its way to a decision.
type claim struct {
	*Request

	fingerprint string
	grant       Grant
	key         string
	// reason is why a launch is needed.
	reason string
	// checked is the candidate that was authorized and verified, and rejected those that were not.
	checked  *record
	rejected map[string]bool
}

// Claim serves a consumer with a completed result, a live attempt or a new one, and records which. Exactly one of any
// number of concurrent equivalent claims launches. A repeated claim returns the recorded decision.
func (s *Store) Claim(ctx context.Context, r Request) (Decision, error) {
	if err := checkRequest(&r); err != nil {
		return Decision{}, err
	}
	c := &claim{Request: &r, fingerprint: fingerprint(&r), reason: ineligible(&r), rejected: map[string]bool{}}
	// A recorded decision outlives the policy that allowed it.
	d, err := s.recorded(ctx, c)
	if err != nil || d.Attempt != "" {
		return d, err
	}
	if c.reason == "" {
		c.grant, err = s.policy.Approve(ctx, r)
		if err != nil {
			return Decision{}, fmt.Errorf("reuse: approve sharing: %w", err)
		}
		c.reason = c.grant.refusal()
	}
	if c.reason == "" {
		c.key, c.reason = equivalence(c.grant.Boundary, c.grant.Version, &r.Inputs), noMatch
	}
	for {
		var candidate *record
		candidate, d, err = s.decide(ctx, c)
		if err != nil || candidate == nil {
			return d, err
		}
		// The candidate is checked without mu, since that asks the policy and reads files. decide then looks again.
		if failure := s.check(ctx, c, candidate); failure != nil {
			return Decision{}, failure
		}
	}
}

func (s *Store) recorded(ctx context.Context, c *claim) (Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replay(ctx, c)
}

// replay returns the zero Decision for a consumer without one. The caller holds mu.
func (s *Store) replay(ctx context.Context, c *claim) (Decision, error) {
	r, sub, err := s.subscription(ctx, c.Consumer)
	switch {
	case errors.Is(err, ErrUnknown):
		return Decision{}, nil
	case err != nil:
		return Decision{}, err
	case sub.Fingerprint != c.fingerprint:
		return Decision{}, fmt.Errorf("%w: consumer", ErrConflict)
	case sub.Detached:
		return Decision{}, fmt.Errorf("%w consumer", ErrDetached)
	}
	return Decision{
		Kind: sub.Kind, Attempt: r.Attempt, Launch: r.Launch, Key: r.Key, Reason: sub.Reason, Replayed: true,
	}, nil
}

// decide records a decision, or returns a candidate that has to be checked first.
func (s *Store) decide(ctx context.Context, c *claim) (*record, Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.replay(ctx, c)
	if err != nil || d.Attempt != "" {
		return nil, d, err
	}
	now := s.options.Now()
	match := s.match(c, now)
	if match == nil {
		d, err = s.launch(c, now)
		return nil, d, err
	}
	// Who may read an attempt and what its result contains are fixed, but one that has completed since has new content.
	if c.checked == nil || c.checked.Attempt != match.Attempt || (c.checked.Result == nil) != (match.Result == nil) {
		return match, Decision{}, nil
	}
	next := match.clone()
	kind := Join
	if match.Result != nil {
		kind = Hit
		next.Expires = later(next.Expires, now.Add(s.options.Retain))
	}
	next.Subscribers = append(next.Subscribers, c.subscriber(kind, "", now))
	if failure := s.save(next); failure != nil {
		return nil, Decision{}, failure
	}
	return nil, Decision{Kind: kind, Attempt: next.Attempt, Launch: next.Launch, Key: next.Key}, nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (c *claim) subscriber(kind Kind, reason string, now time.Time) subscriber {
	return subscriber{Consumer: c.Consumer, Fingerprint: c.fingerprint, Kind: kind, Reason: reason, Claimed: now}
}

// match picks the newest usable result, else the oldest attempt open to joins.
func (s *Store) match(c *claim, now time.Time) *record {
	if c.key == "" {
		return nil
	}
	var best *record
	for _, r := range s.attempts {
		if r.Key != c.key || r.Closed || c.rejected[r.Attempt] ||
			len(r.Subscribers) >= maxSubscribers || r.Result != nil && !c.accepts(r, now) {
			continue
		}
		if best == nil || prefer(r, best) {
			best = r
		}
	}
	return best
}

func prefer(a, b *record) bool {
	switch {
	case a.Result == nil && b.Result == nil:
		return a.Sequence < b.Sequence
	case a.Result == nil || b.Result == nil:
		return a.Result != nil
	default:
		return a.Result.Finished.After(b.Result.Finished)
	}
}

func (c *claim) accepts(r *record, now time.Time) bool {
	limit := c.grant.MaxAge
	if c.MaxAge > 0 {
		limit = min(limit, c.MaxAge)
	}
	// A negative age means a clock moved, so the real age is unknown.
	age := now.Sub(r.Result.Finished)
	return r.Result.Withheld == "" && !r.expired(now) && limit > 0 && age >= 0 && age <= limit
}

// check records whether the claimant may read the candidate and its content is intact.
func (s *Store) check(ctx context.Context, c *claim, r *record) error {
	err := s.authorize(ctx, r, c.Consumer, c.Principal)
	if err == nil {
		err = s.verify(ctx, r)
		if errors.Is(err, ErrDamaged) {
			c.reason = damagedMatch
		}
	}
	switch {
	case err == nil:
		c.checked = r
		return nil
	case errors.Is(err, ErrDenied), errors.Is(err, ErrDamaged):
		c.rejected[r.Attempt] = true
		return nil
	default:
		return err
	}
}

func (s *Store) authorize(ctx context.Context, r *record, consumer, principal string) error {
	err := s.policy.Authorize(ctx, Access{
		Principal: principal, Consumer: consumer, Attempt: r.Attempt, Origin: r.Origin, Boundary: r.Boundary,
	})
	if err != nil {
		return fmt.Errorf("reuse: authorize read: %w", err)
	}
	return nil
}

func (s *Store) launch(c *claim, now time.Time) (Decision, error) {
	if s.attempts[c.Attempt] != nil {
		return Decision{}, fmt.Errorf("%w: attempt", ErrConflict)
	}
	if s.damaged[recordName(c.Attempt)] {
		return Decision{}, fmt.Errorf("%w: attempt may already have run", ErrDamaged)
	}
	if err := s.admit(now); err != nil {
		return Decision{}, err
	}
	r := &record{
		Attempt:     c.Attempt,
		Sequence:    s.sequence + 1,
		Origin:      c.Principal,
		Class:       c.Class,
		Launch:      1,
		OutputBytes: c.Inputs.Limits.OutputBytes,
		Subscribers: []subscriber{c.subscriber(Run, c.reason, now)},
	}
	if c.key != "" {
		r.Key, r.Boundary, r.Version = c.key, c.grant.Boundary, c.grant.Version
	}
	for _, o := range sortedOutputs(c.Inputs.Outputs) {
		r.Outputs = append(r.Outputs, output(o))
	}
	if err := s.save(r); err != nil {
		return Decision{}, err
	}
	return Decision{Kind: Run, Attempt: r.Attempt, Launch: r.Launch, Key: r.Key, Reason: c.reason}, nil
}

// Detach ends one consumer's interest. When nobody else waits it closes the attempt to joins in the same write and
// returns Stop, again on each repeat, until the attempt completes.
func (s *Store) Detach(ctx context.Context, consumer string) (Live, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, sub, err := s.subscription(ctx, consumer)
	if err != nil {
		return Live{}, err
	}
	if sub.Detached {
		return r.live(), nil
	}
	next := r.clone()
	next.find(consumer).Detached = true
	if next.Result == nil && len(next.active()) == 0 {
		next.Closed = true
	}
	if failure := s.save(next); failure != nil {
		return Live{}, failure
	}
	return next.live(), nil
}

// Drain keeps an attempt's subscribers and admits no more. Its result, present or future, is not offered to anyone else.
func (s *Store) Drain(ctx context.Context, attempt string) (Live, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.attempt(ctx, attempt)
	if err != nil {
		return Live{}, err
	}
	if !r.Closed {
		r = r.clone()
		r.Closed = true
		if failure := s.save(r); failure != nil {
			return Live{}, failure
		}
	}
	return r.live(), nil
}

// Relaunch replaces launch, which the caller has established is over, and returns the next fence. Set started unless
// that launch is known never to have begun. Only deterministic work may start twice. Repeating the call adds no launch.
func (s *Store) Relaunch(ctx context.Context, attempt string, launch int, started bool) (Live, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.attempt(ctx, attempt)
	switch {
	case err != nil:
		return Live{}, err
	case r.Result != nil:
		return Live{}, fmt.Errorf("%w: attempt completed", ErrStale)
	case len(r.active()) == 0:
		return Live{}, fmt.Errorf("%w: no consumer is waiting", ErrDetached)
	case launch > 0 && launch == r.Launch-1:
		return r.live(), nil
	case launch != r.Launch:
		return Live{}, fmt.Errorf("%w: launch %d is current", ErrStale, r.Launch)
	case started && r.Class != Deterministic:
		return Live{}, fmt.Errorf("%w: its effects may already have happened", ErrInvalid)
	}
	next := r.clone()
	next.Launch++
	if failure := s.save(next); failure != nil {
		return Live{}, failure
	}
	return next.live(), nil
}

// Live lists the attempts that have not completed, in the order they launched.
func (s *Store) Live() ([]Live, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unusable != nil {
		return nil, s.unusable
	}
	var pending []*record
	for _, r := range s.attempts {
		if r.Result == nil {
			pending = append(pending, r)
		}
	}
	slices.SortFunc(pending, func(a, b *record) int { return cmp.Compare(a.Sequence, b.Sequence) })
	list := make([]Live, 0, len(pending))
	for _, r := range pending {
		list = append(list, r.live())
	}
	return list, nil
}

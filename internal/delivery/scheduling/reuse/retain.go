package reuse

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Swept reports one pass of retention.
type Swept struct {
	// Expired counts attempts whose content went, and Forgotten those whose history did.
	Expired, Forgotten int
	// Bytes is the content still kept.
	Bytes int64
	// Next is when another pass will have something to do. It is zero if only delivery can unblock cleanup.
	Next time.Time
}

// Acknowledge records that a consumer's receipt is durable elsewhere, releasing its hold on the content.
func (s *Store) Acknowledge(ctx context.Context, consumer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, sub, err := s.subscription(ctx, consumer)
	switch {
	case err != nil:
		return err
	case r.Result == nil:
		return fmt.Errorf("%w attempt", ErrPending)
	case sub.Collected:
		return nil
	}
	next := r.clone()
	next.find(consumer).Collected = true
	return s.save(next)
}

// Sweep removes content and history that are past their time. It never touches a live attempt.
func (s *Store) Sweep(ctx context.Context) (Swept, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(ctx); err != nil {
		return Swept{}, err
	}
	now := s.options.Now()
	var swept Swept
	for _, r := range s.completed() {
		if !now.Before(r.Expires) && !r.released() {
			continue
		}
		if r.expired(now) && !r.Stripped {
			if err := s.strip(r, r.Expires); err != nil {
				return swept, err
			}
			swept.Expired++
			r = s.attempts[r.Attempt]
		}
		due := r.Expires
		if r.Stripped {
			due = r.Expires.Add(s.options.History)
			if !now.Before(due) {
				if err := s.forget(r); err != nil {
					return swept, err
				}
				swept.Forgotten++
				continue
			}
		}
		swept.schedule(due)
	}
	err := s.collect()
	swept.Bytes = s.kept
	return swept, err
}

func (s *Swept) schedule(due time.Time) {
	if s.Next.IsZero() || due.Before(s.Next) {
		s.Next = due
	}
}

// completed lists completed attempts by when their content expires.
func (s *Store) completed() []*record {
	var list []*record
	for _, r := range s.attempts {
		if r.Result != nil {
			list = append(list, r)
		}
	}
	slices.SortFunc(list, func(a, b *record) int { return a.Expires.Compare(b.Expires) })
	return list
}

func (s *Store) strip(r *record, at time.Time) error {
	next := r.clone()
	next.Stripped, next.Expires = true, at
	return s.save(next)
}

func (s *Store) forget(r *record) error {
	err := os.Remove(filepath.Join(s.dir, attemptsDir, recordName(r.Attempt)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reuse: forget attempt: %w", err)
	}
	delete(s.attempts, r.Attempt)
	for i := range r.Subscribers {
		delete(s.consumers, r.Subscribers[i].Consumer)
	}
	return nil
}

// usage counts how many kept results refer to each digest, and sums the distinct content.
type usage struct {
	references map[string]int
	bytes      int64
}

func (u *usage) add(r *record) {
	for _, a := range r.content() {
		if u.references[a.Digest]++; u.references[a.Digest] == 1 {
			u.bytes += a.Size
		}
	}
}

func (u *usage) remove(r *record) {
	for _, a := range r.content() {
		if u.references[a.Digest]--; u.references[a.Digest] == 0 {
			u.bytes -= a.Size
		}
	}
}

func (s *Store) used(now time.Time) *usage {
	u := &usage{references: map[string]int{}}
	for _, r := range s.attempts {
		if !r.expired(now) {
			u.add(r)
		}
	}
	return u
}

// room expires collected results, oldest first, until next fits. It expires nothing if that would not be enough.
func (s *Store) room(next *record, now time.Time, size int64) error {
	// A smaller target after recovery must not strand a terminal receipt with no content.
	if size == 0 || size <= s.options.MaxBytes-s.kept {
		s.kept += size
		return nil
	}
	u := s.used(now)
	u.add(next)
	var going []*record
	for _, r := range s.completed() {
		if u.bytes <= s.options.MaxBytes {
			break
		}
		if r.released() && !r.expired(now) {
			u.remove(r)
			going = append(going, r)
		}
	}
	if u.bytes > s.options.MaxBytes {
		return fmt.Errorf("%w: %d bytes of content", ErrCapacity, s.options.MaxBytes)
	}
	for _, r := range going {
		if err := s.strip(r, now); err != nil {
			return err
		}
	}
	if err := s.collect(); err != nil {
		return err
	}
	s.kept = u.bytes
	return nil
}

// admit forgets expired history, oldest first, until one more attempt fits.
func (s *Store) admit(now time.Time) error {
	if len(s.attempts) < s.options.MaxAttempts {
		return nil
	}
	for _, r := range s.completed() {
		if len(s.attempts) < s.options.MaxAttempts {
			break
		}
		if r.expired(now) {
			if err := s.forget(r); err != nil {
				return err
			}
		}
	}
	if len(s.attempts) >= s.options.MaxAttempts {
		return fmt.Errorf("%w: %d attempts", ErrCapacity, s.options.MaxAttempts)
	}
	return nil
}

// collect removes content that no attempt keeps and nobody is reading.
func (s *Store) collect() error {
	u := s.used(s.options.Now())
	entries, err := os.ReadDir(filepath.Join(s.dir, contentDir))
	if err != nil {
		return fmt.Errorf("reuse: list content: %w", err)
	}
	for _, entry := range entries {
		digest := digestPrefix + entry.Name()
		if u.references[digest] == 0 && s.pins[digest] == 0 {
			if err = os.RemoveAll(filepath.Join(s.dir, contentDir, entry.Name())); err != nil {
				return fmt.Errorf("reuse: remove content: %w", err)
			}
		}
	}
	s.kept = u.bytes
	return nil
}

// Uncollected lists consumers still pinning completed results for delivery.
func (s *Store) Uncollected() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pending []string
	for _, r := range s.attempts {
		if r.Result == nil {
			continue
		}
		for _, sub := range r.Subscribers {
			if !sub.Detached && !sub.Collected {
				pending = append(pending, sub.Consumer)
			}
		}
	}
	slices.Sort(pending)
	return pending
}

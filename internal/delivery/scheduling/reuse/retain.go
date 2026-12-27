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
	// Next is when another pass will have something to do. It is zero when nothing is kept.
	Next time.Time
}

// Acknowledge records that a consumer's receipt is durable elsewhere, so its content may go early if space is short.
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
		if swept.Next.IsZero() || due.Before(swept.Next) {
			swept.Next = due
		}
	}
	swept.Bytes = s.used(now).bytes
	return swept, s.collect()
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
func (s *Store) room(next *record, now time.Time) error {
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
	return s.collect()
}

// admit forgets expired history, oldest first, until one more attempt fits.
func (s *Store) admit(now time.Time) error {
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
	kept := map[string]bool{}
	now := s.options.Now()
	for _, r := range s.attempts {
		if !r.expired(now) {
			for _, a := range r.content() {
				kept[contentName(a.Digest)] = true
			}
		}
	}
	for digest := range s.pins {
		kept[contentName(digest)] = true
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, contentDir))
	if err != nil {
		return fmt.Errorf("reuse: list content: %w", err)
	}
	for _, entry := range entries {
		if !kept[entry.Name()] {
			if err = os.RemoveAll(filepath.Join(s.dir, contentDir, entry.Name())); err != nil {
				return fmt.Errorf("reuse: remove content: %w", err)
			}
		}
	}
	return nil
}

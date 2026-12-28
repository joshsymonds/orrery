package reuse

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// StagingPrefix identifies unpublished materializations for crash cleanup.
const StagingPrefix = ".reuse-"

// Receipt returns what a consumer was given, with its original evidence. It asks the policy about this reader before
// saying anything, and again after reading the content.
func (s *Store) Receipt(ctx context.Context, reader Reader) (Receipt, error) {
	return s.deliver(ctx, reader, func(*record, Receipt) error { return nil })
}

// Materialize also writes the artifacts to dir, an absolute path that must not exist in a directory that does. Nothing
// is left there on an error.
func (s *Store) Materialize(ctx context.Context, reader Reader, dir string) (Receipt, error) {
	if !filepath.IsAbs(dir) {
		return Receipt{}, fmt.Errorf("%w: destination is not absolute", ErrInvalid)
	}
	dir = filepath.Clean(dir)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return Receipt{}, fmt.Errorf("reuse: destination: %w", errors.Join(err, os.ErrExist))
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), StagingPrefix+"*")
	if err != nil {
		return Receipt{}, fmt.Errorf("reuse: prepare destination: %w", err)
	}
	receipt, err := s.deliver(ctx, reader, func(r *record, receipt Receipt) error {
		if receipt.Expired {
			return fmt.Errorf("%w content", ErrExpired)
		}
		return s.write(ctx, staging, r.Result.Artifacts)
	})
	if err == nil {
		// Renaming over anything but an empty directory fails.
		err = os.Rename(staging, dir)
	}
	if err != nil {
		return Receipt{}, errors.Join(fmt.Errorf("materialize: %w", err), os.RemoveAll(staging))
	}
	return receipt, nil
}

// deliver reads a receipt and calls use between the two authorizations, with the content pinned.
func (s *Store) deliver(ctx context.Context, reader Reader, use func(*record, Receipt) error) (Receipt, error) {
	r, receipt, release, err := s.read(ctx, reader.Consumer)
	if r == nil {
		return Receipt{}, err
	}
	defer release()
	if denied := s.authorize(ctx, r, reader.Consumer, reader.Principal); denied != nil {
		return Receipt{}, denied
	}
	if err != nil {
		return Receipt{}, err
	}
	if !receipt.Expired {
		var text bytes.Buffer
		if failure := s.copyContent(ctx, &text, r.Result.Text); failure != nil {
			return Receipt{}, failure
		}
		receipt.Evidence.Text = text.String()
	}
	if failure := use(r, receipt); failure != nil {
		return Receipt{}, failure
	}
	if failure := s.authorize(ctx, r, reader.Consumer, reader.Principal); failure != nil {
		return Receipt{}, failure
	}
	return receipt, nil
}

// read returns the record with any refusal, so that only an authorized reader learns of either.
func (s *Store) read(ctx context.Context, consumer string) (*record, Receipt, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, sub, err := s.subscription(ctx, consumer)
	switch {
	case err != nil:
		return nil, Receipt{}, nil, err
	case sub.Detached:
		return r, Receipt{}, func() {}, fmt.Errorf("%w consumer", ErrDetached)
	case r.Result == nil:
		return r, Receipt{}, func() {}, fmt.Errorf("%w attempt", ErrPending)
	}
	receipt := Receipt{
		Consumer:  consumer,
		Kind:      sub.Kind,
		Attempt:   r.Attempt,
		Launch:    r.Launch,
		Key:       r.Key,
		Outcome:   r.Result.Outcome,
		Withheld:  r.Result.Withheld,
		Evidence:  r.Result.Evidence,
		Artifacts: slices.Clone(r.Result.Artifacts),
		Claimed:   sub.Claimed,
		Recorded:  r.Result.Recorded,
		Expired:   r.expired(s.options.Now()),
	}
	receipt.Evidence.Text = ""
	if r.Closed && receipt.Withheld == "" {
		receipt.Withheld = "its attempt was closed to new consumers"
	}
	return r, receipt, s.pin(r), nil
}

// pin keeps an attempt's content on disk until the returned function runs. The caller holds mu.
func (s *Store) pin(r *record) func() {
	for _, a := range r.content() {
		s.pins[a.Digest]++
	}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, a := range r.content() {
			if s.pins[a.Digest]--; s.pins[a.Digest] == 0 {
				delete(s.pins, a.Digest)
			}
		}
	}
}

// verify reads all of a completed attempt's content.
func (s *Store) verify(ctx context.Context, r *record) error {
	s.mu.Lock()
	release := s.pin(r)
	s.mu.Unlock()
	defer release()
	for _, a := range r.content() {
		if err := s.copyContent(ctx, io.Discard, a); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) copyContent(ctx context.Context, to io.Writer, a Artifact) error {
	f, err := os.OpenFile(s.contentPath(a.Digest), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ELOOP) {
		return fmt.Errorf("%w: content is missing", ErrDamaged)
	}
	if err != nil {
		return fmt.Errorf("reuse: open content: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("reuse: inspect content: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: content is not a file", ErrDamaged)
	}
	return copyVerified(ctx, to, f, a)
}

func (s *Store) write(ctx context.Context, dir string, artifacts []Artifact) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open destination: %w", err)
	}
	for _, a := range artifacts {
		if err = s.writeOne(ctx, root, a); err != nil {
			break
		}
	}
	return errors.Join(err, root.Close())
}

func (s *Store) writeOne(ctx context.Context, root *os.Root, a Artifact) error {
	name := filepath.FromSlash(a.Path)
	if err := root.MkdirAll(filepath.Dir(name), private); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}
	mode := os.FileMode(regular)
	if a.Executable {
		mode = private
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("create artifact: %w", err)
	}
	return errors.Join(s.copyContent(ctx, f, a), f.Sync(), f.Close())
}

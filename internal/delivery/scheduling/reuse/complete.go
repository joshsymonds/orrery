package reuse

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const resultFormat = "orrery-reuse-result/1"

// Complete verifies and records how the current launch ended, and returns the outcome its consumers will see. That
// differs from the reported one when a required output is missing or the work ran with other inputs than were claimed.
// Repeating the same result is harmless. On an error the attempt is still live.
func (s *Store) Complete(ctx context.Context, r Result) (Outcome, error) {
	r.Evidence = r.Evidence.normal()
	r.Artifacts = slices.SortedFunc(
		slices.Values(r.Artifacts),
		func(a, b Upload) int { return cmp.Compare(a.Path, b.Path) },
	)
	if err := checkResult(&r); err != nil {
		return "", err
	}
	id := r.fingerprint()
	current, outcome, err := s.completing(ctx, &r, id)
	if err != nil || outcome != "" {
		return outcome, err
	}
	if failure := current.admits(&r); failure != nil {
		return "", failure
	}
	result := current.settle(&r, id)
	size, ok := result.space(s.options.MaxBytes)
	if !ok {
		return "", fmt.Errorf("%w: result exceeds %d bytes", ErrCapacity, s.options.MaxBytes)
	}
	staging, err := os.MkdirTemp(filepath.Join(s.dir, incomingDir), "result-*")
	if err != nil {
		return "", fmt.Errorf("reuse: receive result: %w", err)
	}
	defer os.RemoveAll(staging) //nolint:errcheck // the next Open removes what this leaves
	if failure := receive(ctx, staging, &r, result); failure != nil {
		return "", failure
	}
	return s.commit(ctx, &r, result, staging, size)
}

func (e Evidence) normal() Evidence {
	for _, text := range []*string{&e.Observation, &e.Execution, &e.Host, &e.Limitation} {
		*text = strings.ToValidUTF8(*text, "\uFFFD")
	}
	e.Started, e.Ended = e.Started.Round(0).UTC(), e.Ended.Round(0).UTC()
	return e
}

func checkResult(r *Result) error {
	if !slices.Contains([]Outcome{Passed, Failed, Stopped, Uncertain}, r.Outcome) {
		return fmt.Errorf("%w: outcome %q", ErrInvalid, r.Outcome)
	}
	if r.Outcome == Passed && r.Evidence.ExitCode != 0 {
		return fmt.Errorf("%w: passed with exit code %d", ErrInvalid, r.Evidence.ExitCode)
	}
	for i, a := range r.Artifacts {
		if !isDigest(a.Digest) || a.Size < 0 || a.Open == nil {
			return fmt.Errorf("%w: artifact %q needs content, a size and a digest", ErrInvalid, a.Path)
		}
		if i > 0 && r.Artifacts[i-1].Path == a.Path {
			return fmt.Errorf("%w: artifact %q appears twice", ErrInvalid, a.Path)
		}
	}
	return nil
}

func (r *Result) fingerprint() string {
	e := newEncoder(resultFormat)
	e.text(r.Attempt, string(r.Outcome))
	e.number(int64(r.Launch))
	e.inputs(&r.Realized)
	v := r.Evidence
	e.text(v.Observation, v.Execution, v.Host, v.Limitation, v.Text)
	e.text(v.Started.Format(time.RFC3339Nano), v.Ended.Format(time.RFC3339Nano), strconv.Itoa(v.ExitCode))
	e.flag(v.Truncated)
	e.flag(v.Redacted)
	for _, a := range r.Artifacts {
		e.text(a.Path, a.Digest)
		e.number(a.Size)
		e.flag(a.Executable)
	}
	return e.digest()
}

// completing finds the attempt r would complete, or the outcome if it already has.
func (s *Store) completing(ctx context.Context, r *Result, id string) (*record, Outcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current(ctx, r, id)
}

// current is completing for a caller that holds mu.
func (s *Store) current(ctx context.Context, r *Result, id string) (*record, Outcome, error) {
	current, err := s.attempt(ctx, r.Attempt)
	switch {
	case err != nil:
		return nil, "", err
	case current.Result != nil && current.Result.Fingerprint == id:
		return current, current.Result.Outcome, nil
	case current.Result != nil:
		return nil, "", fmt.Errorf("%w: attempt completed with another result", ErrStale)
	case r.Launch != current.Launch:
		return nil, "", fmt.Errorf("%w: launch %d is current", ErrStale, current.Launch)
	}
	return current, "", nil
}

// admits checks the artifacts against what the claim declared.
func (r *record) admits(result *Result) error {
	total := int64(len(result.Evidence.Text))
	for _, a := range result.Artifacts {
		if !slices.ContainsFunc(r.Outputs, func(o output) bool { return o.Path == a.Path }) {
			return fmt.Errorf("%w: artifact %q was not declared", ErrInvalid, a.Path)
		}
		// Subtracting keeps an absurd size from overflowing the sum.
		if r.OutputBytes > 0 && a.Size > r.OutputBytes-total {
			return fmt.Errorf("%w: output exceeds its limit of %d bytes", ErrInvalid, r.OutputBytes)
		}
		total += a.Size
	}
	if r.OutputBytes > 0 && total > r.OutputBytes {
		return fmt.Errorf("%w: output exceeds its limit of %d bytes", ErrInvalid, r.OutputBytes)
	}
	return nil
}

// space counts each digest only once, before opening uploads or allocating staging space.
func (s *settled) space(limit int64) (int64, bool) {
	left := limit - s.Text.Size
	if left < 0 {
		return 0, false
	}
	seen := map[string]int64{s.Text.Digest: s.Text.Size}
	for _, a := range s.Artifacts {
		if prior, found := seen[a.Digest]; found && a.Size == prior {
			continue
		}
		if a.Size > left {
			return 0, false
		}
		left -= a.Size
		seen[a.Digest] = a.Size
	}
	return limit - left, true
}

// manifest restores declaration order and identifies the first absent required artifact.
func (r *record) manifest(result *Result) ([]Artifact, string) {
	var artifacts []Artifact
	var missing string
	for _, o := range r.Outputs {
		i, found := slices.BinarySearchFunc(result.Artifacts, o.Path, func(a Upload, path string) int {
			return cmp.Compare(a.Path, path)
		})
		if found {
			artifacts = append(artifacts, result.Artifacts[i].Artifact)
		} else if !o.Optional && missing == "" {
			missing = o.Path
		}
	}
	return artifacts, missing
}

// settle judges a result. Withheld is empty only when a later claim may use it.
func (r *record) settle(result *Result, id string) *settled {
	v := result.Evidence
	text := Artifact{Digest: checksum([]byte(v.Text)), Size: int64(len(v.Text))}
	v.Text = ""
	s := &settled{Fingerprint: id, Outcome: result.Outcome, Evidence: v, Text: text}
	ran := result.Outcome == Passed || result.Outcome == Failed
	var missing string
	s.Artifacts, missing = r.manifest(result)
	switch {
	case r.Key != "" && ran && !r.ranAsClaimed(&result.Realized):
		s.Outcome, s.Withheld = Uncertain, "it was not verified to have run with the claimed inputs"
	case result.Outcome == Passed && missing != "":
		s.Outcome, s.Withheld = Incomplete, "it left no "+missing
	case result.Outcome != Passed:
		s.Withheld = "it did not pass"
	case r.Key == "":
		s.Withheld = "it is private"
	case v.Truncated:
		s.Withheld = "its output is truncated"
	case v.Limitation != "":
		s.Withheld = "its evidence has a limitation"
	case v.Ended.IsZero() || v.Observation == "" || v.Host == "":
		s.Withheld = "its evidence does not identify when and where it ran"
	}
	return s
}

func (r *record) ranAsClaimed(realized *Inputs) bool {
	return unidentified(realized) == "" && equivalence(r.Boundary, r.Version, realized) == r.Key
}

// receive writes the content to staging under its digests, checking it on the way.
func receive(ctx context.Context, staging string, r *Result, s *settled) error {
	open := func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(r.Evidence.Text)), nil }
	for _, u := range append([]Upload{{Artifact: s.Text, Open: open}}, r.Artifacts...) {
		if err := receiveOne(ctx, filepath.Join(staging, contentName(u.Digest)), u); err != nil {
			return err
		}
	}
	return nil
}

func receiveOne(ctx context.Context, path string, u Upload) error {
	source, err := u.Open()
	if err != nil {
		return fmt.Errorf("reuse: open artifact %q: %w", u.Path, err)
	}
	defer source.Close()
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, regular)
	if err != nil {
		return fmt.Errorf("reuse: receive artifact: %w", err)
	}
	err = copyVerified(ctx, f, source, u.Artifact)
	if errors.Is(err, ErrDamaged) {
		err = fmt.Errorf("%w: artifact %q differs from its size or digest", ErrInvalid, u.Path)
	}
	return errors.Join(err, f.Sync(), f.Close())
}

// copyVerified copies exactly the content a describes, or fails with ErrDamaged.
func copyVerified(ctx context.Context, to io.Writer, from io.Reader, a Artifact) error {
	sum := sha256.New()
	// One byte more than expected is enough to tell that there is too much.
	n, err := io.Copy(io.MultiWriter(to, sum), &interruptible{ctx: ctx, from: io.LimitReader(from, a.Size+1)})
	if err != nil {
		return fmt.Errorf("reuse: copy content: %w", err)
	}
	if n != a.Size || digestPrefix+hex.EncodeToString(sum.Sum(nil)) != a.Digest {
		return fmt.Errorf("%w content", ErrDamaged)
	}
	return nil
}

type interruptible struct {
	ctx  context.Context //nolint:containedctx // it lives for one copy
	from io.Reader
}

// Read stops at the end of the context.
func (r *interruptible) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, fmt.Errorf("interrupted: %w", err)
	}
	return r.from.Read(p) //nolint:wrapcheck // io.Copy compares the error with io.EOF
}

// commit makes the content durable before the record that refers to it.
func (s *Store) commit(ctx context.Context, r *Result, result *settled, staging string, size int64) (Outcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, outcome, err := s.current(ctx, r, result.Fingerprint)
	if err != nil || outcome != "" {
		return outcome, err
	}
	now := s.options.Now()
	next := current.clone()
	next.Result = result
	next.Expires = now.Add(s.options.Retain)
	result.Recorded, result.Finished = now, now
	if result.Evidence.Ended.Before(now) {
		result.Finished = result.Evidence.Ended
	}
	if failure := s.room(next, now, size); failure != nil {
		return "", failure
	}
	if err = s.install(next, staging); err == nil {
		err = s.save(next)
		if errors.Is(err, ErrUncertain) {
			// The record may reference content the index cannot see yet. Reopen collects after reindexing.
			return "", err
		}
	}
	if err != nil {
		return "", errors.Join(err, s.collect())
	}
	return result.Outcome, nil
}

func (s *Store) install(r *record, staging string) error {
	placed := map[string]bool{}
	for _, a := range r.content() {
		if placed[a.Digest] {
			continue
		}
		placed[a.Digest] = true
		// This also replaces an earlier copy that was damaged.
		if err := os.Rename(filepath.Join(staging, contentName(a.Digest)), s.contentPath(a.Digest)); err != nil {
			return fmt.Errorf("reuse: keep content: %w", err)
		}
	}
	return syncDir(filepath.Join(s.dir, contentDir))
}

func contentName(digest string) string { return strings.TrimPrefix(digest, digestPrefix) }

func (s *Store) contentPath(digest string) string {
	return filepath.Join(s.dir, contentDir, contentName(digest))
}

// Matches checks physical evidence against the original equivalence key even
// when the project has since revised its approval.
func (s *Store) Matches(attempt string, in Inputs) bool {
	s.mu.Lock()
	r := s.attempts[attempt]
	s.mu.Unlock()
	return r != nil && r.Key != "" && r.ranAsClaimed(&in)
}

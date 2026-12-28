package delivery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
)

// The result store can be away for a while, and shared runs go on without it. The private directories of the requests
// then say who shares a run, and keep how it ended until a controller can tell the store.
const (
	// landedFile holds how a shared run ended, if the store could not be told.
	landedFile = "landed"
	// leftMark says that a request has given up its claim, whether or not the store has heard of it.
	leftMark = "left"
)

// landed is a result without its content. The outputs lie next to it.
type landed struct {
	Result    reuse.Result     `json:"result"`
	Text      string           `json:"text"`
	Artifacts []reuse.Artifact `json:"artifacts"`
}

// discardOutputs invalidates the pending upload before removing its source.
// After a crash, tellEnd can then settle a recorded end as uncertain.
func discardOutputs(dir string) error {
	if err := drop(dir, landedFile); err != nil {
		return err
	}
	return errors.Join(os.RemoveAll(filepath.Join(dir, outputsDir)))
}

// results returns the result store, or nil if this controller has to do without it. A store that is only closing, with
// the controller, is not away: its calls fail and the next controller repeats them.
func (c *Controller) results() *reuse.Store {
	if c.shared == nil {
		return nil
	}
	if errors.Is(c.shared.Available(), reuse.ErrUncertain) {
		return nil
	}
	return c.shared
}

// endShared tells the result store how a shared run ended, or keeps that for the next controller that has the store. It
// comes before the run's own receipt, so a run with a receipt has always been told or kept.
func (c *Controller) endShared(ctx context.Context, r reuse.Result) error {
	dir := c.flightDir(r.Attempt)
	if !exists(dir, sharedFile) {
		return nil
	}
	consumers := c.subscribers(r.Attempt)
	defer c.wakeSharers(consumers)
	if c.results() != nil {
		if err := c.tellResult(ctx, r); !errors.Is(err, reuse.ErrUncertain) {
			return err
		}
	}
	if exists(dir, landedFile) {
		return nil
	}
	kept := landed{Result: r, Text: r.Evidence.Text}
	for _, a := range r.Artifacts {
		kept.Artifacts = append(kept.Artifacts, a.Artifact)
	}
	kept.Result.Artifacts = nil
	return persist(filepath.Join(dir, landedFile), kept)
}

func (c *Controller) tellResult(ctx context.Context, r reuse.Result) error {
	_, err := c.shared.Complete(ctx, r)
	if errors.Is(err, reuse.ErrUncertain) {
		return fmt.Errorf("keep shared result: %w", err)
	}
	if errors.Is(err, reuse.ErrInvalid) || errors.Is(err, reuse.ErrCapacity) ||
		errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		// Staging may need a second copy of all outputs. Settle without
		// content so sharing does not hold the host or lose the original.
		c.log.WarnContext(ctx, "a result cannot be shared", "execution", r.Attempt, "error", err)
		e := r.Evidence
		e.ExitCode, e.Text, e.Truncated, e.Redacted = capture.NoExit, "", false, false
		e.Limitation = "The result could not be kept for sharing: " + capture.Sanitize(err.Error()).Text
		_, err = c.shared.Complete(ctx, reuse.Result{
			Attempt: r.Attempt, Launch: r.Launch, Outcome: reuse.Uncertain, Evidence: e,
		})
	}
	if errors.Is(err, reuse.ErrStale) {
		// Recovery disagreed with a committed result. Existing subscribers
		// check the physical receipt, but new requests need another run.
		_, err = c.shared.Drain(ctx, r.Attempt)
	}
	// A store that knows nothing of the attempt has nobody waiting for it.
	if err != nil && !errors.Is(err, reuse.ErrUnknown) {
		return fmt.Errorf("keep shared result: %w", err)
	}
	return nil
}

// tellStore brings a store that was away up to date with the runs that it still takes for live.
func (c *Controller) tellStore(ctx context.Context) error {
	pending, err := c.replayStore(ctx, nil)
	if err != nil && c.shared.Available() == nil {
		// Settled reservations no longer have a driver. Retry only the startup
		// failures, using current subscriptions, without delaying fleet startup.
		c.wg.Go(func() {
			delay := retryAfter
			for {
				select {
				case <-ctx.Done():
					return
				case <-c.intervals.After(delay):
				}
				if c.shared.Available() != nil {
					return
				}
				var failure error
				pending, failure = c.replayStore(ctx, pending)
				if failure == nil {
					return
				}
				c.log.WarnContext(ctx, "retry missed shared results", "error", failure)
				delay = min(delay+delay, retryAtMost)
			}
		})
	}
	return err
}

func (c *Controller) replayStore(ctx context.Context, pending map[string]bool) (map[string]bool, error) {
	live, err := c.shared.Live()
	if err != nil {
		return pending, fmt.Errorf("read shared runs: %w", err)
	}
	failed := map[string]bool{}
	var failures []error
	for _, l := range live {
		if pending != nil && !pending[l.Attempt] {
			continue
		}
		if ctx.Err() != nil {
			return pending, fmt.Errorf("replay shared runs: %w", context.Cause(ctx))
		}
		if failure := c.replayRun(ctx, l); failure != nil {
			failed[l.Attempt] = true
			failures = append(failures, fmt.Errorf("replay %s: %w", l.Attempt, failure))
		} else if pending != nil {
			c.wakeSharers(l.Consumers)
		}
	}
	failures = append(failures, c.recoverCollections(ctx))
	return failed, errors.Join(failures...)
}

func (c *Controller) replayRun(ctx context.Context, l reuse.Live) error {
	for _, consumer := range l.Consumers {
		if !exists(c.flightDir(executionOf(consumer)), leftMark) {
			continue
		}
		next, err := c.shared.Detach(ctx, consumer)
		if err != nil {
			return fmt.Errorf("leave shared run: %w", err)
		}
		l = next
	}
	return c.tellEnd(ctx, l)
}

// A crash can separate the Design save from Acknowledge. Check only outstanding
// subscriptions, grouped by Design, after replaying any offline completions.
func (c *Controller) recoverCollections(ctx context.Context) error {
	var failures []error
	var current string
	var ended map[string]bool
	for _, consumer := range c.shared.Uncollected() {
		dir := c.flightDir(executionOf(consumer))
		if exists(dir, leftMark) {
			if _, err := c.shared.Detach(ctx, consumer); err != nil {
				failures = append(failures, fmt.Errorf("leave completed run: %w", err))
			}
			continue
		}
		design, _, _ := strings.Cut(consumer, "/")
		if design != current {
			var err error
			ended, err = c.endedConsumers(ctx, design)
			if err != nil {
				failures = append(failures, err)
			}
			current = design
		}
		if !ended[consumer] {
			continue
		}
		if err := c.shared.Acknowledge(ctx, consumer); err != nil {
			failures = append(failures, fmt.Errorf("recover shared receipt: %w", err))
			continue
		}
		failures = append(failures, markCollected(dir))
	}
	return errors.Join(failures...)
}

func markCollected(dir string) error {
	if !exists(dir, claimFile) || exists(dir, collectedMark) {
		return nil
	}
	if err := mark(dir, collectedMark); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func (c *Controller) endedConsumers(ctx context.Context, design string) (map[string]bool, error) {
	s, err := c.placementOwner(ctx, design)
	if err != nil {
		return nil, err
	}
	ended := map[string]bool{}
	for _, a := range s.Attempts {
		if a.Ended != 0 {
			ended[consumerOf(design, a)] = true
		}
	}
	return ended, nil
}

func (c *Controller) tellEnd(ctx context.Context, l reuse.Live) error {
	dir := c.flightDir(l.Attempt)
	kept, err := readRecord[landed](dir, landedFile)
	switch {
	case err == nil:
		r := kept.Result
		r.Evidence.Text, r.Artifacts = kept.Text, uploads(dir, kept.Artifacts)
		if failure := c.tellResult(ctx, r); failure != nil {
			return failure
		}
		if failure := os.Remove(filepath.Join(dir, landedFile)); failure != nil {
			return fmt.Errorf("drop a shared result that was told: %w", failure)
		}
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return err
	case exists(dir, receiptFile) || !exists(dir, orderFile):
		return c.tellResult(ctx, reuse.Result{
			Attempt: l.Attempt, Launch: l.Launch, Outcome: reuse.Uncertain,
			Evidence: reuse.Evidence{
				Execution: l.Attempt, Started: c.now(), Ended: c.now(), ExitCode: capture.NoExit,
				Limitation: "The run ended and no record says what it produced.",
			},
		})
	case l.Stop:
		_, failure := c.stopRun(ctx, l.Attempt)
		return failure
	}
	return nil
}

func uploads(dir string, artifacts []reuse.Artifact) []reuse.Upload {
	out := make([]reuse.Upload, 0, len(artifacts))
	for _, a := range artifacts {
		path := filepath.Join(dir, outputsDir, filepath.FromSlash(a.Path))
		out = append(out, reuse.Upload{
			Artifact: a, Open: func() (io.ReadCloser, error) { return os.Open(filepath.Clean(path)) },
		})
	}
	return out
}

func executionOf(consumer string) string { return consumer[strings.LastIndex(consumer, "/")+1:] }

// subscribers lists the consumers that still wait for a run, in the order they asked.
func (c *Controller) subscribers(run string) []string {
	if store := c.results(); store != nil {
		if waiting := store.Subscribers(run); len(waiting) > 0 {
			return waiting
		}
	}
	dir := c.flightDir(run)
	if !exists(dir, sharedFile) || exists(dir, receiptFile) {
		return nil
	}
	return c.claimants(run)
}

// claimants reads from the requests' own records who waits for a run.
func (c *Controller) claimants(run string) []string {
	root := filepath.Join(c.root, "commands")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var waiting []*order
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		// Only the producer can be waiting before its claim has been saved.
		d, claimErr := readRecord[reuse.Decision](dir, claimFile)
		if claimErr == nil && d.Attempt != run || claimErr != nil && entry.Name() != run {
			continue
		}
		if o, readErr := readRecord[order](dir, orderFile); readErr == nil && !exists(dir, leftMark) {
			waiting = append(waiting, o)
		}
	}
	slices.SortFunc(waiting, func(a, b *order) int {
		if n := a.Request.Submitted.Compare(b.Request.Submitted); n != 0 {
			return n
		}
		return strings.Compare(a.consumer(), b.consumer())
	})
	names := make([]string, 0, len(waiting))
	for _, o := range waiting {
		names = append(names, o.consumer())
	}
	return names
}

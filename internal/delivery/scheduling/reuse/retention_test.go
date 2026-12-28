package reuse_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
)

func (f *fixture) sweep() reuse.Swept {
	f.Helper()
	s, err := f.store.Sweep(f.Context())
	isNil(f, err)
	return s
}

func TestContentExpiresBeforeHistory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(withOutputs("a", reuse.Output{Path: "out"}), "out", "content")
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	equal(t, f.clock().Add(retain), f.sweep().Next)
	f.advance(retain - time.Nanosecond)
	empty(t, f.sweep().Expired)
	present(t, f.receipt("a").Evidence.Text)

	f.advance(time.Nanosecond)
	unswept := f.receipt("a")
	yes(t, unswept.Expired, "expiry does not wait for a sweep")
	empty(t, unswept.Evidence.Text)
	swept := f.sweep()
	equal(t, 1, swept.Expired)
	empty(t, swept.Bytes)
	empty(t, f.files("content"))
	f.restart()
	r := f.receipt("a")
	equal(t, unswept, r)
	equal(t, reuse.Passed, r.Outcome, "the history says what happened")
	equal(t, "host-b", r.Evidence.Host)
	count(t, r.Artifacts, 1, "and what was removed")
	_, err := f.store.Materialize(t.Context(), reader(), filepath.Join(t.TempDir(), "out"))
	isErr(t, err, reuse.ErrExpired)
	yes(t, f.claim(withOutputs("a", reuse.Output{Path: "out"})).Replayed)

	f.advance(history)
	equal(t, 1, f.sweep().Forgotten)
	empty(t, f.files("attempts"))
	f.refuses("a", reuse.ErrUnknown)
}

func TestHitExtendsRetentionForItsConsumer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	f.advance(maxAge)
	equal(t, reuse.Hit, f.claim(request("b")).Kind)
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	isNil(t, f.store.Acknowledge(t.Context(), "b"))
	f.advance(retain - time.Minute)
	f.sweep()
	no(t, f.receipt("b").Expired)
	f.advance(time.Minute)
	equal(t, 1, f.sweep().Expired)
}

func TestLiveWorkIsNeverSwept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.claim(request("a"))
	f.advance(100 * history)
	f.sweep()
	count(t, f.live(), 1)
	f.complete(f.passed(d, inputs()))
	equal(t, reuse.Passed, f.receipt("a").Outcome)
}

func TestSharedContentLastsAsLongAsAnyUse(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first, second := withOutputs("a", reuse.Output{Path: "one"}), withOutputs("b", reuse.Output{Path: "two"})
	f.finished(first, "one", "same bytes")
	f.advance(time.Hour)
	f.finished(second, "two", "same bytes")
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	f.advance(retain - time.Hour)
	equal(t, 1, f.sweep().Expired)
	_, err := f.store.Materialize(t.Context(), reuse.Reader{Consumer: "b", Principal: "engineer"},
		filepath.Join(t.TempDir(), "out"))
	isNil(t, err)
}

func TestSpaceComesFromCollectedResultsFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	isNil(t, f.store.Close())
	f.options.MaxBytes = 1000
	f.open()
	big := strings.Repeat("x", 600)
	result := func(consumer string) reuse.Result {
		r := withOutputs(consumer, reuse.Output{Path: consumer})
		d := f.claim(r)
		return f.passed(d, r.Inputs, consumer, consumer+big)
	}
	a := result("a")
	f.complete(a)
	b := result("b")
	_, err := f.store.Complete(t.Context(), b)
	isErr(t, err, reuse.ErrCapacity, "an uncollected result is not dropped")
	count(t, f.live(), 1, "the receipt can be offered again")
	no(t, f.receipt("a").Expired)

	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	f.complete(b)
	yes(t, f.receipt("a").Expired)
	no(t, f.receipt("b").Expired)
	yes(t, f.sweep().Bytes <= 1000)
	isErr(t, f.store.Acknowledge(t.Context(), "nobody"), reuse.ErrUnknown)
}

func TestAcknowledgeNeedsAResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.claim(request("a"))
	isErr(t, f.store.Acknowledge(t.Context(), "a"), reuse.ErrPending)
}

func TestAttemptCountIsBounded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	isNil(t, f.store.Close())
	f.options.MaxAttempts = 2
	f.open()
	fresh := func(consumer string) reuse.Request {
		r := request(consumer)
		r.Mode = reuse.Fresh
		return r
	}
	f.finished(fresh("a"))
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	f.claim(fresh("b"))
	_, err := f.store.Claim(t.Context(), fresh("c"))
	isErr(t, err, reuse.ErrCapacity)
	f.advance(retain)
	equal(t, reuse.Run, f.claim(fresh("c")).Kind, "expired history makes room")
	f.refuses("a", reuse.ErrUnknown)
	count(t, f.live(), 2)
}

func TestReopenRemovesUnreferencedContent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	stray := filepath.Join(f.dir, "content", strings.TrimPrefix(digest("stray"), "sha256:"))
	partial := filepath.Join(f.dir, "incoming", "partial")
	isNil(t, os.WriteFile(stray, []byte("stray"), 0o600))
	isNil(t, os.WriteFile(partial, []byte("par"), 0o600))
	f.restart()
	absent(t, stray)
	absent(t, partial)
	present(t, f.receipt("a").Evidence.Text)
}

func TestOpenRequiresBounds(t *testing.T) {
	t.Parallel()
	good := reuse.Options{Now: time.Now, Retain: retain, History: history, MaxBytes: 1, MaxAttempts: 1}
	for name, change := range map[string]func(*reuse.Options){
		"retain":   func(o *reuse.Options) { o.Retain = 0 },
		"history":  func(o *reuse.Options) { o.History = 0 },
		"bytes":    func(o *reuse.Options) { o.MaxBytes = 0 },
		"attempts": func(o *reuse.Options) { o.MaxAttempts = 0 },
	} {
		o := good
		change(&o)
		_, err := reuse.Open(filepath.Join(t.TempDir(), "s"), &policy{}, o)
		isErr(t, err, reuse.ErrInvalid, name)
	}
	_, err := reuse.Open(filepath.Join(t.TempDir(), "s"), nil, good)
	isErr(t, err, reuse.ErrInvalid)
}

func TestEvidenceWhileStoreIsOverTarget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	other := request("b")
	other.Mode = reuse.Fresh
	d := f.claim(other)
	f.options.MaxBytes = 1
	f.restart()
	equal(t, "ok attempt-a", f.receipt("a").Evidence.Text)
	result := f.passed(d, other.Inputs)
	_, err := f.store.Complete(t.Context(), result)
	isErr(t, err, reuse.ErrCapacity)
	// The controller falls back to a terminal receipt without content.
	result.Outcome = reuse.Uncertain
	result.Evidence.Text = ""
	result.Evidence.Limitation = "result could not be kept"
	equal(t, reuse.Uncertain, f.complete(result))
	f.restart()
	equal(t, result.Evidence, f.receipt("b").Evidence)
	equal(t, "ok attempt-a", f.receipt("a").Evidence.Text)
}

func TestOutputBudgetCountsLogicalBytesAndRetentionCountsDistinctBytes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.options.MaxBytes = 3
	f.restart()
	r := withOutputs("a", reuse.Output{Path: "one"}, reuse.Output{Path: "two"})
	r.Inputs.Limits.OutputBytes = 9
	result := f.passed(f.claim(r), r.Inputs, "one", "abc", "two", "abc")
	result.Evidence.Text = "abcd"
	_, err := f.store.Complete(t.Context(), result)
	isErr(t, err, reuse.ErrInvalid)
	result.Evidence.Text = "abc"
	equal(t, reuse.Passed, f.complete(result))
	equal(t, int64(3), f.sweep().Bytes)
	equal(t, "abc", f.receipt("a").Evidence.Text)
}

func TestPendingDeliverySurvivesRetentionWithoutOfferingNewHits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.policy.grant.MaxAge = 10 * history
	r := withOutputs("a", reuse.Output{Path: "out"})
	d := f.claim(r)
	r.Consumer, r.Attempt = "b", "attempt-b"
	equal(t, reuse.Join, f.claim(r).Kind)
	f.complete(f.passed(d, r.Inputs, "out", "kept"))
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	f.advance(retain + history)
	f.restart()
	empty(t, f.sweep().Expired)
	r.Consumer, r.Attempt = "c", "attempt-c"
	equal(t, reuse.Run, f.claim(r).Kind)
	target := filepath.Join(t.TempDir(), "outputs")
	got, err := f.store.Materialize(t.Context(), reuse.Reader{Consumer: "b", Principal: "engineer"}, target)
	isNil(t, err)
	equal(t, "ok attempt-a", got.Evidence.Text)
	data, err := os.ReadFile(filepath.Join(target, "out"))
	isNil(t, err)
	equal(t, "kept", string(data))
	isNil(t, f.store.Acknowledge(t.Context(), "b"))
	equal(t, 1, f.sweep().Expired)
	empty(t, f.files("content"))
}

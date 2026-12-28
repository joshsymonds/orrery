package reuse_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
)

func TestDrainWithdrawsACompletedResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.finished(request("a"))
	_, err := f.store.Drain(t.Context(), d.Attempt)
	isNil(t, err)
	r := f.receipt("a")
	equal(t, reuse.Passed, r.Outcome, "what happened does not change")
	present(t, r.Withheld)
	equal(t, reuse.Run, f.claim(request("b")).Kind)
}

func TestFailedWriteDecidesNothing(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	f := newFixture(t)
	launch := f.claim(request("a"))
	attempts := filepath.Join(f.dir, "attempts")
	isNil(t, os.Chmod(attempts, 0o500))
	_, err := f.store.Claim(t.Context(), request("b"))
	isErr(t, err, os.ErrPermission)
	_, err = f.store.Detach(t.Context(), "a")
	isErr(t, err, os.ErrPermission)
	_, err = f.store.Complete(t.Context(), f.passed(launch, inputs()))
	isErr(t, err, os.ErrPermission)
	empty(t, f.files("content"), "content without a record is removed")
	isNil(t, os.Chmod(attempts, 0o700))
	equal(t, []string{"a"}, f.live()[0].Consumers)
	no(t, f.claim(request("b")).Replayed)
	f.complete(f.passed(launch, inputs()))
}

func TestUncertainWriteStopsTheStoreUntilItRereadsTheDisk(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	f := newFixture(t)
	attempts := filepath.Join(f.dir, "attempts")
	// The directory can be written but not opened to sync it.
	isNil(t, os.Chmod(attempts, 0o300))
	_, err := f.store.Claim(t.Context(), request("a"))
	isErr(t, err, reuse.ErrUncertain)
	isNil(t, os.Chmod(attempts, 0o700))
	_, err = f.store.Claim(t.Context(), request("a"))
	isErr(t, err, reuse.ErrUncertain, "memory may not match the disk")
	_, err = f.store.Live()
	isErr(t, err, reuse.ErrUncertain)
	f.restart()
	yes(t, f.claim(request("a")).Replayed, "the write had in fact landed")
}

func TestUncertainCompletionPreservesJoinedReceipt(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	f := newFixture(t)
	launch := f.claim(request("a"))
	equal(t, reuse.Run, launch.Kind)
	equal(t, reuse.Join, f.claim(request("b")).Kind)
	result := f.passed(launch, inputs())
	result.Evidence.Text = "only evidence for this attempt"

	attempts := filepath.Join(f.dir, "attempts")
	isNil(t, os.Chmod(attempts, 0o300))
	_, err := f.store.Complete(t.Context(), result)
	isNil(t, os.Chmod(attempts, 0o700))
	isErr(t, err, reuse.ErrUncertain)

	f.restart()
	r := f.receipt("b")
	equal(t, reuse.Passed, r.Outcome)
	equal(t, result.Evidence.Text, r.Evidence.Text)
}

func TestClosedStoreRefuses(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	isNil(t, f.store.Close())
	_, err := f.store.Claim(t.Context(), request("b"))
	isErr(t, err, os.ErrClosed)
	f.refuses("a", os.ErrClosed)
	f.open()
	equal(t, reuse.Hit, f.claim(request("b")).Kind)
}

func TestCancellationLeavesTheAttemptLive(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	r := withOutputs("a", reuse.Output{Path: "out"})
	d := f.claim(r)
	ctx, cancel := context.WithCancel(t.Context())
	result := f.passed(d, r.Inputs, "out", "content")
	open := result.Artifacts[0].Open
	result.Artifacts[0].Open = func() (io.ReadCloser, error) { cancel(); return open() }
	_, err := f.store.Complete(ctx, result)
	isErr(t, err, context.Canceled)
	f.refuses("a", reuse.ErrPending)
	empty(t, f.files("incoming"))
	f.complete(f.passed(d, r.Inputs, "out", "content"))
}

func TestPolicyOutageDeniesDeliveryWithoutAMiss(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("a"))
	outage := errors.New("policy unavailable")
	f.store = reopenWith(f, outagePolicy{f.policy, outage})
	f.refuses("a", outage)
	_, err := f.store.Claim(t.Context(), request("b"))
	isErr(t, err, outage, "an outage is no reason to pay for another execution")
	empty(t, f.live())
}

type outagePolicy struct {
	*policy

	err error
}

func (p outagePolicy) Authorize(context.Context, reuse.Access) error { return p.err }

func reopenWith(f *fixture, p reuse.Policy) *reuse.Store {
	f.Helper()
	isNil(f, f.store.Close())
	store, err := reuse.Open(f.dir, p, f.options)
	isNil(f, err)
	return store
}

func TestMaterializeRefusesAnUnsafeDestination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(withOutputs("a", reuse.Output{Path: "out"}), "out", "content")
	_, err := f.store.Materialize(t.Context(), reader(), "relative")
	isErr(t, err, reuse.ErrInvalid)
	link := filepath.Join(t.TempDir(), "link")
	isNil(t, os.Symlink(t.TempDir(), link))
	_, err = f.store.Materialize(t.Context(), reader(), link)
	isErr(t, err, os.ErrExist)
	pending := request("p")
	pending.Mode = reuse.Fresh
	f.claim(pending)
	parent := t.TempDir()
	_, err = f.store.Materialize(t.Context(), reuse.Reader{Consumer: "p", Principal: "engineer"},
		filepath.Join(parent, "out"))
	isErr(t, err, reuse.ErrPending)
	left, err := os.ReadDir(parent)
	isNil(t, err)
	empty(t, left)
}

func TestOversizedResultCannotDisplaceOthers(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	isNil(t, f.store.Close())
	f.options.MaxBytes = 500
	f.open()
	f.finished(request("a"))
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	r := withOutputs("b", reuse.Output{Path: "out"})
	d := f.claim(r)
	result := f.passed(d, r.Inputs, "out", strings.Repeat("x", 501))
	result.Artifacts[0].Open = func() (io.ReadCloser, error) {
		return nil, errors.New("opened an upload that cannot fit")
	}
	_, err := f.store.Complete(t.Context(), result)
	isErr(t, err, reuse.ErrCapacity)
	no(t, f.receipt("a").Expired)
}

// Each command launches once. Consumers that stay and those arriving after completion share its result.
func TestEveryRemainingConsumerIsServedUnderContention(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const consumers, keys = 60, 3
	var mu sync.Mutex
	var launches [keys][]string
	command := func(key int) []string { return []string{"test", fmt.Sprint(key)} }
	var wg sync.WaitGroup
	for i := range consumers {
		wg.Go(func() {
			ctx, name := t.Context(), fmt.Sprint("c", i)
			r := request(name)
			key := i % keys
			r.Inputs.Command = command(key)
			d, err := f.store.Claim(ctx, r)
			softErr(t, err)
			if d.Kind == reuse.Run {
				mu.Lock()
				launches[key] = append(launches[key], d.Attempt)
				mu.Unlock()
				_, err = f.store.Complete(ctx, f.passed(d, r.Inputs))
				softErr(t, err)
			}
			_, err = f.store.Sweep(ctx)
			softErr(t, err)
			if i%7 == 0 {
				_, err = f.store.Detach(ctx, name)
				softErr(t, err)
			}
			f.advance(time.Second)
		})
	}
	wg.Wait()
	empty(t, f.live())
	for key, attempts := range launches {
		equal(t, 1, len(attempts), "command %d launched %v", key, attempts)
		r := request(fmt.Sprint("late", key))
		r.Inputs.Command = command(key)
		d := f.claim(r)
		equal(t, reuse.Hit, d.Kind, "command %d", key)
		equal(t, attempts[0], d.Attempt, "command %d", key)
	}
	f.restart()
	for i := range consumers {
		if i%7 == 0 {
			f.refuses(fmt.Sprint("c", i), reuse.ErrDetached)
			continue
		}
		r := f.receipt(fmt.Sprint("c", i))
		equal(t, reuse.Passed, r.Outcome)
		equal(t, launches[i%keys][0], r.Attempt, "consumer c%d", i)
	}
}

// A killed controller closes nothing. What it leaves on disk after each call has to carry the whole decision.
func TestEachReturnedCallSurvivesAKilledProcess(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	crashed := func() *fixture {
		t.Helper()
		g := &fixture{
			T:       t,
			dir:     filepath.Join(t.TempDir(), "image"),
			now:     f.clock(),
			policy:  f.policy,
			options: f.options,
		}
		g.options.Now = g.clock
		isNil(t, os.CopyFS(g.dir, os.DirFS(f.dir)))
		g.open()
		t.Cleanup(func() { isNil(t, g.store.Close()) })
		empty(t, g.store.Damaged())
		return g
	}
	r := withOutputs("a", reuse.Output{Path: "out"})
	launch := f.claim(r)
	yes(t, crashed().claim(r).Replayed)

	other := withOutputs("b", reuse.Output{Path: "out"})
	f.claim(other)
	equal(t, []string{"a", "b"}, crashed().live()[0].Consumers)

	_, err := f.store.Detach(t.Context(), "a")
	isNil(t, err)
	equal(t, []string{"b"}, crashed().live()[0].Consumers)

	f.complete(f.passed(launch, r.Inputs, "out", "content"))
	after := crashed()
	equal(t, f.receipt("b"), after.receipt("b"))
	other.Consumer, other.Attempt = "c", "attempt-c"
	equal(t, reuse.Hit, after.claim(other).Kind)
}

func TestRacingCompletionsRecordOne(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	d := f.claim(request("a"))
	var mu sync.Mutex
	var accepted []string
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			r := f.passed(d, inputs())
			r.Evidence.Text = fmt.Sprint("account ", i%3)
			_, err := f.store.Complete(t.Context(), r)
			if errors.Is(err, reuse.ErrStale) {
				return
			}
			softErr(t, err)
			mu.Lock()
			defer mu.Unlock()
			accepted = append(accepted, r.Evidence.Text)
		})
	}
	wg.Wait()
	count(t, accepted, 4, "one account and its replays")
	for _, text := range accepted {
		equal(t, f.receipt("a").Evidence.Text, text)
	}
	count(t, f.files("content"), 1)
}

func TestNewestUsableResultServes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(request("first"))
	f.advance(10 * time.Minute)
	strict := request("second")
	strict.MaxAge = time.Minute
	f.finished(strict)
	equal(t, "attempt-second", f.claim(request("third")).Attempt)
}

// onFirstRead runs act while the store waits for its first authorization, which is where another caller can interleave.
func (f *fixture) onFirstRead(act func()) {
	var once sync.Once
	f.policy.set(func(p *policy) { p.authorize = func(reuse.Access) { once.Do(act) } })
}

func TestResultThatArrivesDuringAJoinIsVerifiedToo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	launch := f.claim(request("a"))
	f.onFirstRead(func() {
		f.complete(f.passed(launch, inputs()))
		overwrite(t, f.files("content")[0], "forged")
	})
	equal(t, reuse.Run, f.claim(request("b")).Kind)
}

func TestAttemptClosedDuringAJoinIsNotJoined(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.claim(request("a"))
	f.onFirstRead(func() {
		l, err := f.store.Detach(t.Context(), "a")
		isNil(t, err)
		yes(t, l.Stop)
	})
	equal(t, reuse.Run, f.claim(request("b")).Kind)
}

func TestContentOutlastsAReadInProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.finished(withOutputs("a", reuse.Output{Path: "out"}), "out", "content")
	isNil(t, f.store.Acknowledge(t.Context(), "a"))
	f.onFirstRead(func() {
		f.advance(retain)
		equal(t, 1, f.sweep().Expired)
	})
	target := filepath.Join(t.TempDir(), "out")
	_, err := f.store.Materialize(t.Context(), reader(), target)
	isNil(t, err)
	content, err := os.ReadFile(filepath.Join(target, "out"))
	isNil(t, err)
	equal(t, "content", string(content))
	f.sweep()
	empty(t, f.files("content"), "and goes afterwards")
}

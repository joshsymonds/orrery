package interpret

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// expectedFlush is the failure git's ls-remote gave three epics' releases on 2026-11-24, which stopped each of them.
const expectedFlush = "git ls-remote --symref origin HEAD: exit status 128: fatal: expected flush after ref listing"

// flakyHost is a Host whose first failures runs of git ls-remote fail with failure, or with the run's own text of texts
// when texts is set, and which runs every other git call, and every later ls-remote, on its Host. It counts the
// ls-remote runs.
type flakyHost struct {
	hostexec.Host
	failures int
	failure  string
	texts    []string

	mu        sync.Mutex
	lsRemotes int
}

// Git fails the call with failure when it is one of the first failures runs of ls-remote, and runs it on the Host
// otherwise.
func (h *flakyHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if len(call.Args) > 0 && call.Args[0] == "ls-remote" {
		h.mu.Lock()
		h.lsRemotes++
		run := h.lsRemotes
		fail := run <= h.failures
		h.mu.Unlock()
		if fail && len(h.texts) >= run {
			return nil, errors.New(h.texts[run-1])
		}
		if fail {
			return nil, errors.New(h.failure)
		}
	}
	out, err := h.Host.Git(ctx, call)
	if err != nil {
		return out, fmt.Errorf("flaky host: %w", err)
	}
	return out, nil
}

// runs returns how many times ls-remote ran.
func (h *flakyHost) runs() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lsRemotes
}

// passedWaits is the afterFunc of the transient retry tests: it records each wait and lets it pass at once, so a retry
// waits on no clock.
type passedWaits struct {
	mu    sync.Mutex
	waits []time.Duration
}

// afterFunc records d and runs f at once.
func (w *passedWaits) afterFunc(d time.Duration, f func()) {
	w.mu.Lock()
	w.waits = append(w.waits, d)
	w.mu.Unlock()
	f()
}

// recorded returns the waits recorded so far.
func (w *passedWaits) recorded() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]time.Duration(nil), w.waits...)
}

// newFlakyRelease returns a release world whose epic lives on host, a flakyHost over the local host whose first failures
// ls-remote runs fail with failure, and whose Runner's waits are waits. origin's main is an ancestor of the epic's tip,
// which it returns.
func newFlakyRelease(t *testing.T, failures int, failure string) (*releaseWorld, *flakyHost, *passedWaits, string) {
	t.Helper()
	w := newMergeWorld(t)
	mergeRemote(t, w.repo)
	tip := nodeEpicBranch(t, w.repo, "epic.txt")
	if err := w.s.AdoptHost(t.Context(), "flaky"); err != nil {
		t.Fatalf("AdoptHost: %v", err)
	}
	host := &flakyHost{Host: hostexec.NewLocal(), failures: failures, failure: failure}
	cfg := nodeConfig(w.s, w.fakes)
	cfg.Hosts = hostexec.Map{"flaky": host}
	w.runner = New(cfg)
	waits := &passedWaits{}
	w.runner.afterFunc = waits.afterFunc
	return w, host, waits, tip
}

// TestReleaseFailedLsRemoteIsRetried checks that a release prepare whose ls-remote fails once with git's expected-flush
// failure runs it again after one second, and decides the release from the second run.
func TestReleaseFailedLsRemoteIsRetried(t *testing.T) {
	t.Parallel()
	w, host, waits, tip := newFlakyRelease(t, 1, expectedFlush)

	result, err := w.runner.decideRelease(t.Context(), epicOf(t, w.s))
	if err != nil {
		t.Fatalf("decideRelease: %v", err)
	}
	if result.Candidate != tip {
		t.Errorf("decideRelease = %+v, want the tip %s as the candidate", result, tip)
	}
	if n := host.runs(); n != 2 {
		t.Errorf("ls-remote runs = %d, want 2: one failure and the run that answered", n)
	}
	if got, want := waits.recorded(), []time.Duration{time.Second}; !reflect.DeepEqual(got, want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

// TestReleaseFailuresThatChangeAreRetriedWithNoCount checks that a release prepare whose ls-remote fails six times, each
// time in another way, keeps running it, past any count, waiting twice as long each time, and decides the release from
// the seventh run.
func TestReleaseFailuresThatChangeAreRetriedWithNoCount(t *testing.T) {
	t.Parallel()
	w, host, waits, tip := newFlakyRelease(t, 6, "")
	host.texts = []string{
		expectedFlush,
		"git ls-remote: exit status 128: kex_exchange_identification: read: Connection reset by peer",
		"git ls-remote: exit status 128: fatal: the remote end hung up unexpectedly",
		"git ls-remote: exit status 128: ssh: Could not resolve hostname github.com: Temporary failure in name resolution",
		"git ls-remote: exit status 128: ssh: connect to host github.com port 22: Connection timed out",
		expectedFlush,
	}

	result, err := w.runner.decideRelease(t.Context(), epicOf(t, w.s))
	if err != nil {
		t.Fatalf("decideRelease: %v", err)
	}
	if result.Candidate != tip {
		t.Errorf("decideRelease = %+v, want the tip %s as the candidate", result, tip)
	}
	if n := host.runs(); n != 7 {
		t.Errorf("ls-remote runs = %d, want 7: six failures that changed, and the run that answered", n)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second,
		32 * time.Second}
	if got := waits.recorded(); !reflect.DeepEqual(got, want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

// TestReleaseFailureThatRepeatsStops checks that a candidate check whose ls-remote fails the same way twice, with only
// its numbers changed, as failtext.Normalize reads them, runs it twice, waiting one second between, and then fails with
// that failure, how many times it ran and that nothing changed, so the release stops for the planner.
func TestReleaseFailureThatRepeatsStops(t *testing.T) {
	t.Parallel()
	w, host, waits, tip := newFlakyRelease(t, 10, "")
	host.texts = []string{
		"git fetch: exit status 128: error: RPC failed; curl 92 HTTP/2 stream 5 was not closed cleanly",
		"git fetch: exit status 128: error: RPC failed; curl 92 HTTP/2 stream 7 was not closed cleanly",
	}
	flaky, err := w.runner.hostOf(epicOf(t, w.s))
	if err != nil {
		t.Fatalf("hostOf: %v", err)
	}

	_, err = w.runner.candidateContainsOrigin(t.Context(), flaky, epicOf(t, w.s), tip)
	if err == nil || !strings.Contains(err.Error(), "stream 7") ||
		!strings.Contains(err.Error(), "run 2 times, failing the same way each time") {
		t.Errorf("candidateContainsOrigin error = %v, want the stream failure after 2 runs that failed alike", err)
	}
	if n := host.runs(); n != 2 {
		t.Errorf("ls-remote runs = %d, want 2", n)
	}
	if got, want := waits.recorded(), []time.Duration{time.Second}; !reflect.DeepEqual(got, want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

// TestReleaseRefusedKeyStopsOnItsSecondRun checks that a release prepare whose ls-remote fails on a refused key, a
// failure no later run clears, stops once it has failed the same way twice.
func TestReleaseRefusedKeyStopsOnItsSecondRun(t *testing.T) {
	t.Parallel()
	const refused = "git ls-remote --symref origin HEAD: exit status 128: git@github.com: Permission denied " +
		"(publickey).\nfatal: Could not read from remote repository."
	w, host, _, _ := newFlakyRelease(t, 10, refused)

	if _, err := w.runner.decideRelease(t.Context(), epicOf(t, w.s)); err == nil ||
		!strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("decideRelease error = %v, want the refused key", err)
	}
	if n := host.runs(); n != 2 {
		t.Errorf("ls-remote runs = %d, want 2: the refusal and the run that refused the same way", n)
	}
}

// TestReleaseRetryEndsWithItsContext checks that a retry whose context has ended runs git no more: the wait ends with
// the context, and the failure is returned after the one run.
func TestReleaseRetryEndsWithItsContext(t *testing.T) {
	t.Parallel()
	w, host, _, tip := newFlakyRelease(t, 10, expectedFlush)
	flaky, err := w.runner.hostOf(epicOf(t, w.s))
	if err != nil {
		t.Fatalf("hostOf: %v", err)
	}
	w.runner.afterFunc = func(time.Duration, func()) {}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = w.runner.candidateContainsOrigin(ctx, flaky, epicOf(t, w.s), tip)
	if err == nil || !strings.Contains(err.Error(), "run 1 times") {
		t.Errorf("candidateContainsOrigin error = %v, want the failure after 1 run", err)
	}
	if n := host.runs(); n != 1 {
		t.Errorf("ls-remote runs = %d, want 1", n)
	}
}

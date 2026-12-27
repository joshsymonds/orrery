package reuse_test

import (
	"bytes"
	"context"
	"crypto/sha256"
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

const (
	retain  = 24 * time.Hour
	history = 7 * 24 * time.Hour
	maxAge  = time.Hour
)

// policy is a project policy whose terms a test can change at any moment.
type policy struct {
	mu        sync.Mutex
	grant     reuse.Grant
	failure   error
	denied    map[string]bool // by reading principal
	reads     []reuse.Access
	authorize func(reuse.Access) // called before each answer
}

func (p *policy) Approve(context.Context, reuse.Request) (reuse.Grant, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.grant, p.failure
}

func (p *policy) Authorize(_ context.Context, a reuse.Access) error {
	p.mu.Lock()
	hook := p.authorize
	p.mu.Unlock()
	if hook != nil {
		hook(a)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads = append(p.reads, a)
	if p.denied[a.Principal] {
		return fmt.Errorf("%w: access revoked", reuse.ErrDenied)
	}
	return nil
}

func (p *policy) set(change func(*policy)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change(p)
}

type fixture struct {
	*testing.T

	store   *reuse.Store
	policy  *policy
	dir     string
	options reuse.Options
	mu      sync.Mutex
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		T:   t,
		dir: filepath.Join(t.TempDir(), "reuse"),
		now: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC),
		policy: &policy{
			grant:  reuse.Grant{Approved: true, Boundary: "orrery", Version: "p1", MaxAge: maxAge},
			denied: map[string]bool{},
		},
	}
	f.options = reuse.Options{
		Now: f.clock, Retain: retain, History: history, MaxBytes: 1 << 20, MaxAttempts: 100,
	}
	f.open()
	t.Cleanup(func() { isNil(t, f.store.Close()) })
	return f
}

func (f *fixture) open() {
	f.Helper()
	store, err := reuse.Open(f.dir, f.policy, f.options)
	isNil(f, err)
	f.store = store
}

// restart reopens the store from disk, as a replaced controller would.
func (f *fixture) restart() {
	f.Helper()
	isNil(f, f.store.Close())
	f.open()
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func digest(text string) string { return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))) }

// inputs returns fully identified inputs that need no artifact.
func inputs() reuse.Inputs {
	return reuse.Inputs{
		Repository: "orrery",
		Revision:   strings.Repeat("a", 40),
		Tree:       strings.Repeat("b", 40),
		Edits:      reuse.NoEdits,
		Directory:  ".",
		Command:    []string{"go", "test", "./..."},
		Closure:    digest("closure"),
		Platform:   "x86_64-linux",
		Bindings:   map[string]string{"TEST_REGION": "v1"},
		External:   map[string]string{"corpus": digest("corpus")},
		Isolation:  "workspace/1",
		Limits: reuse.Limits{
			Timeout: 10 * time.Minute, MilliCPU: 4000, MemoryBytes: 8 << 30, OutputBytes: 1 << 16,
		},
		Outputs: []reuse.Output{},
		Unknown: []string{},
	}
}

// request returns an eligible claim whose physical ID derives from the consumer.
func request(consumer string) reuse.Request {
	return reuse.Request{
		Consumer:  consumer,
		Principal: "engineer",
		Attempt:   "attempt-" + consumer,
		Mode:      reuse.Share,
		Class:     reuse.Deterministic,
		Inputs:    inputs(),
	}
}

func (f *fixture) claim(r reuse.Request) reuse.Decision {
	f.Helper()
	d, err := f.store.Claim(f.Context(), r)
	isNil(f, err)
	return d
}

// passed returns a successful receipt for a decision, with one upload per name and content pair.
func (f *fixture) passed(d reuse.Decision, in reuse.Inputs, files ...string) reuse.Result {
	r := reuse.Result{
		Attempt: d.Attempt, Launch: d.Launch, Outcome: reuse.Passed, Realized: in,
		Evidence: reuse.Evidence{
			Observation: "observation-" + d.Attempt, Execution: "execution-" + d.Attempt, Host: "host-b",
			Started: f.clock().Add(-time.Minute), Ended: f.clock(), Text: "ok " + d.Attempt,
		},
	}
	for i := 0; i < len(files); i += 2 {
		r.Artifacts = append(r.Artifacts, upload(files[i], files[i+1]))
	}
	return r
}

func upload(path, content string) reuse.Upload {
	return reuse.Upload{
		Artifact: reuse.Artifact{Path: path, Digest: digest(content), Size: int64(len(content))},
		Open:     func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewBufferString(content)), nil },
	}
}

func (f *fixture) complete(r reuse.Result) reuse.Outcome {
	f.Helper()
	outcome, err := f.store.Complete(f.Context(), r)
	isNil(f, err)
	return outcome
}

// finished claims, launches and passes one attempt.
func (f *fixture) finished(r reuse.Request, files ...string) reuse.Decision {
	f.Helper()
	d := f.claim(r)
	equal(f, reuse.Run, d.Kind)
	equal(f, reuse.Passed, f.complete(f.passed(d, r.Inputs, files...)))
	return d
}

func (f *fixture) receipt(consumer string) reuse.Receipt {
	f.Helper()
	r, err := f.store.Receipt(f.Context(), reuse.Reader{Consumer: consumer, Principal: "engineer"})
	isNil(f, err)
	return r
}

func (f *fixture) refuses(consumer string, want error) {
	f.Helper()
	r, err := f.store.Receipt(f.Context(), reuse.Reader{Consumer: consumer, Principal: "engineer"})
	isErr(f, err, want)
	empty(f, r, "a refusal carries no part of the result")
}

func (f *fixture) live() []reuse.Live {
	f.Helper()
	l, err := f.store.Live()
	isNil(f, err)
	return l
}

// files lists what the store keeps in one of its directories.
func (f *fixture) files(kind string) []string {
	f.Helper()
	found, err := filepath.Glob(filepath.Join(f.dir, kind, "*"))
	isNil(f, err)
	return found
}

func overwrite(t *testing.T, path, content string) {
	t.Helper()
	isNil(t, os.Chmod(path, 0o600))
	isNil(t, os.WriteFile(path, []byte(content), 0o600))
}

// yesRun may be called from a goroutine.
func yesRun(t *testing.T, d reuse.Decision) {
	t.Helper()
	if d.Kind != reuse.Run {
		t.Errorf("got %q; want a run", d.Kind)
	}
}

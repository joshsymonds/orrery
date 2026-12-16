package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/runinfo"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

const physicalReport = "same.json"

type physicalFixture struct {
	CaptureStore
	proof.UnavailableRuns
	works []proof.RunWork
	*managedHost
	port      *managedPort
	repo, rev string
	auth      proof.RunAuthority
	executor  *ProofPhysical
	mu        sync.Mutex
	saved     map[proof.Fence]ProofPlacement
	started   chan hostexec.Launch
	release   chan struct{}
	partial   bool
	spec      ProofCheck
	kept      map[string]store.EvidenceCapture
	clearFail atomic.Int32
	clears    atomic.Int32
	checks    atomic.Int32
}

// Clear refuses clearFail times, leaving the holder in place, and then clears for real.
func (f *physicalFixture) Clear(ctx context.Context, dir string) error {
	f.clears.Add(1)
	if f.clearFail.Add(-1) >= 0 {
		return errors.New("clear refused")
	}
	return f.managedHost.Host.Clear(ctx, dir)
}

// SavedPlacement returns the checkpoint kept for a fence, as the store returns it.
func (f *physicalFixture) SavedPlacement(_ context.Context, key proof.Fence) (ProofPlacement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saved[key], nil
}

// MarkCleaned replaces the checkpoint only when it is still the one the cleanup started from.
func (f *physicalFixture) MarkCleaned(_ context.Context, key proof.Fence, prev, next ProofPlacement) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saved[key].Fence.AttemptID != prev.Fence.AttemptID || f.saved[key].Cleaned {
		return proof.ErrStale
	}
	f.saved[key] = next
	return nil
}

func (f *physicalFixture) Epic(context.Context, string) (store.ChangeRow, error) {
	return store.ChangeRow{Repository: f.repo, Base: f.rev}, nil
}
func (*physicalFixture) EpicHost(context.Context, string) (string, error) { return "origin", nil }

func (*physicalFixture) AuthorizeProof(
	context.Context,
	proof.Principal,
	*v1.ProofRecord_Scope,
	*v1.ProofRecord_Output,
) error {
	return nil
}

func (f *physicalFixture) Recoverable(context.Context, proof.RunAuthority) ([]proof.RunWork, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.works), nil
}

func (f *physicalFixture) ProofCheck(
	_ context.Context,
	_ proof.RunAuthority,
	w proof.RunWork,
) (ProofCheck, ProofPlacement, error) {
	f.checks.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	spec := f.spec
	spec.RunID = "run-" + w.WorkID
	spec.Arrived = commandTestTime()
	spec.Limit = 42
	spec.Report = testreport.Declaration{Path: physicalReport, Format: testreport.FormatGoTestJSON}
	return spec, f.saved[w.Fence], nil
}

func (f *physicalFixture) BindProofCheck(_ context.Context, key proof.Fence, prev, next ProofPlacement) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.saved[key].Fence.AttemptID != prev.Fence.AttemptID {
		return proof.ErrStale
	}
	f.saved[key] = next
	return nil
}

func (f *physicalFixture) KeepProofCapture(
	_ context.Context,
	key proof.Fence,
	placement ProofPlacement,
	end store.EvidenceCapture,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !sameFence(f.saved[key].Fence, placement.Fence) {
		return proof.ErrStale
	}
	f.kept[placement.Current.Run] = end
	return nil
}

func (f *physicalFixture) Launch(ctx context.Context, l hostexec.Launch) (hostexec.Held, error) {
	if f.stop != nil {
		return f.managedHost.Launch(ctx, l)
	}
	f.calls.Add(1)
	report := fmt.Sprintf("{\"Action\":\"pass\",\"Test\":%q}\n", l.Args[0])
	if f.partial {
		report += "{\"Action\":\"skip\",\"Test\":\"skipped\"}\n{\"broken\""
	}
	if err := os.WriteFile(filepath.Join(l.Dir, physicalReport), []byte(report), 0600); err != nil {
		return nil, err
	}
	exit := managedExit()
	exit.Cost = &holder.GateCost{CPUUsec: 213}
	if f.partial {
		exit.StdoutBytes += 100
	}
	f.started <- l
	return managedHolder{wait: f.release, exit: exit}, nil
}

func newPhysicalFixture(t *testing.T) *physicalFixture {
	t.Helper()
	p := newManagedPort()
	repo, rev := captureTestRepo(t)
	f := &physicalFixture{
		managedHost: p.host,
		port:        p,
		repo:        repo,
		rev:         rev,
		saved:       make(map[proof.Fence]ProofPlacement),
		kept:        make(map[string]store.EvidenceCapture),
		started:     make(chan hostexec.Launch, 2),
	}
	f.auth = proof.RunAuthority{Isolation: repo, Access: proof.Access{Authorizer: f}}
	p.ingress.Resolve = func(ctx context.Context, v FleetInvocation) (FleetProvenance, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return p.resolve(ctx, v)
	}
	c := evidenceCaptureFor(t, p.ingress)
	c.now = commandTestTime
	f.executor = &ProofPhysical{Store: f, Captures: &Captures{store: f, captures: c, hosts: hostexec.Map{"origin": f}}}
	return f
}

func (f *physicalFixture) work(name string) proof.RunWork {
	scope := &v1.ProofRecord_Scope{Repository: f.repo, Candidate: f.rev, Change: "change"}
	receiver := &v1.ProofRecord_Consumer{Scope: scope, Slot: proto.Uint32(0)}
	actual := &v1.ProofRecord_Manifest{Argv: []string{"/bin/check", name}, Directory: "."}
	w := proof.RunWork{
		Fence: proof.Fence{WorkID: name, Generation: 1},
		Source: proof.MemberSet{
			RequestID: "request-" + name,
			Inputs: proof.ResolvedInputs{
				InputRequest: proof.InputRequest{Receiver: receiver, Requested: proto.CloneOf(actual)},
				Actual:       actual,
				Unknowns:     []string{"external"},
			},
			Execution: &v1.ProofRecord_Execution{
				ManifestId: "manifest-" + name,
				Generation: 1,
				Members:    []string{name},
				Consumers:  []*v1.ProofRecord_Consumer{receiver},
			},
		},
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.works = append(f.works, w)
	return w
}

type physicalResult struct {
	record *proof.Record
	end    *v1.ProofRecord_Executed
	err    error
}

func (f *physicalFixture) execute(ctx context.Context, w proof.RunWork) physicalResult {
	var r physicalResult
	w.Attempt, r.err = f.executor.Launch(ctx, f.auth, w)
	if r.err == nil {
		r.end, r.err = f.executor.Observe(ctx, f.auth, w, func(o *proof.Record) error { r.record = o; return nil })
	}
	return r
}

func TestProofPhysicalChecks(t *testing.T) {
	t.Run("barrier_overlap", physicalOverlap)
	t.Run("isolated_reports", physicalIsolation)
	t.Run("hold", physicalHold)
	t.Run("stop_reoffer", physicalReoffer)
	t.Run("lost_holder", func(t *testing.T) { physicalRestart(t, false) })
	t.Run("readopt", func(t *testing.T) { physicalRestart(t, true) })
	t.Run("partial_report", physicalPartial)
	t.Run("stale_attempt", physicalStale)
	t.Run("selected_subset", physicalSubset)
	t.Run("cleanup_retry", physicalCleanup)
	t.Run("cleanup_live", physicalCleanupLive)
}

func physicalPair(t *testing.T) ([]hostexec.Launch, []physicalResult) {
	t.Helper()
	f := newPhysicalFixture(t)
	ctx := t.Context()
	f.release = make(chan struct{})
	done := make(chan physicalResult, 2)
	for _, name := range []string{"left", "right"} {
		go func() { done <- f.execute(ctx, f.work(name)) }()
	}
	var launches []hostexec.Launch
	for i := range 2 {
		select {
		case r := <-done:
			t.Fatalf("ended before barrier: %v", r.err)
		case req := <-f.port.offers:
			grant := f.port.grant(req, i+1)
			t.Logf(
				"physical request=%s work=%s grant=%s attempt=%s",
				req.Fleet.Binding.RequestID,
				req.Ref,
				grant.ID,
				grant.Fleet.Use.Attempt.AttemptID,
			)
			f.port.answers <- grant
		}
	}
	for range 2 {
		select {
		case r := <-done:
			t.Fatalf("ended before release: %v", r.err)
		case l := <-f.started:
			launches = append(launches, l)
		}
	}
	close(f.release)
	results := []physicalResult{<-done, <-done}
	for _, r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
	}
	return launches, results
}

func physicalOverlap(t *testing.T) {
	launches, r := physicalPair(t)
	if launches[0].Session == launches[1].Session || r[0].end.Attempt.WardenRequest == r[1].end.Attempt.WardenRequest {
		t.Fatal("overlapping holders shared identity")
	}
	t.Log("both holders reached barrier before release")
}

func physicalIsolation(t *testing.T) {
	launches, r := physicalPair(t)
	if launches[0].Dir == launches[1].Dir {
		t.Fatal("shared worktree")
	}
	for _, l := range launches {
		if !slices.Contains(l.Env, runinfo.ReportEnv+"="+physicalReport) {
			t.Fatal("missing report environment")
		}
	}
	for _, result := range r {
		o := result.record.GetObservation()
		if len(o.Members) != 1 || "manifest-"+o.Members[0].Name != o.ManifestId ||
			o.Members[0].Outputs[0].Run != result.end.Attempt.Run ||
			o.Members[0].Outputs[0].Name != physicalReport ||
			o.Integrity != proofIntact {
			t.Fatal(o)
		}
		t.Logf("run=%s member=%s report=%s", result.end.Attempt.Run, o.Members[0].Name, o.Members[0].Outputs[0].Sha256)
	}
}

func physicalHold(t *testing.T) {
	f := newPhysicalFixture(t)
	offers := f.port.judge(t, func() error { return f.execute(t.Context(), f.work("held")).err }, 0)
	if offers[0].GrantID != "" || f.calls.Load() != 1 || f.port.checks.Load() != 1 {
		t.Fatal("incorrect admission")
	}
}

func physicalReoffer(t *testing.T) {
	f := newPhysicalFixture(t)
	f.stop = make(chan struct{})
	f.running = make(chan struct{})
	f.record = &hostexec.Exit{Reason: hostexec.ReasonStopped}
	f.port.stop = &grants.RunStop{Grant: "grant-1", Reason: "rerun"}
	var r physicalResult
	offers := f.port.judge(t, func() error { r = f.execute(t.Context(), f.work("reoffer")); return r.err }, 0, 1)
	if previousAttempt(offers[1]) != "attempt-1" || r.end.Attempt.WardenAttempt != "attempt-1" ||
		r.record.GetObservation().Coverage.Basis != "attempt-2" ||
		offers[0].Fleet.Binding.RequestID != offers[1].Fleet.Binding.RequestID ||
		f.calls.Load() != 2 {
		t.Fatal(r.end)
	}
}

func (f *physicalFixture) checkpoint(t *testing.T) proof.RunWork {
	t.Helper()
	ctx := t.Context()
	w := f.work("restart")
	f.port.issued = -1
	f.port.judge(t, func() error {
		var err error
		w.Attempt, err = f.executor.Launch(ctx, f.auth, w)
		if err == nil {
			<-f.executor.active[w.Attempt.Capture].done
		}
		return err
	}, 0)
	f.executor = &ProofPhysical{Store: f, Captures: f.executor.Captures}
	return w
}

func physicalRestart(t *testing.T, live bool) {
	t.Helper()
	f := newPhysicalFixture(t)
	w := f.checkpoint(t)
	f.live = live
	var want []int
	if live {
		want = []int{1}
	}
	offers := f.port.judge(t, func() error {
		r := f.execute(t.Context(), w)
		if !live && errors.Is(r.err, errGateLost) && r.record == nil {
			return nil
		}
		if !live {
			return fmt.Errorf("lost holder emitted result: %v", r)
		}
		if r.err == nil && !proto.Equal(r.end.Attempt, w.Attempt) {
			return proof.ErrStale
		}
		return r.err
	}, want...)
	if f.calls.Load() != 1 || live && offers[0].GrantID != "grant-0" {
		t.Fatal("restart launched new work")
	}
	t.Logf("live=%t original grant=grant-0 additional starts=0", live)
}

func physicalPartial(t *testing.T) {
	f := newPhysicalFixture(t)
	f.partial = true
	w := f.work("selected")
	w.Source.Execution.Members = append(w.Source.Execution.Members, "skipped", "missing")
	var r physicalResult
	f.port.judge(t, func() error { r = f.execute(t.Context(), w); return r.err }, 0)
	o := r.record.GetObservation()
	if o.Integrity != proofMixed || !o.Truncated || len(o.Members) != 3 || o.Members[0].State != proofIntact ||
		o.Members[1].State != v1.ProofRecord_OUTCOME_SKIPPED || o.Members[2].State != proofMissing ||
		o.Cost.GetCpuMicros() != 213 || o.Members[0].Outputs[0].Integrity != proofMixed ||
		!slices.Contains(r.record.Uncertainties, "external") {
		t.Fatal(o)
	}
	end := f.kept[r.end.Attempt.Run]
	if end.LogHash != o.Outputs[0].Sha256 || end.Artifacts[0].Hash != o.Members[0].Outputs[0].Sha256 ||
		end.Cost.CPUUsec != o.Cost.GetCpuMicros() {
		t.Fatal("capture did not match observation")
	}
	t.Logf("retained=%v gaps=%v cpu=%d", o.Coverage.Members, o.Coverage.Gaps, o.Cost.GetCpuMicros())
}

func physicalStale(t *testing.T) {
	f := newPhysicalFixture(t)
	w := f.checkpoint(t)
	w.Attempt.WardenAttempt = "other"
	_, err := f.executor.Observe(t.Context(), f.auth, w, func(*proof.Record) error { return proof.ErrConflict })
	if !errors.Is(err, proof.ErrStale) || f.calls.Load() != 1 {
		t.Fatal(err)
	}
	t.Log("rejected mismatched Warden attempt before reclaim")
}

func physicalSubset(t *testing.T) {
	f := newPhysicalFixture(t)
	f.spec.Members = []proof.Member{{ID: "one", Selector: "TestOne"}, {ID: "two", Selector: "TestTwo"}}
	f.spec.Witnesses = map[string]string{"two": "witness-two"}
	f.spec.Environment = []string{"CHECK_MODE=selected"}
	f.spec.Apply = func(
		_ context.Context, _ hostexec.Host, root string, overlays []*v1.ProofRecord_Overlay,
	) ([]*v1.ProofRecord_Overlay, error) {
		if err := os.Mkdir(filepath.Join(root, "subdir"), 0700); err != nil {
			return nil, err
		}
		return overlays, nil
	}
	work := f.work("TestTwo")
	work.Source.Execution.Members = []string{"two"}
	work.Source.Inputs.Requested.Argv = []string{"/bin/check", "all"}
	work.Source.Inputs.Actual.Directory = "subdir"
	work.Source.Inputs.Actual.ActualOverlays = []*v1.ProofRecord_Overlay{{Path: "subdir", Operation: "mkdir"}}
	var result physicalResult
	offers := f.port.judge(t, func() error { result = f.execute(t.Context(), work); return result.err }, 0)
	launch := <-f.started
	obs := result.record.GetObservation()
	saved := f.saved[work.Fence]
	if !slices.Equal(offers[0].Command, work.Source.Inputs.Actual.Argv) ||
		!slices.Equal(launch.Args, []string{"TestTwo"}) ||
		!slices.Contains(launch.Env, "CHECK_MODE=selected") || filepath.Base(launch.Dir) != "subdir" {
		t.Fatalf("unexpected selection %v in %s", launch.Args, launch.Dir)
	}
	if !slices.Equal(obs.Coverage.Members, []string{"two"}) || obs.Members[0].Witness != "witness-two" {
		t.Fatal(obs)
	}
	if saved.Requested.Argv[1] != "all" || saved.Environment == "" || saved.Actual.ActualOverlays[0].Path != "subdir" {
		t.Fatal("incomplete placement provenance")
	}
	t.Logf("selected two, observed %v in %s", obs.Coverage.Members, launch.Dir)
}

// A holder clear refused after retention does not fail the observation: Observe returns the report and keeps the checkout
// for Clean. Clean finishes the cleanup from the checkpoint, without the recipe, and records it. A repeat does no I/O and
// launches nothing.
func physicalCleanup(t *testing.T) {
	f := newPhysicalFixture(t)
	w := f.work("cleanup")
	f.clearFail.Store(1)
	var r physicalResult
	f.port.judge(t, func() error { r = f.execute(t.Context(), w); return nil }, 0)
	saved := f.saved[w.Fence]
	if r.err != nil || r.record == nil || f.calls.Load() != 1 {
		t.Fatalf(
			"retained observation failed: err=%v record=%t calls=%d",
			r.err,
			r.record != nil,
			f.calls.Load(),
		)
	}
	if _, err := os.Stat(saved.Directory); err != nil {
		t.Fatal("observe removed the checkout before Clean", err)
	}
	w.Attempt = saved.Initial
	f.checks.Store(0)
	if err := f.executor.Clean(t.Context(), f.auth, w); err == nil {
		t.Fatal("refused clear reported as cleaned")
	}
	if _, err := os.Stat(saved.Directory); err != nil || f.saved[w.Fence].Cleaned {
		t.Fatal("refused clear removed the checkout or was recorded as cleaned", err)
	}
	if err := f.executor.Clean(t.Context(), f.auth, w); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(saved.Directory); !errors.Is(err, fs.ErrNotExist) || !f.saved[w.Fence].Cleaned {
		t.Fatal("checkout survived cleanup", err)
	}
	clears := f.clears.Load()
	if err := f.executor.Clean(t.Context(), f.auth, w); err != nil || f.clears.Load() != clears {
		t.Fatal("repeat cleanup after success did I/O", err, f.clears.Load()-clears)
	}
	if f.calls.Load() != 1 || f.checks.Load() != 0 {
		t.Fatalf("cleanup launched or reran the recipe: launches=%d recipe=%d", f.calls.Load(), f.checks.Load())
	}
	t.Logf("cleanup retried after refused clear; launches=%d clears=%d", f.calls.Load(), f.clears.Load())
}

// Clean refuses an attempt whose holder is still running, and the command it runs is left alone.
func physicalCleanupLive(t *testing.T) {
	f := newPhysicalFixture(t)
	f.release = make(chan struct{})
	w := f.work("live")
	f.port.judge(t, func() error {
		attempt, err := f.executor.Launch(t.Context(), f.auth, w)
		w.Attempt = attempt
		return err
	}, 0)
	<-f.started
	if err := f.executor.Clean(t.Context(), f.auth, w); !errors.Is(err, proof.ErrConflict) || f.clears.Load() != 0 {
		t.Fatal("running attempt was cleaned", err, f.clears.Load())
	}
	close(f.release)
	var r physicalResult
	r.end, r.err = f.executor.Observe(t.Context(), f.auth, w, func(o *proof.Record) error { r.record = o; return nil })
	if r.err != nil || r.record == nil {
		t.Fatal("observation after refused cleanup failed", r.err)
	}
	if err := f.executor.Clean(t.Context(), f.auth, w); err != nil {
		t.Fatal(err)
	}
	t.Logf("live attempt refused with %v and cleaned after it ended", proof.ErrConflict)
}

func (f *physicalFixture) RecoverableRun(
	ctx context.Context,
	auth proof.RunAuthority,
	fence proof.Fence,
) (proof.RunWork, error) {
	works, err := f.Recoverable(ctx, auth)
	if err != nil {
		return proof.RunWork{}, err
	}
	for _, w := range works {
		if w.Fence == fence {
			return w, nil
		}
	}
	return proof.RunWork{}, proof.ErrStale
}

// observedAckMax is the longest a host took to acknowledge a gate clear in the live evidence: 42 s, and 24.3 s on average,
// over 24 clears that were each taken at once.
const observedAckMax = 42 * time.Second

// cleanupGuard ends a wait that a broken cleanup would leave hung. A passing run never reaches it, and no test waits on the
// clock for it to pass.
const cleanupGuard = 10 * time.Second

// cleanupHost is the host of a cleanup test. It implements the four methods a cleanup reaches, and every other method of
// hostexec.Host panics through the nil embedded interface. Each op names itself on enter, records the error of its context
// when it began, and then runs its fake. The timer each bound arms is a channel the test fires by hand, and after records
// the bound each one asked for.
type cleanupHost struct {
	hostexec.Host
	enter   chan string
	clearFn func(context.Context) error
	gitFn   func(ctx context.Context, path string) error
	mu      sync.Mutex
	bounds  []time.Duration
	timers  []chan time.Time
	began   map[string]error
}

func newCleanupHost() *cleanupHost {
	return &cleanupHost{enter: make(chan string, 16), began: map[string]error{}}
}

// cleanup returns the cleanup of holder, with no exchange, on h's host and timers.
func (h *cleanupHost) cleanup(holder string) proofCleanup {
	return proofCleanup{
		host:   h,
		turns:  newCaptureTurns(),
		repo:   "repo",
		root:   "root",
		holder: holder,
		after:  h.after,
	}
}

// after is the timer seam of proofCleanup. It records the bound and returns the timer the test fires for it.
func (h *cleanupHost) after(d time.Duration) <-chan time.Time {
	timer := make(chan time.Time, 1)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bounds = append(h.bounds, d)
	h.timers = append(h.timers, timer)
	return timer
}

// armed returns the bounds the cleanup asked for, in order.
func (h *cleanupHost) armed() []time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]time.Duration(nil), h.bounds...)
}

// fire ends the bound that the i-th op armed, as its time runs out. It fails the test when no bound i was armed.
func (h *cleanupHost) fire(t *testing.T, i int) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if i >= len(h.timers) {
		t.Fatalf("bound %d was never armed; %d armed", i, len(h.timers))
	}
	h.timers[i] <- time.Time{}
}

// start records that op began on ctx, and names it to the test.
func (h *cleanupHost) start(ctx context.Context, op string) {
	h.mu.Lock()
	h.began[op] = ctx.Err()
	h.mu.Unlock()
	h.enter <- op
}

// beganErr reports whether op began, and the error of its context when it began.
func (h *cleanupHost) beganErr(op string) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	err, ok := h.began[op]
	return ok, err
}

// await waits for the next op to begin, which must be want.
func (h *cleanupHost) await(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-h.enter:
		if got != want {
			t.Fatalf("op %q began, want %q", got, want)
		}
	case <-time.After(cleanupGuard):
		t.Fatalf("op %q did not begin", want)
	}
}

// result waits for a cleanup to return.
func cleanupResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(cleanupGuard):
		t.Fatal("cleanup did not return")
		return nil
	}
}

func (h *cleanupHost) Clear(ctx context.Context, dir string) error {
	h.start(ctx, "clear "+dir)
	if h.clearFn == nil {
		return nil
	}
	return h.clearFn(ctx)
}

func (h *cleanupHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	path := call.Args[len(call.Args)-1]
	h.start(ctx, "worktree "+path)
	if h.gitFn == nil {
		return nil, nil
	}
	return nil, h.gitFn(ctx, path)
}

// Lstat reports that every path is still present, so a removal that fails is kept as a failure.
func (*cleanupHost) Lstat(context.Context, string) (fs.FileInfo, error) {
	return nil, errors.New("still present")
}

func (h *cleanupHost) RemoveAll(ctx context.Context, path string) error {
	h.start(ctx, "removeAll "+path)
	return nil
}

// TestProofCleanupClearWaitsForAckPastTheClearTimeout: a host that acknowledges a clear after the 10 s clearTimeout still
// confirms the cleanup. The clear is bounded by the cleanup's own bound, which covers the acknowledgement a host took in
// the live evidence, and is not cut at clearTimeout.
func TestProofCleanupClearWaitsForAckPastTheClearTimeout(t *testing.T) {
	h := newCleanupHost()
	ack := make(chan struct{})
	release := sync.OnceFunc(func() { close(ack) })
	t.Cleanup(release)
	h.clearFn = func(ctx context.Context) error {
		select {
		case <-ack:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := make(chan error, 1)
	go func() { done <- h.cleanup("holder").run(t.Context()) }()
	h.await(t, "clear holder")
	if bounds := h.armed(); len(bounds) == 0 || bounds[0] < observedAckMax {
		t.Fatalf(
			"clear is bounded by %v, want at least %v, the longest a host took to acknowledge",
			bounds,
			observedAckMax,
		)
	}
	release()
	if err := cleanupResult(t, done); err != nil {
		t.Fatalf("late acknowledgement failed the cleanup: %v", err)
	}
}

// TestProofCleanupClearFollowsTheCallersCancel: when the caller cancels the cleanup while its clear waits for the host, the
// clear ends with the caller's cancellation, and the checkout is not removed, so the cleanup is not confirmed.
func TestProofCleanupClearFollowsTheCallersCancel(t *testing.T) {
	h := newCleanupHost()
	h.clearFn = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.cleanup("holder").run(ctx) }()
	h.await(t, "clear holder")
	cancel()
	err := cleanupResult(t, done)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled cleanup returned %v, want %v", err, context.Canceled)
	}
	if ok, _ := h.beganErr("worktree root"); ok {
		t.Fatal("checkout removed after its clear was cancelled")
	}
}

// TestProofCleanupRemoveGivesEachOpItsOwnBound: each removal of the checkout and the exchange has a bound of its own. A
// removal whose bound runs out does not spend the bound of the removal after it.
func TestProofCleanupRemoveGivesEachOpItsOwnBound(t *testing.T) {
	h := newCleanupHost()
	h.gitFn = func(ctx context.Context, path string) error {
		if path == "root" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	c := h.cleanup("")
	c.exchangeDir = "ex"
	done := make(chan error, 1)
	go func() { done <- c.remove(t.Context()) }()
	h.await(t, "worktree root")
	h.fire(t, 0)
	err := cleanupResult(t, done)
	if n := len(h.armed()); n != 3 {
		t.Fatalf("remove armed %d bounds, want one for each of its three ops", n)
	}
	if err == nil {
		t.Fatal("removal whose bound ran out reported as removed")
	}
	for _, op := range []string{"worktree " + filepath.Join("ex", "reviewed"), "removeAll ex"} {
		if ok, beganErr := h.beganErr(op); !ok || beganErr != nil {
			t.Fatalf("%s began on a context already ended (%v): an earlier op spent its bound", op, beganErr)
		}
	}
}

// TestPhysicalCheckRemoveRunsLaunchFailureCleanupAfterCancel: a launch that fails is removed though its caller's context has
// ended, so its ops run on a live context and stay bounded.
func TestPhysicalCheckRemoveRunsLaunchFailureCleanupAfterCancel(t *testing.T) {
	h := newCleanupHost()
	check := &physicalCheck{
		capture:     evidenceCapture{host: h, turns: newCaptureTurns(), row: &store.Capture{Repository: "repo"}},
		root:        "root",
		exchangeDir: "ex",
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := check.remove(ctx); err != nil {
		t.Fatalf("launch failure not removed: %v", err)
	}
	for _, op := range []string{"worktree root", "worktree " + filepath.Join("ex", "reviewed"), "removeAll ex"} {
		if ok, beganErr := h.beganErr(op); !ok || beganErr != nil {
			t.Fatalf("%s began on a context already ended (%v)", op, beganErr)
		}
	}
}

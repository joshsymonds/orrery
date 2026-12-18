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
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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
	unmetered bool
	unread    string
	execution *fleetv1.FleetReadings
	spec      ProofCheck
	kept      map[string]store.EvidenceCapture
	clearFail atomic.Int32
	clears    atomic.Int32
	checks    atomic.Int32
	// revoked refuses every proof authorization. moved stores the Change on the host "elsewhere".
	revoked, moved, replaced atomic.Bool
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
	saved := f.saved[key]
	if f.replaced.Load() {
		saved.Directory += "-replaced"
	}
	return saved, nil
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
func (f *physicalFixture) EpicHost(context.Context, string) (string, error) {
	if f.moved.Load() {
		return "elsewhere", nil
	}
	return "origin", nil
}

func (f *physicalFixture) AuthorizeProof(
	context.Context,
	proof.Principal,
	*v1.ProofRecord_Scope,
	*v1.ProofRecord_Output,
) error {
	if f.revoked.Load() {
		return proof.ErrForbidden
	}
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
	// A fleet execution replaces the scalar cost; an unmetered holder gives only its unread reason.
	switch {
	case f.execution != nil:
		// The holder's own shape for a measured execution (holder.executionCost).
		r := proto.CloneOf(f.execution)
		exit.Cost = &holder.GateCost{
			Execution:        r,
			CPUUsec:          r.GetCpuUsec(),
			PeakBytes:        r.GetActual().GetRamBytes(),
			HeldUsec:         r.GetProgress().HeldUsec,
			LongestStallUsec: r.GetProgress().LongestStallUsec,
		}
	case f.unmetered:
		exit.CostUnread = f.unread
	default:
		exit.Cost = &holder.GateCost{CPUUsec: 213}
	}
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
	// Observing the attempt this executor just launched uses the live check that the
	// launch resolved. Each ProofCheck is one recipe discovery in production
	// (ProjectRecipes.Check). Host inputs are rechecked by the reporter,
	// and the receiver checks applicability before credit. A restarted executor has no live check and still
	// resolves afresh (lost_holder, readopt, stale_attempt).
	t.Run("observe_uses_launched_check", func(t *testing.T) {
		f := newPhysicalFixture(t)
		var r physicalResult
		f.port.judge(t, func() error { r = f.execute(t.Context(), f.work("shared")); return r.err }, 0)
		if r.record == nil || f.calls.Load() != 1 {
			t.Fatalf("local execution: record=%t launches=%d", r.record != nil, f.calls.Load())
		}
		if got := f.checks.Load(); got != 1 {
			t.Fatalf("one launch and its own observation resolved the recipe %d times, want 1", got)
		}
	})
	t.Run("observe_fences_launched_check", physicalLaunchedFences)
	t.Run("lost_ownership_during_observation", physicalLostOwnership)
}

func heldPhysicalLaunch(t *testing.T) (*physicalFixture, proof.RunWork) {
	t.Helper()
	f := newPhysicalFixture(t)
	f.release = make(chan struct{})
	f.executor.Captures.hosts = hostexec.Map{"origin": f, "elsewhere": f}
	w := f.work("fenced")
	f.port.judge(t, func() error {
		var err error
		w.Attempt, err = f.executor.Launch(t.Context(), f.auth, w)
		return err
	}, 0)
	<-f.started
	return f, w
}

// Observing an attempt launched on this executor still rechecks the caller's authority, the exact attempt the launch
// returned and the Change's current host. Each refusal comes before any wait, resolves no recipe and launches nothing,
// and the running attempt stays observable once its fences hold again.
func physicalLaunchedFences(t *testing.T) {
	f, w := heldPhysicalLaunch(t)
	changed := w
	changed.Source.RequestID += "-changed"
	otherRun := w
	otherRun.WardenRequest = "another-run"
	forged := func(change func(*v1.ProofRecord_Attempt)) proof.RunWork {
		other := w
		other.Attempt = proto.CloneOf(w.Attempt)
		change(other.Attempt)
		return other
	}
	otherAttempt := forged(func(a *v1.ProofRecord_Attempt) { a.WardenAttempt = "other" })
	suppliedCapture := forged(func(a *v1.ProofRecord_Attempt) { a.Capture = "forged" })
	for _, tc := range []struct {
		name string
		work proof.RunWork
		flag *atomic.Bool
		want error
	}{
		{"revoked authority", w, &f.revoked, proof.ErrForbidden},
		{"changed source", changed, nil, proof.ErrStale},
		{"changed run", otherRun, nil, proof.ErrStale},
		{"replaced checkpoint", w, &f.replaced, proof.ErrStale},
		{"other Warden attempt", otherAttempt, nil, proof.ErrStale},
		{"supplied capture", suppliedCapture, nil, proof.ErrStale},
		{"moved host", w, &f.moved, proof.ErrStale},
	} {
		if tc.flag != nil {
			tc.flag.Store(true)
		}
		_, err := f.executor.Observe(t.Context(), f.auth, tc.work, func(*proof.Record) error {
			t.Fatalf("%s: emitted an observation", tc.name)
			return nil
		})
		if tc.flag != nil {
			tc.flag.Store(false)
		}
		if !errors.Is(err, tc.want) || f.checks.Load() != 1 || f.calls.Load() != 1 {
			t.Fatalf("%s: err=%v want %v, recipe=%d launches=%d",
				tc.name, err, tc.want, f.checks.Load(), f.calls.Load())
		}
	}
	// Cancelling the observer leaves the independently held launch available.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := f.executor.Observe(ctx, f.auth, w, func(*proof.Record) error {
		t.Fatal("cancelled observer emitted evidence")
		return nil
	})
	if !errors.Is(err, context.Canceled) || f.executor.launched(w.Attempt.Capture) == nil {
		t.Fatalf("cancelled observation lost its launch or returned the wrong error: %v", err)
	}
	close(f.release)
	var r physicalResult
	r.end, r.err = f.executor.Observe(t.Context(), f.auth, w, func(o *proof.Record) error { r.record = o; return nil })
	if r.err != nil || r.record == nil || !proto.Equal(r.end.Attempt, w.Attempt) || f.checks.Load() != 1 {
		t.Fatalf("launched attempt after refusals: err=%v record=%t recipe=%d",
			r.err, r.record != nil, f.checks.Load())
	}
}

// Interrupt ownership between the initial checks and completion. The post-wait
// live read must prevent both a retained capture and an emitted observation.
func physicalLostOwnership(t *testing.T) {
	f, w := heldPhysicalLaunch(t)
	check := f.executor.launched(w.Attempt.Capture)
	if _, err := f.executor.resolve(t.Context(), f.auth, w, check); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.works = nil
	f.mu.Unlock()
	close(f.release)
	<-check.done
	_, err := f.executor.finish(t.Context(), f.auth, w, check, func(*proof.Record) error {
		t.Fatal("lost owner emitted evidence")
		return nil
	})
	if !errors.Is(err, proof.ErrStale) || len(f.kept) != 0 {
		t.Fatalf("lost owner: err=%v retained=%d", err, len(f.kept))
	}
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

// clearHost is the host of the holder-clear tests. Clear runs clear, which a test shapes, and Git records that the checkout's
// removal began. Every other method of hostexec.Host panics through the nil embedded interface.
type clearHost struct {
	hostexec.Host
	clear   func(context.Context) error
	removed bool
}

func (h *clearHost) Clear(ctx context.Context, _ string) error {
	return h.clear(ctx)
}

func (h *clearHost) Git(context.Context, hostexec.GitCall) ([]byte, error) {
	h.removed = true
	return nil, nil
}

// clearCleanup is the cleanup of a holder, with no exchange, on h.
func clearCleanup(h *clearHost) proofCleanup {
	return proofCleanup{host: h, turns: newCaptureTurns(), repo: "repo", root: "root", holder: "holder"}
}

// TestProofCleanupClearIsBoundedByOfflineAfter: the clear of a holder waits no longer than fleetctl.OfflineAfter, the silence
// after which a host counts as offline. A host that never answers is cut there, and the checkout is kept.
func TestProofCleanupClearIsBoundedByOfflineAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var deadline time.Time
		h := &clearHost{clear: func(ctx context.Context) error {
			deadline, _ = ctx.Deadline()
			<-ctx.Done()
			return ctx.Err()
		}}
		start := time.Now()
		err := clearCleanup(h).run(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("silent host's clear returned %v, want %v", err, context.DeadlineExceeded)
		}
		if got := deadline.Sub(start); got != fleetctl.OfflineAfter {
			t.Fatalf("clear bounded by %v, want fleetctl.OfflineAfter %v", got, fleetctl.OfflineAfter)
		}
		if h.removed {
			t.Fatal("checkout removed although its holder was never cleared")
		}
	})
}

// TestProofCleanupClearWaitsForAckPastTheClearTimeout: a host that acknowledges a clear after the 10 s clearTimeout still
// confirms the cleanup, since the clear is bounded by fleetctl.OfflineAfter, past the 42 s the live evidence took.
func TestProofCleanupClearWaitsForAckPastTheClearTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &clearHost{clear: func(ctx context.Context) error {
			ack := time.NewTimer(observedAckMax)
			defer ack.Stop()
			select {
			case <-ack.C:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
		if err := clearCleanup(h).run(t.Context()); err != nil {
			t.Fatalf("late acknowledgement failed the cleanup: %v", err)
		}
		if !h.removed {
			t.Fatal("checkout not removed after its holder's clear was acknowledged")
		}
	})
}

// TestProofCleanupClearFollowsTheCallersCancel: when the caller cancels while the clear waits for the host, the clear ends
// with the caller's cancellation at that moment, not with the bound, and the checkout is not removed.
func TestProofCleanupClearFollowsTheCallersCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &clearHost{clear: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stop := time.AfterFunc(time.Second, cancel)
		defer stop.Stop()
		start := time.Now()
		err := clearCleanup(h).run(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled cleanup returned %v, want %v", err, context.Canceled)
		}
		if got := time.Since(start); got != time.Second {
			t.Fatalf("clear ended after %v, want at the caller's cancel after %v", got, time.Second)
		}
		if h.removed {
			t.Fatal("checkout removed after its clear was cancelled")
		}
	})
}

// Recovery and retirement can both reach a retained observation. Only one
// may remove its checkout. The other must see the committed checkpoint.
func TestProofPhysicalConcurrentCleanup(t *testing.T) {
	f := newPhysicalFixture(t)
	w := f.work("overlap")
	var r physicalResult
	f.port.judge(t, func() error { r = f.execute(t.Context(), w); return r.err }, 0)
	if r.err != nil || r.record == nil {
		t.Fatalf("missing observation: %v", r.err)
	}
	w.Attempt = f.saved[w.Fence].Initial
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var clears atomic.Int32
		host := &clearHost{Host: f, clear: func(context.Context) error {
			clears.Add(1)
			<-release
			return nil
		}}
		f.executor.Captures.hosts = hostexec.Map{"origin": host}
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- f.executor.Clean(t.Context(), f.auth, w) }()
			synctest.Wait()
		}
		cancelCtx, cancel := context.WithCancel(t.Context())
		cancelled := make(chan error, 1)
		go func() { cancelled <- f.executor.Clean(cancelCtx, f.auth, w) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(release)
		if err := <-cancelled; !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled waiter: %v", err)
		}
		first, second := <-done, <-done
		if first != nil || second != nil || clears.Load() != 1 || !host.removed || !f.saved[w.Fence].Cleaned {
			t.Fatalf(
				"concurrent cleanup: %v, %v, clears=%d, removed=%v, recorded=%v",
				first,
				second,
				clears.Load(),
				host.removed,
				f.saved[w.Fence].Cleaned,
			)
		}
	})
}

// A previous removal can have succeeded on the host before its reply was lost.
// Git then refuses the missing worktree. Only Lstat can confirm its absence.
type removalHost struct {
	*clearHost
	delay                        time.Duration
	absent                       bool
	gitCalls, lookups, exchanges int
}

func (h *removalHost) ack(ctx context.Context) error {
	timer := time.NewTimer(h.delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (h *removalHost) Git(ctx context.Context, _ hostexec.GitCall) ([]byte, error) {
	h.gitCalls++
	if err := h.ack(ctx); err != nil {
		return nil, err
	}
	return nil, errors.New("unconfirmed removal")
}

func (h *removalHost) Lstat(ctx context.Context, _ string) (fs.FileInfo, error) {
	h.lookups++
	if err := h.ack(ctx); err != nil {
		return nil, err
	}
	if h.absent {
		return nil, fs.ErrNotExist
	}
	return nil, fs.ErrPermission
}

func (h *removalHost) RemoveAll(ctx context.Context, _ string) error {
	h.exchanges++
	return h.ack(ctx)
}

func TestProofCleanupRemoval(t *testing.T) {
	for _, tc := range []struct {
		name           string
		delay          time.Duration
		absent, cancel bool
	}{
		{"late confirmation", 6 * time.Second, true, false},
		{"unconfirmed", time.Second, false, false},
		{"silent host", 2 * fleetctl.OfflineAfter, true, false},
		{"shutdown", 2 * fleetctl.OfflineAfter, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				host := &removalHost{
					clearHost: &clearHost{clear: func(context.Context) error { return nil }},
					delay:     tc.delay,
					absent:    tc.absent,
				}
				c := clearCleanup(host.clearHost)
				c.host = host
				c.exchangeDir = "exchange"
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.cancel {
					stop := time.AfterFunc(time.Second, cancel)
					defer stop.Stop()
				}
				start := time.Now()
				err := c.run(ctx)
				elapsed := time.Since(start)
				switch {
				case tc.cancel:
					if !errors.Is(err, context.Canceled) || elapsed != time.Second {
						t.Fatalf("cancel after %s: %v", elapsed, err)
					}
				case tc.delay > fleetctl.OfflineAfter:
					if !errors.Is(err, context.DeadlineExceeded) || elapsed != fleetctl.OfflineAfter {
						t.Fatalf("silent host bounded at %s: %v", elapsed, err)
					}
				case !tc.absent:
					if err == nil {
						t.Fatal("unconfirmed cleanup was accepted")
					}
				default:
					if err != nil || host.gitCalls != 2 || host.lookups != 2 || host.exchanges != 1 {
						t.Fatalf("checkout and exchange confirmation failed after %s: %v", elapsed, err)
					}
				}
			})
		})
	}
}

func TestMissingCPUCostPreservesProofInputs(t *testing.T) {
	f := newPhysicalFixture(t)
	f.unmetered = true
	w := f.work("selected")
	var r physicalResult
	f.port.judge(t, func() error { r = f.execute(t.Context(), w); return r.err }, 0)
	obs := r.record.GetObservation()
	if obs.GetCost() != nil && obs.GetCost().CpuMicros != nil {
		t.Fatal("unmeasured CPU time became a measurement")
	}
	if !slices.Equal(r.record.Uncertainties, w.Source.Inputs.Unknowns) {
		t.Fatalf("expected only input uncertainty %v, got %v", w.Source.Inputs.Unknowns, r.record.Uncertainties)
	}
}

package fleettransport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"

	"google.golang.org/protobuf/proto"

	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR7_PhaseRecovery(t *testing.T) {
	home := t.TempDir()
	// Only the children can run in parallel: the parent owns process-wide HOME.
	t.Setenv("HOME", home)
	t.Run("cuts", func(t *testing.T) { runPhaseRecoveryCases(t, home) })
}

func runPhaseRecoveryCases(t *testing.T, home string) {
	t.Helper()
	kit := makePaper(t)
	phases := []string{
		"controller-launch",
		"worker-provision",
		"worker-launch",
		"execution",
		"worker-collect",
		"controller-collect",
		"controller-commit",
		"controller-ack",
		"controller-cleanup",
	}
	for _, phase := range phases {
		for _, failure := range []string{"link-loss", "cancel"} {
			t.Run(failure+"/"+phase, func(t *testing.T) {
				t.Parallel()
				p := kit.start(t)
				p.interrupt(t, home, phase, failure == "cancel")
			})
		}
	}
	t.Run("superseded-late-writer", func(t *testing.T) { t.Parallel(); kit.start(t).supersede(t) })
}

func (p *paperRun) interrupt(t *testing.T, home, phase string, cancel bool) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done, proceed := p.runUntil(ctx, t, phase)
	p.auditHeld(t, phase)
	if phase == "execution" {
		scope := p.loadOwner().Scope
		dir, err := scopeDirectory(scope)
		if err != nil || dir != filepath.Join(home, ".local/state/orrery/scopes", scope.ID) || !physicalDirectory(dir) {
			t.Fatal("live scope outside private home")
		}
		state, err := os.Lstat(filepath.Join(dir, "state"))
		if err != nil || !state.Mode().IsRegular() {
			t.Fatal("missing private scope state")
		}
		t.Log("scope home private")
	}
	if cancel {
		stop()
	} else {
		conn, err := p.peer.SyscallConn()
		p.check(err)
		p.check(conn.Control(func(fd uintptr) { err = unix.Shutdown(int(fd), unix.SHUT_RDWR) }))
		p.check(err)
	}
	beforeLaunch := phase == "worker-provision" || phase == "worker-launch"
	if !beforeLaunch || !cancel {
		close(proceed)
	}
	result := <-done
	p.detach()
	p.sessions.Wait()
	if result.err == nil || !result.report.Residue || !cancel && !result.report.LinkLost {
		t.Fatalf("missing interruption: %+v %v", result.report, result.err)
	}
	p.restartController(t)
	if phase == "controller-commit" || phase == "controller-ack" || phase == "controller-cleanup" {
		p.relinquishWorker(t)
		p.check(p.reopenWorker(t))
	}
	if phase == "execution" && !cancel {
		p.check(p.finishCommand(t.Context()))
	}
	var report Report
	var err error
	if cancel || phase == "controller-launch" {
		if !cancel {
			report, err = p.controller.Reconcile(t.Context(), p.key, p)
			p.sessions.Wait()
			if err == nil || !report.Residue || report.Status.GetPhase() != wire.Phase_PHASE_STAGING {
				t.Fatal("resumed staging without authorization")
			}
			t.Log("staging interrupted: no launch on reconnect; explicitly cancel staged bytes")
		}
		report, err = p.controller.Cancel(t.Context(), p.key)
	} else {
		report, err = p.controller.Reconcile(t.Context(), p.key, p)
	}
	p.sessions.Wait()
	if err != nil {
		t.Fatalf("recovery: %v %+v worker %v", err, report, p.loadOwner().Status)
	}
	if report.Residue || report.Cleanup == nil {
		t.Fatalf("not reconciled: %+v", report)
	}
	want := phase != "controller-launch" && (!beforeLaunch || !cancel)
	if cancel {
		intent, _, loadErr := p.controller.cfg.State.Load(t.Context(), p.key)
		p.check(loadErr)
		if !intent.CancelRequested {
			t.Fatal("cancellation not durable")
		}
		if phase == "execution" &&
			p.loadOwner().Receipt.GetResult().GetOutcome() != fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED {
			t.Fatal("did not stop running scope")
		}
	}
	p.auditClean(t, want)
	p.checkDuplicate(t, want)
	p.settle(t)
}

func (p *paperRun) auditHeld(t *testing.T, phase string) {
	t.Helper()
	ctx := t.Context()
	o := p.loadOwner()
	intent, rev, err := p.controller.cfg.State.Load(ctx, p.key)
	p.check(err)
	if rev == 0 || !intent.Report.Residue || !proto.Equal(o.Plan.Fence, intent.Plan.Fence) || o.Cleanup != nil {
		t.Fatal("lost durable custody")
	}
	for _, path := range []string{o.Root, o.SpoolRoot, p.bootstrap()} {
		if _, err = os.Stat(path); err != nil {
			t.Fatal("missing staging, spool or bootstrap")
		}
	}
	for _, path := range []string{filepath.Dir(o.Root), p.marker(o)} {
		f, openErr := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
		p.check(openErr)
		lockErr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		p.check(f.Close())
		if !errors.Is(lockErr, unix.EWOULDBLOCK) {
			t.Fatal("busy or directory lock lost")
		}
	}
	live := false
	if o.Scope.ID != "" {
		obs, inspectErr := p.destination.Runtime.Inspect(ctx, o.Scope)
		p.check(inspectErr)
		live = !obs.Empty
	}
	if live != (phase == "execution") {
		t.Fatal("unexpected live process")
	}
	collected := phase == "controller-cleanup"
	sealed := phase == "controller-collect" || phase == "controller-commit" || phase == "controller-ack" || collected
	if (o.Receipt != nil) != sealed || (o.Collection != nil) != collected {
		t.Fatal("wrong uncollected state")
	}
	if sealed {
		id, digestErr := messageDigest(o.Plan.Fence)
		p.check(digestErr)
		for _, a := range o.Receipt.Artifacts {
			data := routeFile(t, filepath.Join(o.SpoolRoot, id, blobPrefix+a.Evidence.Sha256))
			if fixtureHash(string(data)) != a.Evidence.Sha256 {
				t.Fatal("uncollected bytes changed")
			}
		}
	}
	p.auditLease(t, phase == "controller-ack" || collected)
	t.Logf(
		"cut %s: %s revision=%d workspace+spool present live=%t busy+locks held leases=1 sealed=%t uncollected=%t",
		phase,
		o.Status.Phase,
		rev,
		live,
		sealed,
		sealed && !collected,
	)
}
func (p *paperRun) auditLease(t *testing.T, result bool) {
	t.Helper()
	leases, results := 0, 0
	for _, rec := range p.controllerRig.history(t.Context()).Records {
		if lease := rec.GetLease(); lease != nil {
			if lease.Released {
				t.Fatal("premature release")
			}
			leases++
		}
		if rec.GetResult() != nil {
			results++
		}
	}
	if leases != 1 || results > 1 || (results == 1) != result {
		t.Fatalf("leases=%d results=%d", leases, results)
	}
}
func (p *paperRun) restartController(t *testing.T) {
	t.Helper()
	p.restart()
	p.config.Journal = p.Store
	var err error
	p.controller, err = NewExecutor(p.config)
	p.check(err)
	keys, err := p.controller.Pending(t.Context())
	p.check(err)
	if len(keys) != 1 || keys[0] != p.key {
		t.Fatal("lost intent on restart")
	}
}
func (p *paperRun) relinquishWorker(t *testing.T) {
	t.Helper()
	p.detach()
	p.sessions.Wait()
	a := p.worker.destination.attempt(p.key)
	a.mu.Lock()
	done := a.done
	a.mu.Unlock()
	if done != nil {
		<-done
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done != nil || a.readers != 0 || !a.matches() {
		t.Fatal("attempt not quiescent or lost directory ownership")
	}
	dir := paperSpoolDir(t, a.spool)
	// Parallel process launches can inherit open file descriptions until
	// exec, even with CLOEXEC. Close alone need not release either flock.
	spoolErr := unix.Flock(int(dir.Fd()), unix.LOCK_UN)
	closeErr := a.spool.Close()
	a.spool = nil
	lockErr := unix.Flock(int(a.lock.Fd()), unix.LOCK_UN)
	dirErr := a.lock.Close()
	a.lock = nil
	p.check(errors.Join(spoolErr, closeErr, lockErr, dirErr))
}

func paperSpoolDir(t *testing.T, spool Spool) *os.File {
	t.Helper()
	wrapper, ok := spool.(notifyingSpool)
	if !ok {
		t.Fatal("missing notifying spool")
	}
	guard, ok := wrapper.Spool.(*guardedSpool)
	if !ok {
		t.Fatal("missing guarded spool")
	}
	return guard.dir.File
}

func (p *paperRun) reopenWorker(t *testing.T) error {
	t.Helper()
	next, err := NewWorker(t.Context(), p.destination)
	if err != nil {
		return err
	}
	p.worker = next
	t.Log("destination restart: re-opened ownership, verified empty scope and disposition")
	return nil
}

func TestFleetRestartCustody(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	for _, name := range []string{"collected-cut", "refused-reopen"} {
		t.Run(name, func(t *testing.T) {
			p := kit.start(t)
			p.collectedHandoff(t)
			if name == "refused-reopen" {
				p.refuseReopen(t)
				return
			}
			p.check(p.reopenWorker(t))
			report, err := p.controller.Cancel(t.Context(), p.key)
			p.check(err)
			if report.Residue || report.Cleanup == nil {
				t.Fatal("collected cancellation unresolved")
			}
			p.auditClean(t, true)
			p.checkDuplicate(t, true)
			p.settle(t)
		})
	}
}

func (p *paperRun) collectedHandoff(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, proceed := p.runUntil(ctx, t, "controller-cleanup")
	p.auditHeld(t, "controller-cleanup")
	cancel()
	close(proceed)
	result := <-done
	if result.err == nil || !result.report.Residue {
		t.Fatal("missing collected interruption")
	}
	p.restartController(t)
	a := p.worker.destination.attempt(p.key)
	a.mu.Lock()
	lock, spool := a.lock, a.spool
	a.mu.Unlock()
	// Model a fork paused before exec across the entire handoff.
	for _, file := range []*os.File{lock, paperSpoolDir(t, spool)} {
		fd, err := unix.FcntlInt(file.Fd(), unix.F_DUPFD_CLOEXEC, 0)
		p.check(err)
		t.Cleanup(func() { p.check(unix.Close(fd)) })
	}
	p.relinquishWorker(t)
	if lock.Fd() != ^uintptr(0) || paperSpoolDir(t, spool).Fd() != ^uintptr(0) {
		t.Fatal("old ownership handle still open")
	}
	o := p.loadOwner()
	if o.Status.Phase != wire.Phase_PHASE_COLLECTED || o.Cleanup != nil {
		t.Fatal("lost collected ownership before replacement")
	}
	id, err := messageDigest(o.Plan.Fence)
	p.check(err)
	for _, path := range []string{filepath.Dir(o.Root), filepath.Join(o.SpoolRoot, id)} {
		f, openErr := os.Open(path)
		p.check(openErr)
		probeErr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		p.check(errors.Join(probeErr, unix.Flock(int(f.Fd()), unix.LOCK_UN), f.Close()))
	}
	t.Log("checked collected handoff: sessions detached, drive complete, no readers, " +
		"directory and spool locks available before replacement")
}

func (p *paperRun) refuseReopen(t *testing.T) {
	t.Helper()
	old := p.worker
	o := p.loadOwner()
	other, err := os.Open(filepath.Dir(o.Root))
	p.check(err)
	p.check(unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB))
	recoveryErr := p.reopenWorker(t)
	teardownErr := p.stopPaper()
	p.check(errors.Join(unix.Flock(int(other.Fd()), unix.LOCK_UN), other.Close()))
	if !errors.Is(teardownErr, errResidue) {
		t.Fatalf("teardown failed to respect competing custody: %v", teardownErr)
	}
	_, err = os.Stat(p.marker(o))
	p.check(err)
	if !errors.Is(recoveryErr, errResidue) || p.worker != old {
		t.Fatalf("lost recovery error or old owner: %v", recoveryErr)
	}
	p.check(p.stopPaper())
	after := p.loadOwner()
	if after.Cleanup != nil || !proto.Equal(after.Status, o.Status) || !proto.Equal(after.Collection, o.Collection) {
		t.Fatal("refusal changed collected disposition")
	}
	for _, path := range []string{o.Root, o.SpoolRoot} {
		_, err = os.Stat(path)
		p.check(err)
	}
	if _, err = os.Stat(p.marker(o)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("exact busy marker survived teardown")
	}
	p.auditLease(t, true)
	p.manager.mu.Lock()
	defer p.manager.mu.Unlock()
	if len(p.manager.groups) != 1 {
		t.Fatal("unexpected launch count")
	}
	t.Logf(
		"refused reopen preserved recovery error %q, exact teardown completed without panic, "+
			"one launch, no unverified disposal or lease release",
		recoveryErr,
	)
}

func (p *paperRun) checkDuplicate(t *testing.T, want bool) {
	t.Helper()
	ctx := t.Context()
	o := p.loadOwner()
	if _, err := p.controller.Execute(ctx, p.exec); err == nil {
		t.Fatal("repeated execution")
	}
	report, err := p.controller.Reconcile(ctx, p.key, p)
	p.check(err)
	if report.Residue || !proto.Equal(o.Cleanup, report.Cleanup) {
		t.Fatal("duplicate changed receipt")
	}
	p.auditLease(t, want)
	t.Log("duplicate Execute refused; replayed Reconcile preserved exact cleanup, no duplicate result or release")
}
func (p *paperRun) supersede(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	done, proceed := p.runUntil(ctx, t, "controller-commit")
	p.auditHeld(t, "controller-commit")
	next := proto.CloneOf(p.exec.Grant.Attempt)
	next.SupersedesRecordId = next.RecordId
	next.RecordId = "replacement"
	p.appendRecords(next)
	close(proceed)
	result := <-done
	p.sessions.Wait()
	if !errors.Is(result.err, errStaleGrant) {
		t.Fatal("published late result")
	}
	p.restartController(t)
	report, err := p.controller.Reconcile(ctx, p.key, p)
	p.check(err)
	if report.Collection.GetDiscard() == nil {
		t.Fatal("missing explicit discard")
	}
	p.auditClean(t, false)
	p.checkDuplicate(t, false)
	if _, err = p.controller.ReadResult(ctx, p.key); err == nil {
		t.Fatal("read superseded output")
	}
	if _, err = p.controller.Settle(
		ctx,
		Release{Fence: report.Fence, RulingID: "ruling", LeaseRecordID: "late", ExpectedSequence: 5},
	); err == nil {
		t.Fatal("released replacement")
	}
	p.auditLease(t, false)
	t.Log("late sealed writer fenced: discard, zero visible results, no release of replacement lease")
}

type outcome struct {
	report Report
	err    error
}

func (p *paperRun) runUntil(ctx context.Context, t *testing.T, phase string) (<-chan outcome, chan struct{}) {
	t.Helper()
	arrived := make(chan struct{})
	proceed := make(chan struct{})
	done := make(chan outcome, 1)
	var paused atomic.Bool
	p.pause = func(ctx context.Context, at string) error {
		if at == "execution" && phase != at {
			return p.finishCommand(ctx)
		}
		if at == phase && paused.CompareAndSwap(false, true) {
			close(arrived)
			select {
			case <-proceed:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	go func() { report, err := p.controller.Execute(ctx, p.exec); done <- outcome{report, err} }()
	select {
	case <-arrived:
	case result := <-done:
		t.Fatalf("ended before %s: %+v %v", phase, result.report, result.err)
	}
	return done, proceed
}

func (p *paperRun) exercise(t *testing.T, phase string, inspect func()) {
	t.Helper()
	done, proceed := p.runUntil(t.Context(), t, phase)
	inspect()
	close(proceed)
	result := <-done
	p.sessions.Wait()
	if result.err != nil || result.report.Residue {
		t.Fatalf("execute: %+v %v", result.report, result.err)
	}
}

func (p *paperRun) auditClean(t *testing.T, wantResult bool) {
	t.Helper()
	ctx := t.Context()
	p.sessions.Wait()
	o := p.loadOwner()
	id, digestErr := messageDigest(o.Plan.Fence)
	p.check(digestErr)
	imports := filepath.Join(p.config.PrivateRoot, "returns", id)
	if !wantResult {
		entries, err := os.ReadDir(imports)
		if len(entries) != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("abandoned progress import")
		}
	} else {
		seal := routeFile(t, filepath.Join(imports, sealName))
		if fixtureHash(string(seal)) != o.Status.ReceiptSha256 {
			t.Fatal("accepted import lost")
		}
	}
	if !validCheckpoint(o) || o.Cleanup == nil {
		t.Fatal("missing durable cleanup")
	}
	for _, path := range []string{filepath.Dir(o.Root), o.Root, o.SpoolRoot, p.marker(o), p.bootstrap()} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("transient survived")
		}
	}
	a := p.worker.destination.attempt(p.key)
	a.mu.Lock()
	closed := a.lock == nil && a.spool == nil && a.readers == 0
	a.mu.Unlock()
	if !closed {
		t.Fatal("ownership lock or reader remains")
	}
	p.manager.mu.Lock()
	defer p.manager.mu.Unlock()
	for _, g := range p.manager.groups {
		if !g.removed || g.populated || g.cmd.ProcessState == nil {
			t.Fatal("scope not drained")
		}
	}
	if len(p.manager.groups) > 1 || (o.Receipt != nil) != (len(p.manager.groups) == 1) {
		t.Fatal("duplicate execution")
	}
	if string(routeFile(t, filepath.Join(p.destination.PrivateRoot, "unrelated"))) != "untouched" ||
		string(routeFile(t, p.policy.SiteInputs["opaque-id"].Path)) != "SITE-BYTES-CANARY" {
		t.Fatal("unrelated removed")
	}
	report, err := p.controller.ReadReceipt(ctx, p.key)
	p.check(err)
	if !proto.Equal(report.Cleanup, o.Cleanup) || report.Residue || report.Released ||
		(report.ResultID != "") != wantResult {
		t.Fatal("wrong custody")
	}
	for _, secret := range []string{"CANARY", p.repo, p.destination.PrivateRoot, "secret-history", "intermediate-only", "local/private", p.policy.SiteInputs["opaque-id"].SHA256} {
		if bytes.Contains(p.received.Bytes(), []byte(secret)) || bytes.Contains(p.sent.Bytes(), []byte(secret)) {
			t.Fatal("disclosure over session")
		}
	}
	t.Logf(
		"post-reconcile audit: both directions %d/%d bytes free of canaries, ambient credentials, private data and unrelated history; workspace/spool removed, busy off, locks closed, scopes drained (%d launches), unrelated intact, no abandoned imports; durable cleanup %s result=%t lease held",
		p.received.Len(),
		p.sent.Len(),
		len(p.manager.groups),
		o.Cleanup.CleanupId,
		wantResult,
	)
}
func (p *paperRun) marker(o Ownership) string {
	name, err := (&gateBusy{root: p.destination.PrivateRoot}).path(o.Plan.Fence, o.BusyID)
	p.check(err)
	return name
}
func (p *paperRun) bootstrap() string {
	busy, ok := p.config.BootstrapBusy.(*routeFacts)
	if !ok {
		p.t.Fatal("missing bootstrap binding")
	}
	return busy.root + "busy"
}
func (p *paperRun) settle(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	p.appendRecords(
		&fv.FleetRecord{
			RecordId: "release",
			Body: &fv.FleetRecord_Ruling{
				Ruling: &fv.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 3,
					Decision:        fv.FleetDecision_FLEET_DECISION_RELEASE,
				},
			},
		},
	)
	rel := Release{
		Fence:            p.loadOwner().Plan.Fence,
		RulingID:         "release",
		LeaseRecordID:    "released",
		ExpectedSequence: int64(len(p.controllerRig.history(ctx).Records)),
	}
	report, err := p.controller.Settle(ctx, rel)
	p.check(err)
	if !report.Released {
		t.Fatal("lease not released")
	}
	t.Log("explicit Warden release after cleanup: 0 outstanding leases")
}

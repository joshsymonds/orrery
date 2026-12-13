package fleettransport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR7_NeverPrepared(t *testing.T) {
	t.Parallel()
	kit := makePaper(t)
	for _, mode := range []string{"reconcile", "cancel", "restart-and-fence"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			p := kit.start(t)
			busy := &routeFacts{root: t.TempDir() + "/", owner: "unrelated"}
			p.destination.Busy, p.worker.destination.Busy = busy, busy
			plan := p.interruptBeforePrepare(t)
			if mode == "restart-and-fence" {
				p.checkCreationFailures(t, plan)
				p.loseCleanupReply(t, plan)
			}
			p.recoverUnprepared(t, plan, mode)
			if busy.acquires != 0 || busy.owner != "unrelated" {
				t.Fatal("touched destination busy protection")
			}
			if mode == "restart-and-fence" {
				p.rejectDamagedTombstone(t, plan)
			}
		})
	}
}

func (p *paperRun) interruptBeforePrepare(t *testing.T) Plan {
	t.Helper()
	ctx := t.Context()
	cut := false
	p.pause = func(_ context.Context, at string) error {
		if at == "controller-stage" {
			cut = true
			return errUnresolvedEffect
		}
		return nil
	}
	report, err := p.controller.Execute(ctx, p.exec)
	p.sessions.Wait()
	if !cut || !errors.Is(err, errUnresolvedEffect) || !report.Residue || !report.EffectUncertain {
		t.Fatal("Execute did not stop with uncertain custody at controller-stage")
	}
	hello, err := ReadFrame(&p.received)
	p.check(err)
	if hello.GetHello() == nil || p.received.Len() != 0 || len(routeFile(t, p.bootstrap())) == 0 {
		t.Fatal("expected bootstrap and handshake only")
	}
	intent, rev, err := p.controller.cfg.State.Load(ctx, p.key)
	p.check(err)
	if rev == 0 || !intent.Report.Residue || !intent.Report.EffectUncertain || intent.Report.Cleanup != nil ||
		!proto.Equal(intent.Plan.Fence, report.Fence) || intent.Plan.Manifest == nil {
		t.Fatal("lost uncertain intent")
	}
	if _, _, err = p.worker.destination.State.Load(ctx, p.key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected absent ownership")
	}
	p.auditLease(t, false)
	t.Log("controller-stage after contact: uncertain intent retained, bootstrap held, no Prepare or ownership")
	return intent.Plan
}

type heldBootstrap struct{ Busy }

func (heldBootstrap) Release(context.Context, *wire.Fence, string) error { return errRoute }

func (p *paperRun) recoverUnprepared(t *testing.T, plan Plan, mode string) {
	t.Helper()
	ctx := t.Context()
	cancel := mode == "cancel"
	bootstrap := p.bootstrap()
	busy := p.config.BootstrapBusy
	p.config.BootstrapBusy = heldBootstrap{busy}
	p.restartController(t)
	var prior *wire.CleanupReceipt
	requested := false
	p.pause = func(ctx context.Context, at string) error {
		if at != "controller-cleanup" {
			return nil
		}
		requested = true
		o, _, err := p.worker.destination.State.Load(ctx, p.key)
		switch {
		case mode == "reconcile":
			if !errors.Is(err, os.ErrNotExist) {
				t.Error("Inspect reserved the attempt")
			}
		case err != nil || o.Cleanup == nil:
			t.Error("no durable fence before Cleanup")
		default:
			prior = o.Cleanup
		}
		return nil
	}
	var report Report
	var err error
	if cancel {
		report, err = p.controller.Cancel(ctx, p.key)
	} else {
		report, err = p.controller.Reconcile(ctx, p.key, p)
	}
	p.sessions.Wait()
	if !requested || err == nil || !report.Residue || report.Cleanup == nil || len(routeFile(t, bootstrap)) == 0 {
		t.Fatal("expected verified cleanup but retained residue while bootstrap disposal failed")
	}
	o := p.loadOwner()
	if !proto.Equal(o.Plan.Fence, plan.Fence) || !proto.Equal(report.Cleanup, o.Cleanup) ||
		prior != nil && !proto.Equal(prior, o.Cleanup) || o.Status.CancelRequested != cancel {
		t.Fatal("cleanup changed identity or cancellation state")
	}
	p.auditLease(t, false)
	p.config.BootstrapBusy = busy
	p.restartController(t)
	saved, err := p.controller.ReadReceipt(ctx, p.key)
	p.check(err)
	if !saved.Residue || !proto.Equal(saved.Cleanup, o.Cleanup) {
		t.Fatal("lost custody before bootstrap retry")
	}
	t.Log("worker proof durable; residue retained and lease held until bootstrap disposal")
	settled, err := p.controller.Reconcile(ctx, p.key, p)
	p.sessions.Wait()
	p.check(err)
	if !proto.Equal(settled.Cleanup, o.Cleanup) || settled.Residue || settled.EffectUncertain {
		t.Fatal("bootstrap retry did not finish the same cleanup")
	}
	p.auditUnprepared(t, plan, cancel)
}

func (p *paperRun) auditUnprepared(t *testing.T, plan Plan, cancel bool) {
	t.Helper()
	ctx := t.Context()
	for p.received.Len() != 0 {
		frame, err := ReadFrame(&p.received)
		p.check(err)
		if frame.GetPrepare() != nil || frame.GetUpload() != nil || frame.GetLaunch() != nil {
			t.Fatal("controller replayed work during recovery")
		}
	}
	o, rev, err := (ownershipFiles{p.destination.PrivateRoot}).Load(ctx, p.key)
	p.check(err)
	if rev != 1 || o.Plan.Manifest != nil || o.Root != "" || o.SpoolRoot != "" || o.BusyID != "" ||
		o.Scope != (Scope{}) || o.Receipt != nil || o.Collection != nil || o.Status.Available != nil {
		t.Fatal("no-work fence contains work or was rewritten")
	}
	proof := o.Cleanup
	if proof.GetCleanupId() == "" || proof.CleanupId != o.Owner || proof.Collection != nil || !proof.ScopeEmpty ||
		!proof.WorkspaceRemoved || !proof.SpoolRemoved || !proof.BusyReleased || !proof.Completed.IsValid() {
		t.Fatal("incomplete no-work proof")
	}
	report, err := p.controller.ReadReceipt(ctx, p.key)
	p.check(err)
	if !proto.Equal(report.Fence, plan.Fence) || !proto.Equal(report.Cleanup, proof) || report.Collection != nil ||
		report.Status.GetPhase() != wire.Phase_PHASE_CLEANED || report.Status.CancelRequested != cancel ||
		report.Residue || report.LinkLost || report.EffectUncertain || report.Released || report.ResultID != "" {
		t.Fatal("wrong durable controller receipt")
	}
	if _, err = os.Lstat(p.bootstrap()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("bootstrap survived")
	}
	entries, err := os.ReadDir(p.destination.PrivateRoot)
	p.check(err)
	if len(entries) != 2 ||
		string(routeFile(t, filepath.Join(p.destination.PrivateRoot, "unrelated"))) != "untouched" ||
		string(routeFile(t, p.policy.SiteInputs["opaque-id"].Path)) != "SITE-BYTES-CANARY" {
		t.Fatal("unexpected workspace or unrelated state changed")
	}
	p.manager.mu.Lock()
	launches := len(p.manager.groups)
	p.manager.mu.Unlock()
	if launches != 0 || len(p.output) != 0 || p.pulse {
		t.Fatal("unexpected command or progress")
	}
	p.auditLease(t, false)
	t.Logf(
		"cleanup receipt=%s launches=%d results=0 uncertainty=%t residue=%t (cleared) lease held before settlement; unrelated state intact",
		proof.CleanupId,
		launches,
		report.EffectUncertain,
		report.Residue,
	)
}

type interruptedCreation struct {
	ownershipFiles
	compete func()
}

func (s interruptedCreation) Save(ctx context.Context, k Key, rev uint64, o Ownership) (uint64, error) {
	if s.compete != nil {
		s.compete()
		return s.ownershipFiles.Save(ctx, k, rev, o)
	}
	// Lost confirmation from the store after the write reached disk.
	next, err := s.ownershipFiles.Save(ctx, k, rev, o)
	return next, errors.Join(err, errResidue)
}

func (p *paperRun) checkCreationFailures(t *testing.T, plan Plan) {
	t.Helper()
	ctx := t.Context()
	for _, compete := range []bool{true, false} {
		cfg := p.destination
		cfg.PrivateRoot = t.TempDir()
		p.check(os.Chmod(cfg.PrivateRoot, 0o700))
		store := interruptedCreation{ownershipFiles: ownershipFiles{cfg.PrivateRoot}}
		if compete {
			winner, err := NewWorker(ctx, cfg)
			p.check(err)
			store.compete = func() {
				cancel := supervisionCancel()
				cancel.Version, cancel.Fence = ProtocolVersion, plan.Fence
				p.check(winner.destination.Handle(ctx, cancel, func(reply *wire.Frame) error {
					if !reply.GetStatus().GetCancelRequested() {
						t.Fatal("competing cancellation did not win ownership")
					}
					return nil
				}))
			}
		}
		cfg.State = store
		worker, err := NewWorker(ctx, cfg)
		p.check(err)
		cleanup := supervisionCleanup()
		cleanup.Version, cleanup.Fence = ProtocolVersion, plan.Fence
		var reply *wire.Frame
		p.check(worker.destination.Handle(ctx, cleanup, func(r *wire.Frame) error { reply = r; return nil }))
		if reply.GetRefused().GetReason() != wire.Reason_REASON_UNRESOLVED {
			t.Fatal("claimed cleanup despite unsuccessful ownership CAS")
		}
		o, rev, err := store.Load(ctx, p.key)
		p.check(err)
		if rev != 1 || o.Status.CancelRequested != compete || o.Cleanup == nil {
			t.Fatal("wrong winning checkpoint")
		}
	}
	t.Log("competing creation and ambiguous save both withheld proof")
}

func (p *paperRun) loseCleanupReply(t *testing.T, plan Plan) {
	t.Helper()
	ctx := t.Context()
	cleanup := supervisionCleanup()
	cleanup.Version, cleanup.Fence = ProtocolVersion, plan.Fence
	var proof *wire.CleanupReceipt
	err := p.worker.destination.Handle(ctx, cleanup, func(reply *wire.Frame) error {
		proof = reply.GetCleaned()
		if proof == nil || !proto.Equal(proof, p.loadOwner().Cleanup) {
			t.Fatal("reply preceded durable direct Cleanup")
		}
		return ErrLinkLost
	})
	if !errors.Is(err, ErrLinkLost) || proof == nil {
		t.Fatal("did not lose cleanup reply")
	}
	worker, err := NewWorker(ctx, p.destination)
	p.check(err)
	p.worker = worker
	request := func(fence *wire.Fence, frame *wire.Frame) *wire.Frame {
		frame.Version, frame.Fence = ProtocolVersion, fence
		var got *wire.Frame
		p.check(worker.destination.Handle(ctx, frame, func(reply *wire.Frame) error { got = reply; return nil }))
		return got
	}
	stale := proto.CloneOf(plan.Fence)
	stale.ManifestSha256 = fixtureHash("different manifest")
	if request(stale, supervisionCleanup()).GetRefused().GetReason() != wire.Reason_REASON_STALE {
		t.Fatal("replayed proof under a different fence")
	}
	prepare := &wire.Frame{Operation: &wire.Frame_Prepare{Prepare: plan.Manifest}}
	for _, frame := range []*wire.Frame{prepare, supervisionLaunch(), supervisionCancel()} {
		if request(plan.Fence, frame).GetStatus().GetPhase() != wire.Phase_PHASE_CLEANED {
			t.Fatal("late command did not remain terminal")
		}
	}
	if !proto.Equal(request(plan.Fence, cleanup).GetCleaned(), proof) {
		t.Fatal("lost cleanup identity on restart")
	}
	t.Log("lost Cleanup reply: worker reopened, mismatched fence refused, late work barred, identical proof replayed")
}

func (p *paperRun) rejectDamagedTombstone(t *testing.T, plan Plan) {
	t.Helper()
	path := (ownershipFiles{p.destination.PrivateRoot}).path(p.key)
	var record ownerRecord
	p.check(json.Unmarshal(routeFile(t, path), &record))
	writeDamaged := func(bad ownerRecord) {
		data, err := json.Marshal(bad)
		p.check(err)
		p.check(os.WriteFile(path, data, 0o600))
		if _, err = NewWorker(t.Context(), p.destination); !errors.Is(err, errResidue) {
			t.Fatal("worker accepted damaged no-work checkpoint")
		}
	}
	proof := p.loadOwner().Cleanup
	proof.BusyReleased = false
	bad := record
	var err error
	bad.Cleanup, err = proto.Marshal(proof)
	p.check(err)
	writeDamaged(bad)
	bad = record
	bad.Incarnation = "unexpected"
	writeDamaged(bad)
	bad = record
	fence := proto.CloneOf(plan.Fence)
	fence.ManifestSha256 = fixtureHash("altered")
	bad.Fence, err = proto.Marshal(fence)
	p.check(err)
	writeDamaged(bad)
	t.Log("reopen rejected incomplete cleanup, scope residue and altered stored fence")
}

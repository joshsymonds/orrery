package fleettransport

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR9_ManagedStaging(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	kit.execution.Binding.Checkout.Comparison = kit.base
	for _, name := range []string{"cold-transfer", "verified-hit", "withheld-ruling", "revoked-ruling", "changed-digest", "changed-destination", "lost-acknowledgement", "cancellation", "restart-during-build"} {
		t.Run(name, func(t *testing.T) {
			run := installedRun(t, kit, false)
			p := run.paperRun
			p.exec.Source.Gate = &wire.Gate{StepBase: p.base, Report: "report"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p.config.Owner = gateOwner{p}
			p.config.LocalSession = nil
			busy, ok := p.config.BootstrapBusy.(*routeFacts)
			if !ok {
				t.Fatal("missing bootstrap")
			}
			p.policy.Tool.LockedSource = ""
			owner := p.policy.Tool
			owner.LockedSource = kit.tool.LockedSource
			builds, deliveries := 0, 0
			switch name {
			case "verified-hit":
				p.check(PublishExport(ctx, &owner))
			case "cold-transfer", "restart-during-build", "revoked-ruling":
				p.access.Policy.Cold = true
				p.access.Policy.BuildInput = fixtureHash("approved inputs")
				p.access.Policy.Tool.ClosureSHA256 = ""
			}
			if name == "cold-transfer" || name == "verified-hit" {
				p.policy.BuildInput = p.access.Policy.BuildInput
				run.start(t)
			}
			var prep *wire.Fence
			p.config.Stage = func(ctx context.Context, in Intent, a Access) error {
				saved, err := ManagedIntent(p.config.PrivateRoot)(ctx, in.Plan.Fence)
				held := busy.owner != ""
				if run.service != nil {
					held = run.service.busy.bootstrapHeld(in.Plan.Fence)
					if prep != nil && run.service.busy.bootstrapHeld(prep) {
						return errResidue
					}
				}
				if err != nil || !saved.Report.Residue || !saved.Report.EffectUncertain || !held {
					return errResidue
				}
				if a.Policy.Cold {
					builds++
					prep = in.Plan.Fence
					if in.Plan.Manifest.Tool != nil ||
						in.Plan.Manifest.InstalledTreeSha256 != p.access.Policy.BuildInput {
						return errResidue
					}
					if name == "restart-during-build" {
						return ErrLinkLost
					}
					p.access.Policy.Cold = false
					p.access.Policy.Tool = kit.tool
					return nil
				}
				deliveries++
				hit, err := CachedExport(ctx, &owner)
				if err != nil || hit != (name == "verified-hit") {
					return errTool
				}
				if !hit {
					if err := PublishExport(ctx, &owner); err != nil {
						return err
					}
				}
				switch name {
				case "lost-acknowledgement":
					return ErrLinkLost
				case "cancellation":
					cancel()
				case "changed-destination":
					p.access.Endpoint.Worker.Name = "substitute"
				case "changed-digest":
					p.access.Policy.Tool.ClosureSHA256 = fixtureHash("changed")
				}
				return nil
			}
			binder := fleet.LocalBinder{}
			source := func(context.Context, fleet.Binding) (Builder, error) {
				return NewBuilder(SourceConfig{Binder: binder, Snapshots: fleet.LocalResolver{}}), nil
			}
			var err error
			p.controller, err = NewManagedExecutor(p.config, binder, source)
			p.check(err)
			if builds+deliveries+len(p.manager.groups) != 0 {
				t.Fatal("early effects")
			}
			t.Log("before grant use: preparations=0 deliveries=0 launches=0")
			if name == "withheld-ruling" {
				p.exec.Grant.Ruling = nil
			}
			if name == "revoked-ruling" {
				p.controller.cfg.Bootstrap.Busy = revokingBusy{
					busy,
					func() { p.exec.Grant.Ruling.RecordId = "revoked" },
				}
			}
			if name == "cold-transfer" || name == "verified-hit" {
				p.exercise(t, "execution", func() { p.check(p.finishCommand(ctx)) })
				if run.service.busy.bootstrapHeld(p.loadOwner().Plan.Fence) {
					t.Fatal("launch marker retained")
				}
				sourceHash, measureErr := MeasureClosure(ctx, kit.tool.LockedSource, kit.tool)
				p.check(measureErr)
				installed, measureErr := MeasureClosure(ctx, owner.LockedSource, owner)
				p.check(measureErr)
				if sourceHash != installed || installed != kit.tool.ClosureSHA256 ||
					kit.tool.LockedSource == owner.LockedSource ||
					deliveries != 1 ||
					(name == "cold-transfer" && builds != 1) ||
					(name == "verified-hit" && builds != 0) ||
					len(p.manager.groups) != 1 ||
					busy.owner != "" {
					t.Fatal("unverified launch or residue")
				}
				t.Logf(
					"source=%s installed=%s preparations=%d deliveries=%d launches=1 owned residue=0",
					sourceHash,
					installed,
					builds,
					deliveries,
				)
				return
			}
			_, err = p.controller.Execute(ctx, p.exec)
			if err == nil || len(p.manager.groups) != 0 {
				t.Fatal("unauthorized execution")
			}
			if name == "withheld-ruling" || name == "revoked-ruling" {
				if builds+deliveries != 0 {
					t.Fatal("effects after refusal")
				}
				t.Logf("preparations=0 deliveries=0 launches=0 owned residue=%t", busy.owner != "")
				return
			}
			wantBuilds, wantDeliveries := 0, 1
			if name == "restart-during-build" {
				wantBuilds, wantDeliveries = 1, 0
			}
			if builds != wantBuilds || deliveries != wantDeliveries || busy.owner == "" {
				t.Fatalf("lost staging custody builds=%d deliveries=%d err=%v", builds, deliveries, err)
			}
			p.restartController(t)
			report, err := p.controller.ReadReceipt(t.Context(), p.key)
			p.check(err)
			if !report.Residue || !report.EffectUncertain {
				t.Fatal("ambiguous effect cleared")
			}
			prior := deliveries
			if _, err = p.controller.Execute(t.Context(), p.exec); err == nil {
				t.Fatal("recreated intent")
			}
			report, err = p.controller.Reconcile(t.Context(), p.key, nil)
			p.sessions.Wait()
			if busy.owner == "" && (err != nil || report.Residue || !report.Cleanup.GetBusyReleased()) {
				t.Fatalf("marker cleared without cleanup proof: %v %+v", err, report)
			}
			if err == nil && busy.owner != "" || builds != wantBuilds || deliveries != prior ||
				len(p.manager.groups) != 0 {
				t.Fatalf("recovery replay or unproved cleanup: %v", err)
			}
			t.Logf(
				"restart: preparations=%d deliveries=%d launches=0 uncertain residue before recovery=true remaining owned residue=%t",
				builds,
				deliveries,
				busy.owner != "",
			)
		})
	}
}

type revokingBusy struct {
	Busy
	revoke func()
}

func (b revokingBusy) Acquire(ctx context.Context, f *wire.Fence, id string) error {
	if err := b.Busy.Acquire(ctx, f, id); err != nil {
		return errors.Join(err, errResidue)
	}
	b.revoke()
	return nil
}

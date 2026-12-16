package fleettransport

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// TestFleetR9_ReviewedColdFrame drives the real owner authority with the frames
// a cold bootstrap actually sends: the fenced Inspect that protects bootstrap
// custody, and any launch-shaped frame against the preparation fence.
func TestFleetR9_ReviewedColdFrame(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("approved-preparation-inspect-admitted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		if err := c.admit(); err != nil {
			t.Fatalf("approved cold preparation refused on its inspect frame: %v", err)
		}
	})

	t.Run("approved-preparation-launch-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		frame := &wire.Frame{
			Version:   ProtocolVersion,
			Fence:     c.fence,
			Operation: &wire.Frame_Launch{Launch: &wire.Launch{}},
		}
		if _, err := c.auth.Authorize(t.Context(), frame); err == nil {
			t.Fatal("launch frame admitted against a reviewed preparation manifest")
		}
	})

	t.Run("stale-preparation-replayed-after-promotion-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		prep := coldPreparation(t, c)
		prepFence := c.fence
		c.intent, c.fence = prep, prep.Plan.Fence
		c.access.Policy.Cold, c.access.Policy.BuildInput = false, ""
		if err := c.admit(); err != nil {
			t.Fatalf("promoted final plan refused: %v", err)
		}
		c.fence = prepFence
		if err := c.admit(); err == nil {
			t.Fatal("stale preparation fence replayed after promotion was admitted")
		}
	})
}

// reviewedBindingOf derives the approved binding and permission of this run's
// own attempt from its ordinary build, as newReviewedOwnerCase does. The
// approval comes from the build, never from the owner under test.
func reviewedBindingOf(t *testing.T, p *paperRun) (*ReviewedBinding, ReviewedPermission) {
	t.Helper()
	ctx := t.Context()
	grant := p.exec.Grant
	builder := NewBuilder(SourceConfig{Binder: fleet.LocalBinder{}, Snapshots: fleet.LocalResolver{}})
	ordinary, blobs, err := builder.Build(ctx, p.exec, p.access)
	p.check(err)
	p.check(blobs.Close())
	source, err := reviewedSourceOf(ordinary.Manifest)
	p.check(err)
	outputs := make([]ReviewedOutput, 0, len(ordinary.Manifest.GetOutputs().GetOutputs()))
	for i, out := range ordinary.Manifest.GetOutputs().GetOutputs() {
		outputs = append(outputs, ReviewedOutput{
			Path:     out.GetPath(),
			Required: out.GetRequired(),
			Delivery: out.GetDelivery(),
			Private:  fmt.Sprintf("members/out-%d", i),
			MaxBytes: 4096,
		})
	}
	tool := p.access.Policy.Tool
	binding := &ReviewedBinding{
		Version:    ReviewedVersion,
		Source:     source,
		Candidate:  strings.Repeat("4", 40),
		Proof:      3,
		Deployment: "deploy-7",
		Reporter:   strings.Repeat("c", 64),
		Selection:  strings.Repeat("e", 64),
		Request: ReviewedRequest{
			RequestID: grant.Request.GetRequestId(),
			AttemptID: grant.Attempt.GetRecordId(),
			Message:   proto.CloneOf(grant.Request),
			Recipe:    reviewedRecipe(),
		},
		Tool:    ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256},
		Outputs: outputs,
	}
	return binding, reviewedPermissionOf(t, binding)
}

// TestFleetR9_ReviewedColdTransfer drives a reviewed cold bootstrap through the
// production path: the managed executor's prepareTools, create, Bootstrap.Ensure
// (the real OwnerService, whose Inspect reads the journal through the
// controller's evidence source and JournalController.boundEvidence) and stage.
// The approved preparation is staged once, promoted to the final reviewed plan,
// and the final plan is delivered once. Every stage requires the approved pair.
func TestFleetR9_ReviewedColdTransfer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	kit.execution.Binding.Checkout.Comparison = kit.base
	run := installedRun(t, kit, false)
	p := run.paperRun
	p.exec.Source.Gate = &wire.Gate{StepBase: p.base, Report: "report"}
	binding, perm := reviewedBindingOf(t, p)
	p.exec.Reviewed = binding
	p.access.Reviewed, p.access.Policy.Reviewed, p.access.Policy.ReviewedPermission = &perm, binding, &perm
	// The owner's Site answers from the run's policy, not from the access's.
	p.policy.Reviewed, p.policy.ReviewedPermission = binding, &perm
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
	p.access.Policy.Cold = true
	p.access.Policy.BuildInput = coldInput()
	p.access.Policy.Tool.ClosureSHA256 = ""
	p.policy.BuildInput = coldInput()
	builds, deliveries := 0, 0
	p.config.Stage = func(ctx context.Context, in Intent, a Access) error {
		saved, err := ManagedIntent(p.config.PrivateRoot)(ctx, in.Plan.Fence)
		if err != nil || !saved.Report.Residue || !saved.Report.EffectUncertain ||
			!run.service.busy.bootstrapHeld(in.Plan.Fence) {
			return errResidue
		}
		if a.Policy.Cold {
			builds++
			if in.Plan.Manifest.Tool != nil || in.Plan.Manifest.InstalledTreeSha256 != coldInput() ||
				a.Reviewed == nil || a.Policy.Reviewed == nil {
				return errResidue
			}
			p.access.Policy.Cold = false
			p.access.Policy.Tool = kit.tool
			return nil
		}
		deliveries++
		hit, err := CachedExport(ctx, &owner)
		if err != nil || hit {
			return errTool
		}
		return PublishExport(ctx, &owner)
	}
	run.start(t)
	binder := fleet.LocalBinder{}
	source := func(context.Context, fleet.Binding) (Builder, error) {
		return NewBuilder(SourceConfig{Binder: binder, Snapshots: fleet.LocalResolver{}}), nil
	}
	var err error
	p.controller, err = NewManagedExecutor(p.config, binder, source)
	p.check(err)
	report, err := p.controller.Execute(ctx, p.exec)
	p.sessions.Wait()
	if err != nil || report.Residue || report.EffectUncertain || !report.Cleanup.GetBusyReleased() ||
		busy.owner != "" {
		t.Fatalf("reviewed cold transfer refused or left residue: err=%v report=%+v", err, report)
	}
	if builds != 1 || deliveries != 1 {
		t.Fatalf("preparations=%d deliveries=%d, want 1 and 1", builds, deliveries)
	}
	sourceHash, err := MeasureClosure(ctx, kit.tool.LockedSource, kit.tool)
	p.check(err)
	installed, err := MeasureClosure(ctx, owner.LockedSource, owner)
	p.check(err)
	if sourceHash != installed || installed != kit.tool.ClosureSHA256 || kit.tool.LockedSource == owner.LockedSource {
		t.Fatal("delivered tool is not the approved closure")
	}
	t.Logf(
		"preparations=%d deliveries=%d owned residue=0 source=%s installed=%s",
		builds,
		deliveries,
		sourceHash,
		installed,
	)
}

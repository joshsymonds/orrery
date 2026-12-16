package fleettransport

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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

// coldReporter is the approved reporter of the cold fixture. Like the isolation
// reporter it reads its request from stdin, writes its result to stdout and
// diagnostics to stderr, and reports on fd 3. Its one approved output is the
// member that binds the approved core.dump.
const coldReporter = `#!/bin/sh
set -eu
printf '{"child-pid":%s}\n' "$$" >&3
trap 'printf "{\"exit-code\":%s}\n" "$?" >&3' EXIT
IFS= read -r -d '' request || :
printf '%s' "$request"
printf 'core-bytes' > "$ORRERY_REPORTS/members/out-0"
`

// reviewedServices is the test's process boundary for the reviewed layout. The
// reporter's /reports/members is bound to a host directory, and its
// ORRERY_REPORTS is the host reports root that holds it. Its working directory
// is the approved tree, as the sandbox's chdir names it.
type reviewedServices struct{ *runtimeServices }

func (m reviewedServices) open(ref groupRef) (processGroup, error) {
	group, err := m.runtimeServices.open(ref)
	if err != nil {
		return group, err
	}
	attach := group.attach
	group.attach = func(cmd *exec.Cmd) {
		members := ""
		for i := 1; i < len(cmd.Args); i++ {
			if cmd.Args[i] == reviewedReports {
				members = cmd.Args[i-1]
			}
		}
		for i := 0; i+2 < len(cmd.Args); i++ {
			if cmd.Args[i] == "--setenv" && cmd.Args[i+1] == "ORRERY_REPORTS" {
				cmd.Args[i+2] = filepath.Dir(members)
			}
		}
		dir := chdirSource(cmd.Args)
		attach(cmd)
		if dir != "" {
			cmd.Dir = dir
		}
	}
	return group, nil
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
			// The reporter's logical recipe, as the isolation layer translates it.
			Recipe: []byte(isoRecipe),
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
// The final plan launches exactly one reviewed runtime entry, never an ordinary
// one. Its reporter exits 0, and its result is committed, collected and cleaned.
func TestFleetR9_ReviewedColdTransfer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	runtimeWrite(t, filepath.Join(kit.tool.LockedSource, "bin/fixture"), coldReporter, 0o755)
	closure, err := MeasureClosure(t.Context(), kit.tool.LockedSource, kit.tool)
	if err != nil {
		t.Fatal(err)
	}
	kit.tool.ClosureSHA256 = closure
	kit.execution.Binding.Checkout.Comparison = kit.base
	run := installedRun(t, kit, false)
	p := run.paperRun
	p.exec.Source.Gate = &wire.Gate{StepBase: p.base, Report: "report"}
	binding, perm := reviewedBindingOf(t, p)
	p.exec.Reviewed = binding
	p.access.Reviewed, p.access.Policy.Reviewed, p.access.Policy.ReviewedPermission = &perm, binding, &perm
	// The Site releases the cold fixture's output ceiling, declared independently.
	p.access.Policy.ReviewedOutputs = coldReleasedOutputs()
	// The owner's Site answers from the run's policy, not from the access's.
	p.policy.Reviewed, p.policy.ReviewedPermission = binding, &perm
	p.policy.ReviewedOutputs = coldReleasedOutputs()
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
	// The real ScopeRuntime serves the launch; the recorder only counts the entries it receives.
	scopes, ok := p.destination.Runtime.(*ScopeRuntime)
	if !ok {
		t.Fatal("missing scope runtime")
	}
	scopes.manager = reviewedServices{p.manager.runtimeServices}
	runtime := &rebuiltLaunch{reviewedRecorder: &reviewedRecorder{ScopeRuntime: scopes}, want: binding}
	p.destination.Runtime = runtime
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
	if len(runtime.calls) != 1 || runtime.ordinary != 0 {
		t.Fatalf("reviewed runtime entries=%d ordinary=%d, want 1 and 0", len(runtime.calls), runtime.ordinary)
	}
	if len(runtime.exact) != 1 || !runtime.exact[0] {
		t.Fatalf("launched install did not carry the binding rebuilt from verified input: %v", runtime.exact)
	}
	if report.Reason != wire.Reason_REASON_UNSPECIFIED || report.ResultID == "" ||
		report.Collection.GetCommittedResultId() != report.ResultID {
		t.Fatalf("reviewed cold reporter not collected: reason=%v status=%v resultID=%q collection=%v",
			report.Reason, report.Status, report.ResultID, report.Collection)
	}
	commit, err := p.controller.ReadResult(ctx, p.key)
	p.check(err)
	if commit.Result.GetResult().GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED ||
		commit.Result.GetResult().GetExitStatus() != 0 {
		t.Fatalf("reviewed reporter did not exit successfully: %v", commit.Result.GetResult())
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

// coldReleasedOutputs is the output ceiling the Site releases for the cold
// fixture, declared from the fixture's own profile, not from any binding. The
// profile in source_test.go declares paths ["report"], max_bytes 4096, and the
// fixture's replacement adds "core.dump" to the paths and sets return="return"
// and dump="return". The profile names no required output, so none is required.
// Members are numbered in the declared path order, report first. The approved
// binding must be reconstructed to match this independent statement exactly.
func coldReleasedOutputs() []ReviewedOutput {
	return []ReviewedOutput{
		{
			Path:     "report",
			Required: false,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/out-0",
			MaxBytes: 4096,
		},
		{
			Path:     "core.dump",
			Required: false,
			Delivery: wire.Delivery_DELIVERY_RETURN,
			Private:  "members/out-1",
			MaxBytes: 4096,
		},
	}
}

// rebuiltLaunch records, for each reviewed launch, whether the installed
// workspace carries exactly the approved binding the destination rebuilt.
type rebuiltLaunch struct {
	*reviewedRecorder
	want  *ReviewedBinding
	exact []bool
}

func (r *rebuiltLaunch) StartReviewed(
	ctx context.Context,
	scope Scope,
	installed Installed,
	env Environment,
	streams Streams,
	attempt reviewedAttempt,
) error {
	r.exact = append(r.exact, reviewedBindingEqual(installed.Workspace.Policy.Reviewed, r.want))
	return r.reviewedRecorder.StartReviewed(ctx, scope, installed, env, streams, attempt)
}

// reviewedHandoff is the transfer the controller uploads for the approved final
// plan: the real builder's blobs, plus the exact reviewed blobs the approval names.
func reviewedHandoff(t *testing.T, c *reviewedOwnerCase, policy Policy) (Workspace, sourceBlobs) {
	t.Helper()
	exec := c.p.exec
	exec.Reviewed = c.binding
	plan, blobs, err := c.p.controller.cfg.Builder.Build(t.Context(), exec, c.access)
	c.p.check(err)
	all, ok := blobs.(sourceBlobs)
	if !ok {
		t.Fatal("builder returned blobs that cannot be audited")
	}
	_, exact, err := c.binding.Encoded()
	c.p.check(err)
	for digest, data := range exact {
		all[digest] = data
	}
	perm := c.perm
	return Workspace{Plan: plan, Root: t.TempDir(), Policy: policy, Reviewed: &perm}, all
}

// TestFleetR9_ReviewedInstallHandoff drives the real DestinationAuthority with
// the approved final plan, then hands the policy it authorized to the installer.
// The live handoff must rebuild the approved binding from the verified input and
// the blobs, and refuse every misbinding the recheck or the installer can see.
func TestFleetR9_ReviewedInstallHandoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	// The Site releases the output ceiling of this selection with its permission.
	released := func(c *reviewedOwnerCase) {
		c.access.Policy.ReviewedOutputs = slices.Clone(c.binding.Outputs)
	}

	t.Run("authorized-input-rebuilds-binding-at-install", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		policy, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence))
		if err != nil {
			t.Fatalf("approved attempt refused by owner: %v", err)
		}
		if policy.reviewedInstall == nil {
			t.Fatal("authorized policy carries no verified install input")
		}
		// The destination holds no preloaded binding at install: it must rebuild it.
		policy.Reviewed = nil
		ws, blobs := reviewedHandoff(t, c, policy)
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		if err != nil {
			t.Fatalf("installer refused the authorized handoff: %v", err)
		}
		if !reviewedBindingEqual(installed.Workspace.Policy.Reviewed, c.binding) {
			t.Fatal("rebuilt binding does not equal the approved binding")
		}
	})

	t.Run("authorized-exact-preloaded-binding-kept", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		policy, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence))
		if err != nil {
			t.Fatalf("approved attempt refused by owner: %v", err)
		}
		preloaded := policy.Reviewed
		ws, blobs := reviewedHandoff(t, c, policy)
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		if err != nil {
			t.Fatalf("installer refused the exact preloaded binding: %v", err)
		}
		if installed.Workspace.Policy.Reviewed != preloaded {
			t.Fatal("exact preloaded binding was replaced at install")
		}
	})

	t.Run("recheck-refuses-same-id-changed-request", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		c.auth.Continuity = func() func() bool { return func() bool { return true } }
		first := c.source(nil)
		reads := 0
		c.auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) {
			read, err := first(ctx, key)
			reads++
			if reads > 1 && err == nil {
				read.Intent.Grant.Request = proto.CloneOf(read.Intent.Grant.Request)
				read.Intent.Grant.Request.Argv = append(slices.Clone(read.Intent.Grant.Request.Argv), "--changed")
			}
			return read, err
		}
		if _, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence)); err == nil {
			t.Fatal("authorized a grant whose same-ID request changed between reads")
		}
	})

	t.Run("recheck-refuses-changed-approved-revision", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		c.auth.Continuity = func() func() bool { return func() bool { return true } }
		first := c.source(nil)
		reads := 0
		c.auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) {
			read, err := first(ctx, key)
			reads++
			if reads > 1 && err == nil {
				read.ReviewedRevision = strings.Repeat("9", 40)
			}
			return read, err
		}
		if _, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence)); err == nil {
			t.Fatal("authorized a grant whose approved revision changed between reads")
		}
	})

	t.Run("install-refuses-mapping-mismatch", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		policy, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence))
		if err != nil {
			t.Fatalf("approved attempt refused by owner: %v", err)
		}
		policy.Reviewed = nil
		outputs := slices.Clone(policy.ReviewedOutputs)
		outputs[0].MaxBytes++
		policy.ReviewedOutputs = outputs
		ws, blobs := reviewedHandoff(t, c, policy)
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("installer accepted a released mapping that differs from the approved one")
		}
	})

	t.Run("install-refuses-preloaded-mismatch", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		released(c)
		policy, err := c.auth.Authorize(t.Context(), ownerInspect(c.fence))
		if err != nil {
			t.Fatalf("approved attempt refused by owner: %v", err)
		}
		policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) { b.Deployment = "other-deployment" })
		ws, blobs := reviewedHandoff(t, c, policy)
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("installer accepted a preloaded binding that disagrees with the verified input")
		}
	})
}

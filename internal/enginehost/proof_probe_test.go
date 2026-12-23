package enginehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestDiscoveryLedgerTrace(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	var buf bytes.Buffer
	project.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	project.inventory = make(discoveryResults)
	ctx := probeFor(t.Context(), "inventory")
	first, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = project.Resolve(ctx, auth, req); err != nil {
		t.Fatal(err)
	}
	project.inventory = nil
	req.Requested = first.Actual
	app := ProofApplicability{Resolver: &project}
	if err = app.verifyInputs(probeFor(t.Context(), "after-assessment"), auth, req); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-trimpath")
	if err = app.verifyInputs(probeFor(t.Context(), "consume"), auth, req); err == nil {
		t.Fatal("expected environment drift")
	}
	got := buf.String()
	for _, text := range []string{"reason=inventory", "reason=after-assessment", "match=true", "reason=consume"} {
		if strings.Count(got, text) != 1 {
			t.Fatalf("want one %q in %s", text, got)
		}
	}
	if strings.Contains(got, project.Pin.Repository) || strings.Contains(got, "-trimpath") {
		t.Fatalf("raw input in trace: %s", got)
	}
}

// After capture the authorized store has already bound its own observation
// to the immutable manifest. A later delivery cannot inherit this handoff.
func TestAssessmentInventoryHandoff(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	measured, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	req.Requested = measured.Actual
	chain := proof.ApplicationEvidence{OwnExecution: true, Observation: &proof.Record{Id: "captured"}}
	var buf bytes.Buffer
	project.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	p := ProofApplicability{Resolver: &project}
	ctx := context.WithValue(t.Context(), capturedReports{}, []string{"captured"})
	if err = p.beginAssessment(ctx, auth, req, chain); err != nil || buf.Len() != 0 {
		t.Fatalf("rediscovered immediate own capture: %v %s", err, buf.String())
	}
	t.Setenv("GOFLAGS", "-trimpath")
	if err = p.verifyInputs(ctx, auth, req); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("post-model check missed drift: %v", err)
	}
	if err = p.beginAssessment(t.Context(), auth, req, chain); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("resume missed drift: %v", err)
	}
	chain.OwnExecution = false
	if err = p.beginAssessment(ctx, auth, req, chain); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("peer missed drift: %v", err)
	}
}

func TestReservedInventoryRun(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	ctx := t.Context()
	project.inventory = make(discoveryResults)
	measured, err := project.Resolve(ctx, auth, req)
	if err != nil {
		t.Fatal(err)
	}
	work := proof.RunWork{
		Fence:         proof.Fence{WorkID: "reserved", Generation: 1},
		WardenRequest: "run",
		Source: proof.MemberSet{
			Inputs:    measured,
			Execution: &v1.ProofRecord_Execution{Members: []string{"selected-race"}},
		},
	}
	inv := &RecipeInventory{first: &project}
	launch := project
	launch.inventory = nil
	var buf bytes.Buffer
	launch.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	handoff := inv.launchContext(ctx, auth, work.Fence)
	spec, err := launch.Check(handoff, auth, work)
	if err != nil || buf.Len() != 0 || len(spec.exchange.req.Recheck) == 0 || len(spec.exchange.req.Expected) != 1 {
		t.Fatalf("unexpected launch %v %s", err, buf.String())
	}
	root := filepath.Join(t.TempDir(), "candidate")
	h := hostexec.NewLocal()
	if err = addStepWorktree(ctx, h, project.Pin.Repository, root, req.Receiver.Scope.Candidate); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-trimpath")
	verifyRuntimeDrift(t, spec, root, h)
	for _, mode := range []string{"restarted", "replacement", "fresh", "independent", "changed-request"} {
		cold, next, policy, reviewer := handoff, work, auth, launch
		switch mode {
		case "restarted":
			cold = ctx
		case "replacement":
			next.Generation++
		case "fresh":
			policy.Fresh = true
		case "independent":
			policy.Independent = true
		case "changed-request":
			reviewer.Pin.Authority = "changed"
		}
		buf.Reset()
		if _, err = reviewer.Check(cold, policy, next); !errors.Is(err, proof.ErrStale) || buf.Len() == 0 {
			t.Fatalf("%s: %v %s", mode, err, buf.String())
		}
	}
}

func TestRuntimeCheckUndertaking(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	measured, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	x := &projectExchange{}
	x.req.Recheck = make([]proof.RecipeExpected, 1)
	manifest := measured.Actual
	if !x.snapshot(manifest).atRuntime {
		t.Fatal("reviewed runtime check not recognized")
	}
	for _, in := range manifest.Config {
		if in.Name != proof.RuntimeCheckSeal {
			continue
		}
		in.Provenance = "project file"
		if x.snapshot(manifest).atRuntime {
			t.Fatal("ordinary configuration file mistaken for runtime check")
		}
		in.Provenance = "verified before execution"
		in.Sha256 = sha256Hex("old")
		if x.snapshot(manifest).atRuntime {
			t.Fatal("damaged attestation")
		}
	}
}

package enginehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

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

package enginehost

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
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

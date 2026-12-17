package enginehost

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestFleetR9_ReviewedPrefixIsTheCheckEnvelope pins the trusted envelope the capture guard compares a wrapped launch with. A
// reattached check derives its prefix from its real exchange directory and the reviewed command environment at the pinned base,
// and reattaching to the same directory derives the same prefix again.
func TestFleetR9_ReviewedPrefixIsTheCheckEnvelope(t *testing.T) {
	fixture, req := reducedProject(t)
	project := fixture
	exchange, err := project.exchange(req)
	if err != nil {
		t.Fatal(err)
	}
	const dir = "/state/orrery/proof-run-reattach"
	want := slices.Concat(recipePrefix(dir), []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"})

	check := &physicalCheck{
		spec:        ProofCheck{exchange: &exchange},
		exchangeDir: dir,
		capture:     evidenceCapture{host: hostexec.NewLocal()},
	}
	if err := check.projectPrefix(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(check.spec.Prefix, want) {
		t.Fatalf("reattached prefix %q, want %q", check.spec.Prefix, want)
	}
	check.spec.Prefix = nil
	if err := check.projectPrefix(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(check.spec.Prefix, want) {
		t.Fatalf("second reattach prefix %q, want the same %q", check.spec.Prefix, want)
	}
}

// TestFleetR9_ReattachKeepsTheRecipe pins the recipe across placement and reattach. The producer reads the recipe before any
// placement, and a check that reattaches to its saved exchange directory derives the same recipe, with that saved directory as
// the only part of the concrete envelope that changes. The recipe carries no directory, so a fresh directory is not a substitution.
func TestFleetR9_ReattachKeepsTheRecipe(t *testing.T) {
	fixture, req := reducedProject(t)
	exchange, err := fixture.exchange(req)
	if err != nil {
		t.Fatal(err)
	}
	host := hostexec.NewLocal()
	argv := exchange.req.Manifest.GetArgv()
	before, err := exchange.recipeLaunch(t.Context(), host)
	if err != nil {
		t.Fatalf("producer recipe before placement: %v", err)
	}
	const first, second = "/state/orrery/proof-run-first", "/state/orrery/proof-run-second"
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	if want := reviewedRecipeLaunch(exchange.req.Pin.Base, env, argv); before != want {
		t.Fatalf("producer recipe %q, want the pinned base, reviewed environment and approved argv %q", before, want)
	}

	check := &physicalCheck{
		spec:        ProofCheck{exchange: &exchange},
		exchangeDir: first,
		capture:     evidenceCapture{host: host},
	}
	if err := check.projectPrefix(t.Context()); err != nil {
		t.Fatal(err)
	}
	if check.recipe != before {
		t.Fatalf("check recipe %q at placement, want the producer's %q", check.recipe, before)
	}
	if want := slices.Concat(
		recipePrefix(first),
		env,
		argv,
	); !slices.Equal(
		slices.Concat(check.spec.Prefix, argv),
		want,
	) {
		t.Fatalf("concrete envelope %q, want %q", slices.Concat(check.spec.Prefix, argv), want)
	}

	// A reattach to a different saved directory keeps the recipe and binds the concrete envelope to that directory.
	check.exchangeDir, check.spec.Prefix, check.recipe = second, nil, ""
	if err := check.projectPrefix(t.Context()); err != nil {
		t.Fatal(err)
	}
	if check.recipe != before {
		t.Fatalf("reattached recipe %q, want the same %q", check.recipe, before)
	}
	if want := slices.Concat(
		recipePrefix(second),
		env,
		argv,
	); !slices.Equal(
		slices.Concat(check.spec.Prefix, argv),
		want,
	) {
		t.Fatalf("reattached envelope %q, want %q", slices.Concat(check.spec.Prefix, argv), want)
	}
}

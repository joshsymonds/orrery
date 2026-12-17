package enginehost

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// TestFleetR9_ReviewedLaunchIsTheStrictWrapperOfArgv pins what a reviewed launch may be. The trusted envelope is the exchange
// wrapper and the reviewed environment over the approved argv, derived by the physical check. A launch matches only that
// envelope word for word: any other shell, recipe token, substituted argv, inserted word or trailing word is refused, and so
// is the bare argv of a wrapped check.
func TestFleetR9_ReviewedLaunchIsTheStrictWrapperOfArgv(t *testing.T) {
	const dir = "/state/orrery/proof-run-588424174"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	envelope := slices.Concat(recipePrefix(dir), env, argv)
	noEnvironment := slices.Concat(recipePrefix(dir), argv)

	withWord := func(i int, word string) []string {
		out := slices.Clone(envelope)
		out[i] = word
		return out
	}
	substituted := slices.Concat(
		recipePrefix(dir),
		env,
		[]string{"go", "run", "./scripts/proofproject", "run", "other"},
	)

	cases := []struct {
		name     string
		launch   []string
		expected []string
		want     bool
	}{
		{"reviewed envelope of argv", envelope, envelope, true},
		{"trusted envelope with no environment", noEnvironment, noEnvironment, true},
		{"reviewed environment absent from the trusted envelope", envelope, noEnvironment, false},
		{"bare argv against a wrapped envelope", argv, envelope, false},
		{"substituted argv under the wrapper", substituted, envelope, false},
		{"other shell flags", withWord(1, "-c"), envelope, false},
		{"other recipe token", withWord(3, "reporter"), envelope, false},
		{"trailing word after argv", slices.Concat(envelope, []string{"-expected-origin"}), envelope, false},
		{"empty launch", nil, envelope, false},
		{"no trusted envelope", envelope, nil, false},
		{"empty launch and no envelope", nil, nil, false},
	}
	for _, tc := range cases {
		if got := reviewedLaunchMatches(tc.launch, tc.expected); got != tc.want {
			t.Errorf("%s: reviewedLaunchMatches = %v, want %v for launch %q", tc.name, got, tc.want, tc.launch)
		}
	}
}

// TestFleetR9_WrappedCaptureLaunchIsItsEnvelopeOnly pins the capture guard. A wrapped reviewed proof launches exactly its trusted
// envelope and never its bare argv, and a capture that is not wrapped launches exactly its argv.
func TestFleetR9_WrappedCaptureLaunchIsItsEnvelopeOnly(t *testing.T) {
	const dir = "/state/orrery/proof-run-7"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	envelope := slices.Concat(recipePrefix(dir), []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}, argv)
	evil := slices.Concat(recipePrefix(dir), []string{"/tmp/evil", "PROJECT_RECIPE_ENV=reviewed"}, argv)

	cases := []struct {
		name string
		inv  FleetInvocation
		want bool
	}{
		{
			"wrapped launch is its trusted envelope",
			FleetInvocation{Argv: argv, Launch: envelope, proofWrapped: true, proofLaunch: envelope},
			true,
		},
		{
			"wrapped launch is bare argv",
			FleetInvocation{Argv: argv, Launch: argv, proofWrapped: true, proofLaunch: envelope},
			false,
		},
		{
			"wrapped launch has an inserted executable",
			FleetInvocation{Argv: argv, Launch: evil, proofWrapped: true, proofLaunch: envelope},
			false,
		},
		{
			"wrapped check with no trusted envelope",
			FleetInvocation{Argv: argv, Launch: argv, proofWrapped: true},
			false,
		},
		{
			"wrapped check with no trusted envelope and the envelope",
			FleetInvocation{Argv: argv, Launch: envelope, proofWrapped: true},
			false,
		},
		{"unwrapped launch equals argv", FleetInvocation{Argv: argv, Launch: argv}, true},
		{"unwrapped launch differs from argv", FleetInvocation{Argv: argv, Launch: envelope}, false},
	}
	for _, tc := range cases {
		if got := reviewedCaptureLaunched(tc.inv); got != tc.want {
			t.Errorf("%s: reviewedCaptureLaunched = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestFleetR9_RecipeIdentityIsStableAcrossPlacement pins the identity a reviewed proof is approved under. The recipe is the
// pinned base, the reviewed environment read at that base and the approved argv. It names no exchange directory, which a check
// creates only at placement, so the identity is one value before placement, after it and on reattach.
func TestFleetR9_RecipeIdentityIsStableAcrossPlacement(t *testing.T) {
	const base = "1111111111111111111111111111111111111111"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	want := reviewedRecipeLaunch(base, env, argv)
	if want == "" || want != reviewedRecipeLaunch(base, slices.Clone(env), slices.Clone(argv)) {
		t.Fatal("the same pinned base, environment and argv must have one recipe identity")
	}
	cases := []struct {
		name string
		got  string
	}{
		{"other pinned base", reviewedRecipeLaunch("2222222222222222222222222222222222222222", env, argv)},
		{
			"other environment word",
			reviewedRecipeLaunch(base, []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=other"}, argv),
		},
		{"environment absent", reviewedRecipeLaunch(base, nil, argv)},
		{
			"substituted argv",
			reviewedRecipeLaunch(base, env, []string{"go", "run", "./scripts/proofproject", "run", "other"}),
		},
		{"inserted executable", reviewedRecipeLaunch(base, slices.Concat([]string{"/tmp/evil"}, env), argv)},
		{
			"word moved across the environment and argv",
			reviewedRecipeLaunch(base, env[:1], slices.Concat(env[1:], argv)),
		},
	}
	for _, tc := range cases {
		if tc.got == want {
			t.Errorf("%s: recipe identity equals the reviewed identity, want a different one", tc.name)
		}
	}
}

// TestFleetR9_WrappedObservationIsItsRecipe pins what the candidate observes of a wrapped reviewed proof. Its launch identity is
// the stable recipe its trusted check derived, not the bare argv and not the concrete envelope with its exchange directory. A
// wrapped occurrence with no derived recipe is refused.
func TestFleetR9_WrappedObservationIsItsRecipe(t *testing.T) {
	const dir = "/state/orrery/proof-run-588424174"
	const base = "1111111111111111111111111111111111111111"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	recipe := reviewedRecipeLaunch(base, env, argv)
	envelope := slices.Concat(recipePrefix(dir), env, argv)
	in := FleetInputs{Selection: fleet.Selection{Repository: "repo", CodeCommit: "rev"}}
	wrapped := FleetInvocation{
		ID: "run-1", Repository: "repo", Revision: "rev", Argv: argv, Launch: envelope,
		proofWrapped: true, proofLaunch: envelope, proofRecipe: recipe,
	}

	observed, err := reviewedObserved(wrapped, in, time.Unix(1, 0))
	if err != nil {
		t.Fatalf("wrapped observation: %v", err)
	}
	if observed.Launch.Launch != recipe {
		t.Fatalf("wrapped observation launch %q, want the recipe identity %q", observed.Launch.Launch, recipe)
	}
	if got, want := observed.Launch.Candidate, "rev"; got != want || !slices.Equal(observed.Launch.Argv, argv) {
		t.Fatalf("wrapped observation launch %+v, want candidate %q and the approved argv", observed.Launch, want)
	}

	unrecipe := wrapped
	unrecipe.proofRecipe = ""
	if _, err := reviewedObserved(unrecipe, in, time.Unix(1, 0)); !errors.Is(err, ErrReviewedAuthority) {
		t.Fatalf("wrapped occurrence with no derived recipe: err=%v, want ErrReviewedAuthority", err)
	}
}

// TestFleetR9_SubstitutedRecipeIsRefused pins the refusal on substitution. A reopened selector whose recipe names another
// environment or argv is not the occurrence the candidate observes, so matchReviewed refuses it.
func TestFleetR9_SubstitutedRecipeIsRefused(t *testing.T) {
	const base = "1111111111111111111111111111111111111111"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	opened := ReviewedSelector{
		Identity: ReviewedIdentity{Request: "q", Capture: "c", Arrival: "a", Selection: "s", Environment: "e"},
		Launch:   ReviewedLaunch{Candidate: "rev", Argv: argv, Launch: reviewedRecipeLaunch(base, env, argv)},
	}
	substituted := []struct {
		name   string
		launch string
	}{
		{"substituted environment", reviewedRecipeLaunch(base, []string{"/tmp/evil"}, argv)},
		{"substituted pinned base", reviewedRecipeLaunch("2222222222222222222222222222222222222222", env, argv)},
	}
	for _, tc := range substituted {
		observed := opened
		observed.Launch.Launch = tc.launch
		if err := matchReviewed(opened, observed); !errors.Is(err, ErrReviewedSubstitution) {
			t.Errorf("%s: matchReviewed = %v, want ErrReviewedSubstitution", tc.name, err)
		}
	}
	if err := matchReviewed(opened, opened); err != nil {
		t.Fatalf("the reserved recipe refused itself: %v", err)
	}
}

// TestFleetR9_PreplacementMetadataIsNotAnExecutableLaunch pins when a reserved proof may be verified without its envelope. Only the
// producer's reservation before placement is metadata: it names the stable recipe and the approved argv, carries no envelope and is
// never launched. An actual capture with no envelope, a placed envelope, or a recipe-less occurrence is not metadata.
func TestFleetR9_PreplacementMetadataIsNotAnExecutableLaunch(t *testing.T) {
	const dir = "/state/orrery/proof-run-7"
	const base = "1111111111111111111111111111111111111111"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	env := []string{"/usr/bin/env", "PROJECT_RECIPE_ENV=reviewed"}
	recipe := reviewedRecipeLaunch(base, env, argv)
	envelope := slices.Concat(recipePrefix(dir), env, argv)

	cases := []struct {
		name string
		inv  FleetInvocation
		want bool
	}{
		{"reserved metadata before placement", FleetInvocation{
			Argv: argv, Launch: argv, proofWrapped: true, proofRecipe: recipe, proofMetadata: true,
		}, true},
		{"reserved metadata with no recipe", FleetInvocation{
			Argv: argv, Launch: argv, proofWrapped: true, proofMetadata: true,
		}, false},
		{
			"reserved metadata carrying an envelope",
			FleetInvocation{
				Argv:          argv,
				Launch:        envelope,
				proofWrapped:  true,
				proofRecipe:   recipe,
				proofLaunch:   envelope,
				proofMetadata: true,
			},
			false,
		},
		{"reserved metadata that is not wrapped", FleetInvocation{
			Argv: argv, Launch: argv, proofRecipe: recipe, proofMetadata: true,
		}, false},
		{"actual capture with no envelope and no metadata", FleetInvocation{
			Argv: argv, Launch: argv, proofWrapped: true, proofRecipe: recipe,
		}, false},
	}
	for _, tc := range cases {
		if got := reviewedMetadataVerified(tc.inv); got != tc.want {
			t.Errorf("%s: reviewedMetadataVerified = %v, want %v", tc.name, got, tc.want)
		}
	}
}

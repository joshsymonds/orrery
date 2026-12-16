package enginehost

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// TestFleetR9_ManagedEmptySelection guards a managed reviewed return of an empty selection. The reviewer's sealed wire
// manifest carries one synthetic gap for its changed-paths row, and the verified report echoes that gap. Only the echoed
// synthetic gap is dropped from the observation, and only for the verified empty selection. Every other gap stays, and the
// strict report checks still refuse a return that does not match the reviewed manifest.
func TestFleetR9_ManagedEmptySelection(t *testing.T) {
	const genuine = "candidate declaration differs from reviewed pin"

	t.Run("echoed synthetic gap dropped, genuine gap kept", func(t *testing.T) {
		check := managedEmptyCheck(t, []string{syntheticSelectionGap, genuine}, nil)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("managed empty selection: %v", err)
		}
		if !slices.Equal(obs.Coverage.Gaps, []string{genuine}) {
			t.Fatalf("observation gaps %q, want only the genuine gap", obs.Coverage.Gaps)
		}
	})

	t.Run("clean empty selection observes no gaps", func(t *testing.T) {
		check := managedEmptyCheck(t, []string{syntheticSelectionGap}, nil)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("managed clean empty selection: %v", err)
		}
		if len(obs.Coverage.Gaps) != 0 {
			t.Fatalf("observation gaps %q, want none", obs.Coverage.Gaps)
		}
	})

	t.Run("repeated synthetic gap keeps the second", func(t *testing.T) {
		check := managedEmptyCheck(t, []string{syntheticSelectionGap, syntheticSelectionGap}, nil)
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("managed repeated synthetic gap: %v", err)
		}
		if !slices.Equal(obs.Coverage.Gaps, []string{syntheticSelectionGap}) {
			t.Fatalf("observation gaps %q, want one synthetic gap", obs.Coverage.Gaps)
		}
	})

	t.Run("selection that is not empty keeps the echoed gap", func(t *testing.T) {
		check := managedEmptyCheck(t, []string{syntheticSelectionGap, genuine}, nil)
		check.spec.exchange.emptySelection = false
		obs := reviewedObservation()
		if err := check.projectObservation(t.Context(), obs); err != nil {
			t.Fatalf("managed nonempty selection: %v", err)
		}
		if !slices.Equal(obs.Coverage.Gaps, []string{syntheticSelectionGap, genuine}) {
			t.Fatalf("observation gaps %q, want the echoed gap kept", obs.Coverage.Gaps)
		}
	})

	t.Run("strict report checks still refuse", func(t *testing.T) {
		tests := []struct {
			name string
			edit func(*proof.RecipeResult)
		}{
			{
				name: "report basis differs from the reviewed base",
				edit: func(r *proof.RecipeResult) { r.Observation.Coverage.Basis = "other-base" },
			},
			{
				name: "returned manifest differs from the reviewed manifest",
				edit: func(r *proof.RecipeResult) {
					r.Manifest = proto.CloneOf(r.Manifest)
					r.Manifest.Digest = "tampered"
				},
			},
			{
				name: "report manifest id differs from the reviewed digest",
				edit: func(r *proof.RecipeResult) { r.Observation.ManifestId = "other-manifest" },
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				check := managedEmptyCheck(t, []string{syntheticSelectionGap, genuine}, tt.edit)
				obs := reviewedObservation()
				if err := check.projectObservation(t.Context(), obs); !errors.Is(err, proof.ErrIntegrity) {
					t.Fatalf("err = %v, want integrity", err)
				}
				if slices.Contains(obs.Coverage.Gaps, genuine) {
					t.Fatalf("refused return still observed gaps %q", obs.Coverage.Gaps)
				}
			})
		}
	})
}

// managedEmptyCheck is a managed reviewed check over a verified empty selection. The exchange is the one Check builds
// from a local measure: selection seals the legacy reporter's changed-paths basis into the wire manifest, and measure
// then hands the exchange that wire manifest and its expectations. The return echoes that manifest with the given gaps.
// mutate edits the result before it is encoded.
func managedEmptyCheck(t *testing.T, gaps []string, mutate func(*proof.RecipeResult)) *physicalCheck {
	t.Helper()
	commit := strings.Repeat("1", 40)
	ex, result := legacyEmptyReport(t, commit)
	if _, err := ex.selection(result, result.Manifest.Tree); err != nil {
		t.Fatal(err)
	}
	if !ex.emptySelection {
		t.Fatal("fixture is not a verified empty selection")
	}
	wire := result.Manifest
	ex.req.Manifest = wire
	ex.req.Expected = result.Expected
	ex.req.AttemptID = reviewedAttempt
	_, outputs, files := reviewedReturnFixture(t, "check", func(r *proof.RecipeResult) {
		r.DeclarationSHA256 = ex.req.DeclarationSHA256
		r.Manifest = wire
		r.Expected = ex.req.Expected
		r.Observation.ManifestId = wire.Digest
		r.Observation.Coverage = &v1.ProofRecord_Coverage{Kind: "check", Basis: commit, Gaps: slices.Clone(gaps)}
		if mutate != nil {
			mutate(r)
		}
	})
	check := reviewedCheck(t, "check", outputs, files)
	check.spec.exchange = &ex
	return check
}

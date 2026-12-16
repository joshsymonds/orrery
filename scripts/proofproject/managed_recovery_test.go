package main

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reporterArgv is the exact argv the project reporter uses to run one declared recipe.
func reporterArgv(id string) []string {
	return []string{"go", "run", "./scripts/proofproject", "run", id}
}

// TestManagedRecoveryProfilesMatchReporterRuns reads the real proofs and fleet declarations. A managed return can only be
// authorised for a reporter run whose argv is exactly the argv of one fleet profile, so every declared reporter recipe,
// including go-selected and go-whole, must have one such profile.
func TestManagedRecoveryProfilesMatchReporterRuns(t *testing.T) {
	proofData, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(proofData)
	if err != nil {
		t.Fatal(err)
	}
	fleetData, err := os.ReadFile("../../" + fleet.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	declared, err := fleet.TOMLParser{}.Parse(fleetData)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, recipe := range pin.Effective.Recipes {
		if !slices.Equal(recipe.Argv, reporterArgv(recipe.ID)) {
			continue
		}
		seen[recipe.ID] = true
		t.Run(recipe.ID, func(t *testing.T) {
			var matches []string
			for name, profile := range declared.Profiles {
				if slices.Equal(profile.Argv, recipe.Argv) {
					matches = append(matches, name)
				}
			}
			if len(matches) != 1 {
				t.Fatalf("reporter argv %v matches fleet profiles %v, want exactly one", recipe.Argv, matches)
			}
		})
	}
	for _, id := range []string{"go-selected", "go-whole"} {
		if !seen[id] {
			t.Fatalf("declared reporter recipe %s was not checked", id)
		}
	}
}

// flatMemberName mirrors the reviewed layout's rule for one private member file: a single clean path element with no
// separator, so it can name a file directly beneath the members directory.
func flatMemberName(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.Contains(name, "/")
}

// TestManagedRecoveryGoOutputsAreFlatAndPresent runs the go-selected reporter through the synthetic fixture, which stubs
// every external command. Each output it references must be a flat member file name, and its bytes must exist at the
// referenced location under the artifacts directory with the recorded size and digest.
func TestManagedRecoveryGoOutputsAreFlatAndPresent(t *testing.T) {
	fx := newBatchFixture(t, selectedRecipe, "selected-race")
	obs := fx.run(t)
	wantGo(t, obs, "selected-race", goOK)
	if len(obs.Outputs) == 0 {
		t.Fatal("go-selected referenced no outputs")
	}
	for _, ref := range obs.Outputs {
		t.Run(ref.Kind+"/"+filepath.Base(ref.Name), func(t *testing.T) {
			if !flatMemberName(ref.Name) {
				t.Errorf("output name %q is not a flat member file name", ref.Name)
			}
			data, err := os.ReadFile(filepath.Join(fx.req.Artifacts, ref.Name))
			if err != nil {
				t.Fatalf("referenced bytes missing: %v", err)
			}
			if ref.Size == nil || *ref.Size != int64(len(data)) ||
				ref.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatalf("referenced bytes do not match the recorded size and digest")
			}
		})
	}
}

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// reporterArgv is the exact argv the project reporter uses to run one declared recipe.
func reporterArgv(id string) []string {
	return []string{"go", "run", "./scripts/proofproject", "run", id}
}

// goRecipes are the three Go recipes whose release declarations are reviewed here.
func goRecipes() []string {
	return []string{"go-selected", "go-whole", "go-scans"}
}

// goPhases is the phase each Go recipe runs at, as the reviewed proofs declare it.
func goPhases() map[string]string {
	return map[string]string{
		"go-selected": "check-changed",
		"go-whole":    "check",
		"go-scans":    "check-changed",
	}
}

// releaseDiagnostic is the diagnostic each reviewed recipe produces. It stays local to the producing site.
const releaseDiagnostic = "test-artifacts/diagnostic.dump"

// goRelease is the compact release declaration that flake.nix reads for the Go recipes. Its approved names are explicit
// and independent: they are never derived from the project declarations.
type goRelease struct {
	Version int                        `json:"version"`
	Recipes map[string]goReleaseRecipe `json:"recipes"`
}

type goReleaseRecipe struct {
	Result  string   `json:"result"`
	Members []string `json:"members"`
}

func readPin(t *testing.T) *proof.Pin {
	t.Helper()
	data, err := os.ReadFile("../../" + proof.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolve(data)
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

func readFleet(t *testing.T) fleet.Declaration {
	t.Helper()
	data, err := os.ReadFile("../../" + fleet.DeclarationPath)
	if err != nil {
		t.Fatal(err)
	}
	declared, err := fleet.TOMLParser{}.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return declared
}

func readGoRelease(t *testing.T) goRelease {
	t.Helper()
	data, err := os.ReadFile("../../nix/reviewed-go.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var release goRelease
	if err := dec.Decode(&release); err != nil {
		t.Fatal(err)
	}
	if release.Version != 1 {
		t.Fatalf("release version %d, want 1", release.Version)
	}
	for _, id := range goRecipes() {
		if _, ok := release.Recipes[id]; !ok {
			t.Fatalf("release declares no %s", id)
		}
	}
	return release
}

// fullSchedule is every witness the pin attaches to recipe at phase, in declaration order. A scan reader carries the
// package and expression that discovery gives it. The other members need only the default package.
func fullSchedule(pin *proof.Pin, recipe proof.Recipe, phase string) []Expected {
	byID := map[string]proof.Member{}
	for _, member := range recipe.Members {
		byID[member.ID] = member
	}
	var scheduled []Expected
	for _, o := range pin.Effective.Obligations {
		if o.Recipe != recipe.ID || !slices.Contains(o.Scope.Phases, phase) {
			continue
		}
		for _, w := range o.Witnesses {
			item := Expected{Obligation: o.ID, Member: w.Member, Witness: w.ID, Packages: []string{hostPkg}}
			if recipe.ID == goScans {
				item.Packages = nil
				if pkg, pattern, ok := scanSelector(byID[w.Member]); ok {
					item.Packages, item.Tests = []string{pkg}, []string{pattern}
				}
			}
			scheduled = append(scheduled, item)
		}
	}
	return scheduled
}

// goRealOutputs runs one Go recipe through the synthetic reporter fixture with its full schedule. It returns the logical
// name of every output the reporter publishes, in publication order.
func goRealOutputs(t *testing.T, pin *proof.Pin, id string) []string {
	t.Helper()
	var recipe proof.Recipe
	for _, r := range pin.Effective.Recipes {
		if r.ID == id {
			recipe = r
		}
	}
	if recipe.ID != id {
		t.Fatalf("pin declares no recipe %s", id)
	}
	scheduled := fullSchedule(pin, recipe, goPhases()[id])
	if len(scheduled) == 0 {
		t.Fatalf("no witnesses scheduled for %s at %s", id, goPhases()[id])
	}
	members := make([]string, len(scheduled))
	for i, item := range scheduled {
		members[i] = item.Member
	}
	fx := newBatchFixture(t, id)
	fx.recipe = recipe
	fx.req.Pin = *pin
	fx.req.Phase = goPhases()[id]
	fx.req.Expected = scheduled
	fx.req.Manifest = &v1.ProofRecord_Manifest{Digest: "manifest", Coverage: &v1.ProofRecord_Coverage{Members: members}}
	obs := fx.run(t)
	names := make([]string, 0, len(obs.Outputs))
	for _, ref := range obs.Outputs {
		names = append(names, ref.Name)
	}
	return names
}

// TestManagedRecoveryGoReleaseNamesMatchRealOutputs runs each Go recipe through the synthetic reporter with its full
// schedule. The names it publishes, including prerequisites, .stderr streams, the CPU record, coverage and per-package
// .jsonl streams, must be exactly the names the reviewed release approves for that recipe. A managed return then carries
// every output the reporter produces and nothing else.
func TestManagedRecoveryGoReleaseNamesMatchRealOutputs(t *testing.T) {
	pin := readPin(t)
	release := readGoRelease(t)
	for _, id := range goRecipes() {
		t.Run(id, func(t *testing.T) {
			got := goRealOutputs(t, pin, id)
			want := slices.Clone(release.Recipes[id].Members)
			for _, name := range want {
				if !flatMemberName(name) {
					t.Errorf("approved name %q is not a flat member file name", name)
				}
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("reporter publishes %v\nrelease approves %v", got, want)
			}
		})
	}
}

// TestManagedRecoveryGoProfilesMatchReleaseRules reads the real fleet declaration and the reviewed release. Each Go
// recipe's profile must carry exactly the argv the reporter runs, exactly the result, approved names and diagnostic the
// release declares, and the same authority as the repository profile in every other field.
func TestManagedRecoveryGoProfilesMatchReleaseRules(t *testing.T) {
	declared := readFleet(t)
	release := readGoRelease(t)
	repository, ok := declared.Profiles["repository"]
	if !ok {
		t.Fatal("fleet declares no repository profile")
	}
	for _, id := range goRecipes() {
		t.Run(id, func(t *testing.T) {
			profile, ok := declared.Profiles[id]
			if !ok {
				t.Fatalf("fleet declares no %s profile", id)
			}
			if !slices.Equal(profile.Argv, reporterArgv(id)) {
				t.Fatalf("profile argv %v, want reporter argv %v", profile.Argv, reporterArgv(id))
			}
			recipe := release.Recipes[id]
			want := slices.Concat([]string{recipe.Result}, recipe.Members, []string{releaseDiagnostic})
			got := slices.Clone(profile.Outputs.Paths)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("profile outputs %v\nrelease declares %v", got, want)
			}
			// Same authority as the repository profile: only the argv and the outputs differ.
			authority := profile
			authority.Argv = repository.Argv
			authority.Outputs.Paths = repository.Outputs.Paths
			if !reflect.DeepEqual(authority, repository) {
				t.Fatalf("profile authority differs from the repository profile:\n%+v\n%+v", authority, repository)
			}
		})
	}
}

// TestManagedRecoveryProfilesMatchReporterRuns reads the real proofs and fleet declarations. A managed return can only be
// authorized for a reporter run whose argv is exactly the argv of one fleet profile, so every declared reporter recipe,
// including the Go recipes, must have one such profile.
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
	for _, id := range goRecipes() {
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

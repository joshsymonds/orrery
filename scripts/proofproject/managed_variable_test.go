package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// variableRecipes are the five recipes whose release declarations are reviewed here. Each returns one result and one
// approved member, the reviewed-records-v1 stream, which the per-record checks read separately.
func variableRecipes() []string {
	return []string{"proto", "generated", "web", "android", "claims"}
}

// variableMember is the one approved member each variable recipe returns.
const variableMember = "reviewed-records-v1"

// variableRelease is the compact release declaration that flake.nix reads for the variable recipes. It is independent of
// the project declarations: each recipe's result and approved member are written out here.
type variableRelease struct {
	Version int                              `json:"version"`
	Recipes map[string]variableReleaseRecipe `json:"recipes"`
}

type variableReleaseRecipe struct {
	Result  string   `json:"result"`
	Members []string `json:"members"`
}

func readVariableRelease(t *testing.T) variableRelease {
	t.Helper()
	data, err := os.ReadFile("../../nix/reviewed-variable.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var release variableRelease
	if err := dec.Decode(&release); err != nil {
		t.Fatal(err)
	}
	if release.Version != 1 {
		t.Fatalf("release version %d, want 1", release.Version)
	}
	if len(release.Recipes) != len(variableRecipes()) {
		t.Fatalf("release declares %d recipes, want exactly %v", len(release.Recipes), variableRecipes())
	}
	for _, id := range variableRecipes() {
		recipe, ok := release.Recipes[id]
		if !ok {
			t.Fatalf("release declares no %s", id)
		}
		if recipe.Result != "test-artifacts/"+id+".json" {
			t.Fatalf("%s result %q, want test-artifacts/%s.json", id, recipe.Result, id)
		}
		if !slices.Equal(recipe.Members, []string{variableMember}) {
			t.Fatalf("%s members %v, want exactly [%s]", id, recipe.Members, variableMember)
		}
	}
	return release
}

// TestManagedRecoveryVariableProfilesMatchReleaseRules reads the real fleet declaration and the reviewed variable release.
// Each recipe's profile must carry exactly the reporter argv, then exactly the result, the approved member and the
// diagnostic the release declares, in that order. Its limits and delivery must match the repository profile, and no
// other field may differ from it.
func TestManagedRecoveryVariableProfilesMatchReleaseRules(t *testing.T) {
	declared := readFleet(t)
	release := readVariableRelease(t)
	repository, ok := declared.Profiles["repository"]
	if !ok {
		t.Fatal("fleet declares no repository profile")
	}
	for _, id := range variableRecipes() {
		t.Run(id, func(t *testing.T) {
			profile, ok := declared.Profiles[id]
			if !ok {
				t.Fatalf("fleet declares no %s profile", id)
			}
			if !slices.Equal(profile.Argv, reporterArgv(id)) {
				t.Fatalf("profile argv %v, want reporter argv %v", profile.Argv, reporterArgv(id))
			}
			recipe := release.Recipes[id]
			want := []string{recipe.Result, variableMember, releaseDiagnostic}
			if !slices.Equal(profile.Outputs.Paths, want) {
				t.Fatalf("profile outputs %v, want exactly %v", profile.Outputs.Paths, want)
			}
			if profile.Outputs.MaxBytes != repository.Outputs.MaxBytes {
				t.Fatalf("profile max bytes %d, repository %d", profile.Outputs.MaxBytes, repository.Outputs.MaxBytes)
			}
			if profile.Outputs.Return != fleet.DeliveryReturn || profile.Outputs.Dump != repository.Outputs.Dump {
				t.Fatalf("profile delivery return %q dump %q, want return %q dump %q",
					profile.Outputs.Return, profile.Outputs.Dump, fleet.DeliveryReturn, repository.Outputs.Dump)
			}
			// No other rights: the profile equals the repository profile in every field but its argv and outputs.
			authority := profile
			authority.Argv = repository.Argv
			authority.Outputs.Paths = repository.Outputs.Paths
			if !reflect.DeepEqual(authority, repository) {
				t.Fatalf("profile authority differs from the repository profile:\n%+v\n%+v", authority, repository)
			}
		})
	}
}

// nearMissArgvs are argv vectors one step away from a recipe's reporter argv: a renamed recipe, a trailing character or
// argument, a discover run instead of a reporter run, and a relocated script. None of them may be authorized.
func nearMissArgvs(id string) [][]string {
	base := reporterArgv(id)
	return [][]string{
		slices.Concat(base[:4], []string{id + "s"}),
		slices.Concat(base[:4], []string{id[:len(id)-1]}),
		slices.Concat(base[:4], []string{id + " "}),
		slices.Concat(base, []string{"--"}),
		slices.Concat(base[:3], []string{"discover", id}),
		slices.Concat([]string{"go", "run", "./scripts/proofproject/", "run"}, []string{id}),
	}
}

// TestManagedRecoveryVariableRejectsUnknownAndNearMisses checks that the variable recipes gain no rights beyond their own
// profile. Only the exact reporter argv of each recipe names its profile; a near miss or an unknown recipe matches none.
func TestManagedRecoveryVariableRejectsUnknownAndNearMisses(t *testing.T) {
	declared := readFleet(t)
	readVariableRelease(t)
	for _, id := range variableRecipes() {
		t.Run(id, func(t *testing.T) {
			for _, argv := range nearMissArgvs(id) {
				for name, profile := range declared.Profiles {
					if slices.Equal(profile.Argv, argv) {
						t.Fatalf("near-miss argv %v is authorized by fleet profile %s", argv, name)
					}
				}
			}
			for name, profile := range declared.Profiles {
				if slices.Equal(profile.Argv, reporterArgv(id)) && name != id {
					t.Fatalf("reporter argv of %s is also authorized by profile %s", id, name)
				}
			}
		})
	}
	t.Run("unknown", func(t *testing.T) {
		argv := reporterArgv("variable-unknown")
		for name, profile := range declared.Profiles {
			if slices.Equal(profile.Argv, argv) {
				t.Fatalf("unknown recipe argv %v is authorized by fleet profile %s", argv, name)
			}
		}
		if _, ok := declared.Profiles["variable-unknown"]; ok {
			t.Fatal("fleet declares a profile for an unknown recipe")
		}
	})
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// auxRecipes are the four bounded auxiliary recipes whose release declarations are reviewed here. Each runs one command
// per member, and each command publishes its stdout, stderr and command record under serial names.
func auxRecipes() []string {
	return []string{"cleanup", "alerts", "scripts", "changed-scripts"}
}

// auxPhase is the phase the auxiliary regression schedules. Every witness of these recipes is scheduled at it.
const auxPhase = "check-changed"

// auxKinds are the records one command publishes, in the order the reporter saves them.
func auxKinds() []string {
	return []string{"stdout", "stderr", "command"}
}

// auxRelease is the compact release declaration that flake.nix reads for the auxiliary recipes. It approves each
// recipe's result and command count. The serial names of the records follow from that count.
type auxRelease struct {
	Version int                         `json:"version"`
	Recipes map[string]auxReleaseRecipe `json:"recipes"`
}

type auxReleaseRecipe struct {
	Result   string `json:"result"`
	Commands int    `json:"commands"`
}

// auxRole is the approved name and kind of one record the reporter publishes.
type auxRole struct{ Name, Kind string }

// approvedAux returns the serial names and kinds the release approves for one recipe, in publication order. Each
// command takes three serials: stdout, stderr, then its command record.
func approvedAux(recipe auxReleaseRecipe) []auxRole {
	roles := make([]auxRole, 0, len(auxKinds())*max(recipe.Commands, 0))
	for c := range recipe.Commands {
		for k, kind := range auxKinds() {
			roles = append(roles, auxRole{Name: fmt.Sprintf("%06d-%s", 3*c+k+1, kind), Kind: kind})
		}
	}
	return roles
}

func readAuxRelease(t *testing.T) auxRelease {
	t.Helper()
	data, err := os.ReadFile("../../nix/reviewed-aux.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var release auxRelease
	if err := dec.Decode(&release); err != nil {
		t.Fatal(err)
	}
	if release.Version != 1 {
		t.Fatalf("release version %d, want 1", release.Version)
	}
	for _, id := range auxRecipes() {
		if _, ok := release.Recipes[id]; !ok {
			t.Fatalf("release declares no %s", id)
		}
	}
	return release
}

// auxRecipeFrom returns the pin's declaration of recipe id.
func auxRecipeFrom(t *testing.T, pin *proof.Pin, id string) proof.Recipe {
	t.Helper()
	for _, recipe := range pin.Effective.Recipes {
		if recipe.ID == id {
			return recipe
		}
	}
	t.Fatalf("pin declares no recipe %s", id)
	return proof.Recipe{}
}

// matchingProfileOutputs returns the declared outputs of the one fleet profile that runs recipe id's reporter argv.
func matchingProfileOutputs(t *testing.T, declared fleet.Declaration, id string) []string {
	t.Helper()
	var matches []fleet.Profile
	for _, profile := range declared.Profiles {
		if slices.Equal(profile.Argv, reporterArgv(id)) {
			matches = append(matches, profile)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("reporter argv %v matches %d fleet profiles, want exactly one", reporterArgv(id), len(matches))
	}
	return matches[0].Outputs.Paths
}

// auxRun runs the auxiliary reporter over the synthetic command recorder with the scheduled witnesses. respond decides
// each command's outcome, and nil lets every command succeed.
func auxRun(
	t *testing.T,
	recipe proof.Recipe,
	scheduled []Expected,
	respond func(Command) error,
) (*v1.ProofRecord_Observation, *fixture) {
	t.Helper()
	f := newFixture(t)
	f.Expected = scheduled
	f.respond = respond
	result, err := auxiliary(f.Context(), f.Request, recipe, f.exec)
	if err != nil {
		t.Fatal(err)
	}
	return result.Observation, f
}

// checkAuxRun validates one run. The returned serial outputs must be exactly want, in order, and each must be declared
// by the matching profile. The run must publish one member per scheduled witness and run one command per member.
func checkAuxRun(
	t *testing.T,
	obs *v1.ProofRecord_Observation,
	f *fixture,
	scheduled []Expected,
	want []auxRole,
	profile []string,
) {
	t.Helper()
	got := make([]auxRole, len(obs.Outputs))
	for i, out := range obs.Outputs {
		got[i] = auxRole{Name: out.Name, Kind: out.Kind}
		if !slices.Contains(profile, out.Name) {
			t.Errorf("profile declares no output %s", out.Name)
		}
		f.read(out)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reporter publishes %v\nrelease approves %v", got, want)
	}
	if len(f.calls) != len(scheduled) {
		t.Fatalf("ran %d commands for %d scheduled members", len(f.calls), len(scheduled))
	}
	if len(obs.Members) != len(scheduled) {
		t.Fatalf("reports %d members for %d scheduled witnesses", len(obs.Members), len(scheduled))
	}
	for i, member := range obs.Members {
		if member.Name != scheduled[i].Member {
			t.Fatalf("member %d is %s, want %s", i, member.Name, scheduled[i].Member)
		}
	}
}

// TestManagedRecoveryAuxOutputsMatchReleaseAndProfiles runs each auxiliary recipe through the synthetic reporter with
// its real full schedule, a partial schedule and a command failure. Every returned serial output must be the approved
// name and role for its position, and must be declared by the matching fleet profile.
func TestManagedRecoveryAuxOutputsMatchReleaseAndProfiles(t *testing.T) {
	pin := readPin(t)
	declared := readFleet(t)
	release := readAuxRelease(t)
	for _, id := range auxRecipes() {
		t.Run(id, func(t *testing.T) {
			recipe := auxRecipeFrom(t, pin, id)
			entry := release.Recipes[id]
			approved := approvedAux(entry)
			profile := matchingProfileOutputs(t, declared, id)
			full := fullSchedule(pin, recipe, auxPhase)
			if len(full) != entry.Commands {
				t.Fatalf("schedules %d members, release approves %d commands", len(full), entry.Commands)
			}

			t.Run("full", func(t *testing.T) {
				obs, f := auxRun(t, recipe, full, nil)
				checkAuxRun(t, obs, f, full, approved, profile)
			})

			t.Run("partial", func(t *testing.T) {
				partial := full[:max(len(full)-1, 0)]
				obs, f := auxRun(t, recipe, partial, nil)
				checkAuxRun(t, obs, f, partial, approved[:3*len(partial)], profile)
			})

			t.Run("command_failure", func(t *testing.T) {
				calls := 0
				respond := func(Command) error {
					calls++
					if calls == 1 {
						return recipeExitError(3)
					}
					return nil
				}
				obs, f := auxRun(t, recipe, full, respond)
				checkAuxRun(t, obs, f, full, approved, profile)
				if obs.GetExitCode() != 3 || obs.Members[0].State != failed {
					t.Fatalf("failed command not recorded: exit %d, members %v", obs.GetExitCode(), obs.Members)
				}
				for _, member := range obs.Members[1:] {
					if member.State != observed {
						t.Fatalf("member %s after the failure is %v, want observed", member.Name, member.State)
					}
				}
				var call invocation
				if err := json.Unmarshal(f.read(obs.Outputs[2]), &call); err != nil ||
					call.Exit == nil || *call.Exit != 3 {
					t.Fatalf("command record %+v, %v does not carry exit 3", call, err)
				}
			})
		})
	}
}

// TestManagedRecoveryAuxProfilesMatchReleaseRules reads the real fleet declaration and the reviewed auxiliary release.
// Each recipe's profile must carry exactly the reporter argv, the result, approved serial names and diagnostic the
// release declares, and the same authority as the repository profile in every other field.
func TestManagedRecoveryAuxProfilesMatchReleaseRules(t *testing.T) {
	declared := readFleet(t)
	release := readAuxRelease(t)
	repository, ok := declared.Profiles["repository"]
	if !ok {
		t.Fatal("fleet declares no repository profile")
	}
	for _, id := range auxRecipes() {
		t.Run(id, func(t *testing.T) {
			profile, ok := declared.Profiles[id]
			if !ok {
				t.Fatalf("fleet declares no %s profile", id)
			}
			if !slices.Equal(profile.Argv, reporterArgv(id)) {
				t.Fatalf("profile argv %v, want reporter argv %v", profile.Argv, reporterArgv(id))
			}
			entry := release.Recipes[id]
			roles := approvedAux(entry)
			names := make([]string, 0, len(roles))
			for _, role := range roles {
				names = append(names, role.Name)
			}
			want := slices.Concat([]string{entry.Result}, names, []string{releaseDiagnostic})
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

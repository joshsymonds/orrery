package enginehost

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewedRepositoryArgv is the reviewed recipe vector, as the pinned recipe declares it.
func reviewedRepositoryArgv() []string {
	return []string{"go", "run", "./scripts/proofproject", "run", "repository"}
}

// reviewedRepositoryPaths is the complete bounded output set: the separate result and the serial stdout, stderr and
// command records of the two members, pin-check and doc-cites, plus the diagnostic dump.
func reviewedRepositoryPaths() []string {
	return []string{
		"test-artifacts/repository.json", "000001-stdout", "000002-stderr", "000003-command",
		"000004-stdout", "000005-stderr", "000006-command", "test-artifacts/diagnostic.dump",
	}
}

func TestFleetR9_ReviewedProfile(t *testing.T) {
	files := make(map[string]string)
	for _, name := range []string{projectFileRel, fleet.DeclarationPath, "devenv.lock", "scripts/in-devenv"} {
		data, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(data)
	}
	repo := stepGitTestRepo(t)
	base := stepGitTestCommit(t, repo, files)
	in := FleetInputs{
		Selection: fleet.Selection{Repository: repo, CommonDir: filepath.Join(repo, ".git"), CodeCommit: base,
			RequiredSource: fleetv1.FleetSource_FLEET_SOURCE_PROJECT},
		Origin:       &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot"},
		Runner:       paperComponent("runner"),
		Capabilities: paperComponent("capabilities"),
		Policy:       paperComponent("policy"),
	}
	resolved, err := (fleet.LocalResolver{}).Resolve(t.Context(), in.Selection)
	if err != nil {
		t.Fatal(err)
	}
	profile, ok := resolved.Manifest.Profiles["repository"]
	if !ok || !slices.Equal(profile.Argv, reviewedRepositoryArgv()) || profile.Tree != "." ||
		profile.Base != fleet.BaseCommit || len(profile.Edits) != 0 ||
		!slices.Contains(profile.Routes, fleet.Route{Class: "home", Name: "fixed"}) ||
		!slices.Contains(profile.Routes, fleet.Route{Class: "orrery-gate", Name: "spot"}) {
		t.Fatalf("wrong reviewed profile: %+v", profile)
	}
	out := profile.Outputs
	got := slices.Clone(out.Paths)
	want := reviewedRepositoryPaths()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || out.MaxBytes != 256<<20 || out.Return != fleet.DeliveryReturn ||
		out.Dump != fleet.DeliveryReturn {
		t.Fatalf("wrong reviewed outputs: %+v", out)
	}

	argv := reviewedRepositoryArgv()
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, argv)
	if err != nil {
		t.Fatal(err)
	}
	wantEnv := []string{"scripts/in-devenv", "-c", `exec "$@"`, "orrery-command"}
	if !slices.Equal(run, slices.Concat(wantEnv, reviewedRepositoryArgv())) {
		t.Fatalf("command environment: %q", run)
	}
	arrived := time.Unix(100, 0)
	command, err := in.Command(store.CommandRun{ID: 2, Created: arrived, Repository: repository, Argv: argv, Run: run})
	if err != nil {
		t.Fatal(err)
	}
	command.RequestID = "repository"
	request, err := (fleet.LocalBinder{}).Bind(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	pins := request.Pins
	if request.OriginOnly || pins.Profile != "repository" || !slices.Equal(request.Argv, argv) ||
		pins.CodeRevision.Commit != base || pins.Declaration.Commit != base || pins.DeclarationVersion != 1 ||
		pins.Declaration.Sha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(files[fleet.DeclarationPath]))) ||
		pins.LockPath != "devenv.lock" || pins.ToolEntry != "devenv" ||
		pins.LockSha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(files["devenv.lock"]))) {
		t.Fatalf("wrong reviewed pins: %v", pins)
	}
	t.Logf("base=%s profile=repository argv=%q lock=%s outputs=%+v", base, request.Argv, pins.LockSha256, out)

	t.Run("narrow", func(t *testing.T) {
		for _, selected := range [][]string{{"000001-stdout"}, {"test-artifacts/repository.json", "000006-command"}} {
			narrow := command
			narrow.RequestID = "narrow"
			narrow.Files = selected
			if _, err := (fleet.LocalBinder{}).Bind(t.Context(), narrow); err != nil {
				t.Fatalf("refused narrower selection %q: %v", selected, err)
			}
		}
	})
	t.Run("excess", func(t *testing.T) {
		for _, selected := range [][]string{{"000007-stdout"}, {"../escape"}, {"test-artifacts/other.json"}} {
			excess := command
			excess.RequestID = "excess"
			excess.Files = selected
			if req, err := (fleet.LocalBinder{}).Bind(t.Context(), excess); err == nil || req != nil {
				t.Fatalf("accepted excess path %q", selected)
			}
		}
	})
	t.Run("mismatch", func(t *testing.T) {
		wrongs := [][]string{
			{"go", "run", "./scripts/proofproject", "discover", "repository"},
			{"go", "run", "./scripts/proofproject", "run", "proto"},
			{"go", "run", "./scripts/proofproject", "run", "repository", "HEAD"},
			{"go run ./scripts/proofproject run repository"},
			run,
		}
		for _, wrong := range wrongs {
			mismatch := command
			mismatch.RequestID = "mismatch"
			mismatch.Argv = wrong
			if req, err := (fleet.LocalBinder{}).Bind(t.Context(), mismatch); err == nil || req != nil {
				t.Fatalf("accepted %q: %v", wrong, req)
			}
		}
	})
}

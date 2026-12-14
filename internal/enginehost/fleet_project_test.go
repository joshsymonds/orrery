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
	"github.com/joshsymonds/orrery/internal/gates"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

func TestFleetR9_ProjectProfiles(t *testing.T) {
	// The candidate need not be HEAD yet. Make its actual declarations and lock
	// immutable together, as they will be for a new change based on this tree.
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
		Origin: &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot"},
		Runner: paperComponent(
			"runner",
		),
		Capabilities: paperComponent("capabilities"),
		Policy:       paperComponent("policy"),
	}
	resolved, err := (fleet.LocalResolver{}).Resolve(t.Context(), in.Selection)
	if err != nil {
		t.Fatal(err)
	}
	project := []byte(files[projectFileRel])
	defined, err := gates.ParseProject(projectFileRel, project)
	if err != nil {
		t.Fatal(err)
	}
	reports, err := testreport.Declared(projectFileRel, project)
	if err != nil {
		t.Fatal(err)
	}
	arrived := time.Unix(100, 0)
	verify := func(t *testing.T, name string, binding fleet.Binding) {
		t.Helper()
		binding.RequestID = name
		request, err := (fleet.LocalBinder{}).Bind(t.Context(), binding)
		if err != nil {
			t.Fatal(err)
		}
		pins := request.Pins
		if request.OriginOnly || pins.Source != in.Selection.RequiredSource || pins.Profile != name ||
			pins.CodeRevision.Commit != base || pins.Declaration.Commit != base || pins.DeclarationVersion != 1 ||
			pins.Declaration.Sha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(files[fleet.DeclarationPath]))) ||
			pins.LockPath != "devenv.lock" || pins.ToolEntry != "devenv" ||
			pins.LockSha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(files["devenv.lock"]))) {
			t.Fatalf("wrong project or tool pins: %v", pins)
		}
		profile := resolved.Manifest.Profiles[name]
		if profile.Tree != "." || profile.Base != fleet.BaseCommit || len(profile.Edits) != 0 ||
			!slices.Contains(profile.Routes, fleet.Route{Class: "home", Name: "fixed"}) ||
			!slices.Contains(profile.Routes, fleet.Route{Class: "orrery-gate", Name: "spot"}) {
			t.Fatalf("wrong source or routes: %+v", profile)
		}
		out := profile.Outputs
		if out.Dump != fleet.DeliveryReturn || out.Return != fleet.DeliveryReturn || out.MaxBytes != 256<<20 ||
			!slices.Contains(out.Paths, "test-artifacts/diagnostic.dump") || len(out.Paths) != len(binding.Files)+1 {
			t.Fatalf("wrong return policy: %+v", out)
		}
		t.Logf("base=%s profile=%s argv=%q lock=%s outputs=%+v", base, name, request.Argv, pins.LockSha256, out)
	}
	for name, target := range map[string]string{"check": "check", "check_changed": "check-changed"} {
		t.Run(name, func(t *testing.T) {
			i := slices.IndexFunc(defined, func(g gates.Gate) bool { return g.Name == name })
			if i < 0 || defined[i].Limit != 1800*time.Second ||
				!slices.Equal(defined[i].Argv, []string{"scripts/in-devenv", "-c", "just " + target}) {
				t.Fatalf("missing or changed gate %s", name)
			}
			binding, err := in.Gate(name, arrived, store.EpicGate{Name: name, Argv: defined[i].Argv, Limit: 1800})
			if err != nil {
				t.Fatal(err)
			}
			if reports[name].Path != "test-artifacts/"+target+".json" {
				t.Fatalf("wrong report: %+v", reports[name])
			}
			binding.Files = []string{reports[name].Path}
			verify(t, name, binding)
		})
	}
	t.Run("capture", func(t *testing.T) {
		argv := []string{"scripts/in-devenv", "-c", "go test -count=1 -v -run 'TestFleetR9_' ./internal/... ./cmd/..."}
		row := store.Capture{ID: "r9", Created: arrived, Repository: repo, Commit: base, Argv: argv}
		binding, err := in.Capture(row, CaptureArgs{Commit: base, Argv: argv})
		if err != nil {
			t.Fatal(err)
		}
		verify(t, "capture", binding)
	})
	argv := []string{"just", "check-changed"}
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, argv)
	if err != nil {
		t.Fatal(err)
	}
	command, err := in.Command(store.CommandRun{ID: 1, Created: arrived, Repository: repository, Argv: argv, Run: run})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("command", func(t *testing.T) {
		if !slices.Equal(
			run,
			[]string{"scripts/in-devenv", "-c", `exec "$@"`, "orrery-command", "just", "check-changed"},
		) {
			t.Fatalf("command environment: %q", run)
		}
		verify(t, "command", command)
	})
	t.Run("mismatch", func(t *testing.T) {
		command.RequestID = "mismatch"
		for _, wrong := range [][]string{run, {"just", "check-changed", "HEAD"}, {"just check-changed"}} {
			command.Argv = wrong
			if req, err := (fleet.LocalBinder{}).Bind(t.Context(), command); err == nil || req != nil {
				t.Fatalf("accepted %q: %v", wrong, req)
			}
		}
	})
}

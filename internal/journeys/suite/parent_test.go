package suite

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
	"github.com/joshsymonds/orrery/internal/journeys/sandbox"
)

func selectCases(proof string, explicit bool) ([]journeys.Scenario, error) {
	all := []journeys.Scenario{
		session("claude"),
		session("codex"),
		fleetJoin(),
		fleetWork(),
		resumeCase(),
		nativeRolesRoute(nativeRolesDelivery()),
		remoteCase(),
		blockedproofCase(),
		proofRestartCase(),
		findingCase(),
		jointCase(),
		fanoutCase(),
		countTests(proposal(), 4, 11),
		countTests(ordinaryDelivery(), 3, 4),
		ordinaryRefusal(),
		adoption(),
		dialog("happy"),
		dialog("dropped-stream"),
		dialog("misdelivery"),
	}
	all = slices.Concat(all, routes(), partitionCases(), contentionCases(), legacyRoute(historicalReviewer))
	for i := range all {
		if slices.Contains(all[i].Groups, "fleet") {
			requireWardenWork(&all[i])
		}
	}
	if explicit {
		return registry.Pack(all, proof)
	}
	return registry.Select(all, nil)
}

type runner struct {
	revision string
	cfg      sandbox.Config
}

func prepare(t *testing.T) runner {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	revision, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("identify tested revision: %v", err)
	}
	changes, statusErr := exec.CommandContext(t.Context(), "git", "status", "--porcelain", "--untracked-files=normal").
		Output()
	if statusErr != nil {
		t.Fatalf("identify uncommitted inputs: %v", statusErr)
	}
	if len(changes) > 0 {
		revision = []byte(strings.TrimSpace(string(revision)) + "-dirty")
	}
	bin := t.TempDir()
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-tags=orrery_private_delivery",
		"-o",
		bin+"/",
		"../../../cmd/orrery",
		"../../../cmd/orreryd",
	)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := childproc.Run(build); err != nil {
		t.Fatalf("build journey binaries: %v", err)
	}
	return runner{revision: strings.TrimSpace(string(revision)), cfg: sandbox.Config{
		Runner: exe, CLI: filepath.Join(bin, "orrery"), Daemon: filepath.Join(bin, "orreryd"),
		Tools: os.Getenv("ORRERY_JOURNEY_TOOLS"), Closure: os.Getenv("ORRERY_JOURNEY_CLOSURE"),
	}}
}

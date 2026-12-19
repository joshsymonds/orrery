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
		countGoWork(
			ordinaryParsimony(),
			map[string]int{"direct": 3, "recipe": 4, "whole": 2, "changed": 2, "checkout": 1},
		),
		ordinaryRefusal(),
		ordinaryMove(false),
		ordinaryMove(true),
		ordinaryMoveAgain(),
		ordinarySatisfied(),
		refusedDelivery(true),
		countTests(ordinaryRestart(), 3, 4),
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
	if explicit && proof == "private-delivery" {
		return registry.Select(all, []string{
			"ordinary-delivery", parsimonyCase, ordinaryMoveCase, brokenMergeCase, moveAgainCase, ordinaryRestartCase,
		})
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

func TestPrivateControllerSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("all", true)
	if err != nil {
		t.Fatal(err)
	}
	var tagged []string
	for _, sc := range cases {
		if privateController(sc.Name) {
			tagged = append(tagged, sc.Name)
		}
	}
	slices.Sort(tagged)
	if !slices.Equal(
		tagged,
		[]string{
			"ordinary-delivery",
			ordinaryMoveCase,
			moveAgainCase,
			brokenMergeCase,
			parsimonyCase,
			"ordinary-refusal",
			ordinaryRestartCase,
			"ordinary-satisfied",
			"ordinary-skip",
		},
	) {
		t.Errorf("unexpected private cases %v", tagged)
	}
}

// Keep production controls on the untagged daemon even in mixed runs.
func privateController(name string) bool {
	return name == "ordinary-delivery" || name == ordinaryMoveCase || name == moveAgainCase ||
		name == brokenMergeCase ||
		name == parsimonyCase ||
		name == "ordinary-refusal" ||
		name == ordinaryRestartCase ||
		name == "ordinary-satisfied" ||
		name == "ordinary-skip"
}

func (r runner) experiment(t *testing.T, cases []journeys.Scenario) runner {
	t.Helper()
	if !slices.ContainsFunc(cases, func(sc journeys.Scenario) bool { return privateController(sc.Name) }) {
		return r
	}
	r.cfg.Daemon = filepath.Join(t.TempDir(), "orreryd")
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-tags=orrery_private_delivery",
		"-o",
		r.cfg.Daemon,
		"../../../cmd/orreryd",
	)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := childproc.Run(build); err != nil {
		t.Fatalf("build private controller: %v", err)
	}
	return r
}

func TestPrivateControllerComparison(t *testing.T) {
	t.Parallel()
	got, err := selectCases("private-delivery", true)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(got))
	for _, sc := range got {
		names = append(names, sc.Name)
	}
	slices.Sort(names)
	if !slices.Equal(
		names,
		[]string{
			"ordinary-delivery",
			"ordinary-move",
			"ordinary-move-again",
			"ordinary-move-failure",
			"ordinary-parsimony",
			"ordinary-restart",
		},
	) {
		t.Fatalf("unexpected private comparison %v", names)
	}
}

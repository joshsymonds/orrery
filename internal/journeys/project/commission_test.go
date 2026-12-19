package project_test

import (
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
)

func TestCommissionPolicy(t *testing.T) {
	t.Parallel()
	const stages = ".orrery/proof-stages.toml"
	input, err := os.ReadFile("../../../" + stages)
	if err != nil {
		t.Fatal(err)
	}
	f := project.CommissionFiles(string(input))
	for path, want := range map[string][]string{
		stages:                {`argv=["scripts/check"], limit=437`},
		".orrery/proofs.toml": {`phases=["claim","red","green"]`, `phases=["check","coverage","check-changed","shared-input"]`, "JSON preserves the supplied name"},
		"scripts/proof":       {"cmd/proofreport"},
		"scripts/check":       {"-covermode=atomic", "-coverpkg=./...", "-coverprofile=test-artifacts/coverage"},
	} {
		for _, text := range want {
			if !strings.Contains(f[path], text) {
				t.Errorf("%s missing %q", path, text)
			}
		}
	}
	if strings.Contains(f[stages], "just check") || strings.Contains(f["scripts/proof"], "scripts/proofreport") ||
		f["cmd/proofreport/main.go"] == "" {
		t.Error("unadapted composition gate or proof reporter")
	}
	_, gates, ok := strings.Cut(f[projectFile], "[gates.check]")
	whole, changed, both := strings.Cut(gates, "[gates.check_changed]")
	if !ok || !both || strings.Contains(whole, "cores =") || strings.Contains(whole, "memory =") ||
		!strings.Contains(changed, "cores = 3") || !strings.Contains(changed, `memory = "768M"`) {
		t.Fatalf("wrong placement: %s", gates)
	}
}

func TestCommissionCoverageFloor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.env = append(w.env, "ORRERY_GATE_REPORT=test-artifacts/check.json")
	files := project.CommissionFiles("")
	files["greeting.go"] = project.CLIFixed
	files["greeting_test.go"] += project.CLIExample
	dir, head := w.checkout(t, files)
	if out := w.must(t, dir, "scripts/check"); !strings.Contains(out, "tested "+head+" ./... exit 0") {
		t.Fatalf("missing passing report: %s", out)
	}
	// The tests still pass, but the additional untested path drops the module below its floor.
	files["uncovered.go"] = "package main\nfunc untested(x int) int {\n" + strings.Repeat("x++\n", 10) + "return x\n}\n"
	dir, head = w.checkout(t, files)
	out, err := w.run(t, dir, "scripts/check")
	if !exited(err) || !strings.Contains(out, "tested "+head+" ./... exit 1") || !strings.Contains(out, "below 80%") {
		t.Fatalf("expected a reported coverage refusal, got %v\n%s", err, out)
	}
}

func TestCommissionActivationRejectsBrokenJSON(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	files := project.CommissionFiles("")
	_, rest, ok := strings.Cut(files["scripts/deploy"], "active() {")
	body, _, closed := strings.Cut(rest, "\n}")
	if !ok || !closed {
		t.Fatal("missing activation probe")
	}
	for _, fixed := range []bool{false, true} {
		if fixed {
			files["greeting.go"] = project.CLIFixed
		}
		dir, head := w.checkout(t, files)
		w.must(t, dir, "go", "build", "-ldflags", "-X main.version="+head, "-o", w.home+"/controller/current", ".")
		_, err := w.run(t, dir, "bash", "-eu", "-c", "rev=$2\n"+body, "probe", "controller", head)
		if (err == nil) != fixed {
			t.Errorf("fixed=%v activation: %v", fixed, err)
		}
	}
}

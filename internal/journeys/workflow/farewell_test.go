package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// commitFiles writes files through call and commits them, returning the new HEAD.
func commitFiles(t *testing.T, call Call, message string, files map[string]string) string {
	t.Helper()
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		if _, err := call([]byte(files[name]), "tee", "--", name); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	git(t, call, append([]string{"add", "--"}, names...)...)
	git(t, call, "commit", "--quiet", "--message", message)
	return git(t, call, "rev-parse", "HEAD")
}

// farewellProject is the project as the farewell Change starts it: greeting returns greeting, and FarewellFile is
// farewell, committed after the project's first commit. It returns a Call in the project and that commit.
func farewellProject(t *testing.T, greeting, farewell string) (Call, string) {
	t.Helper()
	call, _ := project(t, greeting)
	return call, commitFiles(t, call, "Release the greeting", map[string]string{FarewellFile: farewell})
}

// goTest runs FarewellCapture's go test in the project with the runner's build cache and returns its output and
// whether it passed.
func goTest(t *testing.T, call Call, capture []string) (string, bool) {
	t.Helper()
	cache, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"env", "GOCACHE=" + strings.TrimSpace(string(cache))}, capture[1:]...)
	out, runErr := call(nil, argv...)
	return string(out), runErr == nil
}

// TestFarewellPlannerPassesTheProductionChecks holds the farewell planner's return to the planner role's schema, its
// parser and its return check, with only Gate and Judge resolving, and to the one task the farewell Change needs.
func TestFarewellPlannerPassesTheProductionChecks(t *testing.T) {
	t.Parallel()
	raw, err := FarewellPlanner()
	if err != nil {
		t.Fatalf("FarewellPlanner: %v", err)
	}
	conform(t, planner.Schema, raw)
	ret, err := planner.Parse(raw)
	if err != nil {
		t.Fatalf("planner.Parse: %v", err)
	}
	only := func(name string) func(string) error {
		return func(asked string) error {
			if asked != name {
				return fmt.Errorf("%q is not defined", asked)
			}
			return nil
		}
	}
	if refusals := planner.Check(
		ret,
		[]string{FarewellRequirement},
		nil,
		only(Gate),
		only("verifier"),
	); len(
		refusals,
	) != 0 {
		t.Fatalf("planner.Check refused the return:\n%s", strings.Join(refusals, "\n"))
	}
	if ret.Outcome != "complete" || len(ret.Tasks) != 1 {
		t.Fatalf("outcome %q with %d tasks, want a complete plan with one task", ret.Outcome, len(ret.Tasks))
	}
	task := ret.Tasks[0]
	if task.Writer != Writer || strings.TrimSpace(task.WriterReason) == "" {
		t.Errorf("writer %q with reason %q, want %q with a reason", task.Writer, task.WriterReason, Writer)
	}
	if !slices.Equal(task.Files, []string{FarewellFile, FarewellTestFile}) ||
		!slices.Equal(task.TestChanges, []string{FarewellTestFile}) ||
		!slices.Equal(task.Requirements, []string{FarewellRequirement}) {
		t.Errorf("files %v test changes %v claiming %v, want the farewell and its test claiming [%s]",
			task.Files, task.TestChanges, task.Requirements, FarewellRequirement)
	}
	item := task.Evidence
	var plan struct{ Verification string }
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	reqs := []store.ChangeRequirement{{ID: FarewellRequirement, Item: item}}
	if refused := kinds.PlannedSelectionRefusals(plan.Verification, []string{Gate}, reqs); len(refused) > 0 {
		t.Errorf("R2 verification refused: %v", refused)
	}
	if item.Kind != evidence.KindTest || !slices.Equal(item.Tests, []string{FarewellTestFile}) ||
		!slices.Equal(item.Capture, FarewellCapture()) || item.Judge != "verifier" {
		t.Errorf("evidence %+v, want a test item of %s capturing %v judged by %s", item, FarewellTestFile,
			FarewellCapture(), "verifier")
	}
}

// TestWriteFarewellCommitsTheFarewell runs the farewell writer on the released greeting. It returns a done implementer
// return naming the commit it made, which changes exactly the farewell and adds its test.
func TestWriteFarewellCommitsTheFarewell(t *testing.T) {
	t.Parallel()
	call, base := farewellProject(t, Fixed, FarewellSeed)
	raw, err := WriteFarewell(call)
	if err != nil {
		t.Fatalf("WriteFarewell: %v", err)
	}
	conform(t, build.ImplementerSchema, raw)
	var ret struct {
		Status string `json:"status"`
		Commit string `json:"commit"`
	}
	if err = json.Unmarshal(raw, &ret); err != nil {
		t.Fatalf("decode the return: %v", err)
	}
	head := git(t, call, "rev-parse", "HEAD")
	if ret.Status != "done" || ret.Commit != head || head == base {
		t.Fatalf("status %q naming commit %q, want done naming the new HEAD %s over %s", ret.Status, ret.Commit, head,
			base)
	}
	if changed := git(t, call, "diff", "--name-only", base, head); changed != FarewellFile+"\n"+FarewellTestFile {
		t.Errorf("commit changes %q, want the farewell and its test", changed)
	}
	for name, want := range map[string]string{FarewellFile: FarewellFixed, FarewellTestFile: FarewellWitness} {
		if got := git(t, call, "show", head+":"+name); got != strings.TrimSpace(want) {
			t.Errorf("committed %s =\n%s\nwant\n%s", name, got, want)
		}
	}
	if dirty := git(t, call, "status", "--porcelain"); dirty != "" {
		t.Errorf("working tree left dirty: %s", dirty)
	}
}

// The task capture must demonstrate the defect before the writer adds the
// agreed test to the package. The published package must pass it unaided.
func TestFarewellWitnessIsRedAtBaseAndGreenAfter(t *testing.T) {
	t.Parallel()
	call, _ := farewellProject(t, Fixed, FarewellSeed)
	commitFiles(t, call, "Pin the farewell witness", map[string]string{
		"farewell.witness":      FarewellWitness,
		"farewell-overlay.json": FarewellOverlay,
	})
	red, passed := goTest(t, call, FarewellCapture())
	if passed || !strings.Contains(red, FarewellTestFile+":") || !strings.Contains(red, "--- FAIL: "+FarewellTest) ||
		!strings.Contains(red, `farewell() = "hello", want "hello, goodbye"`) {
		t.Fatalf("expected TestFarewell to fail on the greeting alone before writing:\n%s", red)
	}
	if _, err := WriteFarewell(call); err != nil {
		t.Fatal(err)
	}
	for _, capture := range [][]string{FarewellCapture(), captureCommand(FarewellTest)} {
		green, passed := goTest(t, call, capture)
		if !passed || !strings.Contains(green, "--- PASS: "+FarewellTest) {
			t.Fatalf("expected TestFarewell to pass after writing:\n%s", green)
		}
	}
}

// TestWriteFarewellRefusesAnUnexpectedStart runs the farewell writer before the greeting is released and after the
// farewell already says goodbye. Each fails and commits nothing.
func TestWriteFarewellRefusesAnUnexpectedStart(t *testing.T) {
	t.Parallel()
	for name, start := range map[string][2]string{
		"greeting unreleased":      {Greeting, FarewellSeed},
		"farewell already changed": {Fixed, FarewellFixed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			call, base := farewellProject(t, start[0], start[1])
			if _, err := WriteFarewell(call); err == nil {
				t.Error("WriteFarewell accepted the start")
			}
			if head := git(t, call, "rev-parse", "HEAD"); head != base {
				t.Errorf("HEAD moved from %s to %s", base, head)
			}
			if dirty := git(t, call, "status", "--porcelain"); dirty != "" {
				t.Errorf("working tree left dirty: %s", dirty)
			}
		})
	}
}

// Only the intended behavior, tested by the pinned witness, can ship.
func TestReviewFarewellAcceptsOnlyTheFarewellBehavior(t *testing.T) {
	t.Parallel()
	bye := strings.Replace(FarewellFixed, `", goodbye"`, `", bye"`, 1)
	for _, tc := range []struct {
		name   string
		change func(*testing.T, Call) string
		accept bool
	}{
		{name: "the writer's farewell", accept: true, change: func(t *testing.T, call Call) string {
			t.Helper()

			if _, err := WriteFarewell(call); err != nil {
				t.Fatalf("WriteFarewell: %v", err)
			}
			return git(t, call, "rev-parse", "HEAD")
		}},
		{name: "a wrong farewell", change: func(t *testing.T, call Call) string {
			t.Helper()

			return commitFiles(t, call, "Say bye", map[string]string{
				FarewellFile: bye, FarewellTestFile: FarewellWitness,
			})
		}},
		{name: "the greeting changed too", change: func(t *testing.T, call Call) string {
			t.Helper()

			return commitFiles(t, call, "Say goodbye", map[string]string{
				FarewellFile: FarewellFixed, FarewellTestFile: FarewellWitness, GreetingFile: Fixed + "\n// edited\n",
			})
		}},
		{name: "literal answer", change: func(t *testing.T, call Call) string {
			t.Helper()
			return commitFiles(t, call, "Hardcode the answer", map[string]string{FarewellFile: strings.Replace(FarewellFixed, `greeting() + ", goodbye"`, `"hello, goodbye"`, 1), FarewellTestFile: FarewellWitness})
		}},
		{name: "empty test", change: func(t *testing.T, call Call) string {
			t.Helper()
			return commitFiles(t, call, "Weaken the test", map[string]string{FarewellFile: FarewellFixed, FarewellTestFile: "package main\nimport \"testing\"\nfunc TestFarewell(t *testing.T) {}\n"})
		}},
		{name: "no change", change: func(t *testing.T, call Call) string {
			t.Helper()
			return git(t, call, "rev-parse", "HEAD")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			call, base := farewellProject(t, Fixed, FarewellSeed)
			finding, holds, err := ReviewFarewell(call, base, tc.change(t, call))
			if err != nil || holds != tc.accept || finding == "" {
				t.Errorf("review = %q, %v, %v, want approval %v", finding, holds, err, tc.accept)
			}
		})
	}
}

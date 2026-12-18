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
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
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
func goTest(t *testing.T, call Call) (string, bool) {
	t.Helper()
	cache, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"env", "GOCACHE=" + strings.TrimSpace(string(cache))}, FarewellCapture()[1:]...)
	out, runErr := call(nil, argv...)
	return string(out), runErr == nil
}

// review asks claimjudge, the delivery's scripted judge, to rule on a task command review of FarewellTest on the
// defect basis, as cmd/orreryd's ReviewTaskCommand hands it the run's report.
func review(t *testing.T, call Call, path, report, base, solution, candidate string, exit int) map[string]any {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"Claim":    map[string]any{"Tests": []string{FarewellTest}},
		"Path":     path,
		"Basis":    string(proof.Defect),
		"Report":   report,
		"Current":  true,
		"Complete": true,
		"Instructions": fmt.Sprintf(
			"Base %s, solution %s, candidate %s, witness decision fresh. Inner command exit %d.",
			base,
			solution,
			candidate,
			exit,
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := claimjudge.Judge(t.Context(), claimjudge.Call(call), "Review the run.\nEvidence "+string(data))
	if err != nil {
		t.Fatalf("claimjudge.Judge: %v", err)
	}
	var ruling map[string]any
	if err = json.Unmarshal(raw, &ruling); err != nil {
		t.Fatal(err)
	}
	return ruling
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
	if refusals := planner.Check(ret, []string{FarewellRequirement}, nil, only(Gate), only(Judge)); len(refusals) != 0 {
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
	if item.Kind != evidence.KindTest || !slices.Equal(item.Tests, []string{FarewellTestFile}) ||
		!slices.Equal(item.Capture, FarewellCapture()) || item.Judge != Judge {
		t.Errorf("evidence %+v, want a test item of %s capturing %v judged by %s", item, FarewellTestFile,
			FarewellCapture(), Judge)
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

// TestFarewellWitnessIsRedAtBaseAndGreenAfter runs the farewell's capture before and after the writer's change, as
// the task's red and green runs do, and has the delivery's judge rule on each. At the base with the solution's test
// overlaid, TestFarewell compiles and fails on its own assertion, the greeting alone, which the judge accepts as the
// defect. At the solution it passes.
func TestFarewellWitnessIsRedAtBaseAndGreenAfter(t *testing.T) {
	t.Parallel()
	call, base := farewellProject(t, Fixed, FarewellSeed)
	if _, err := WriteFarewell(call); err != nil {
		t.Fatalf("WriteFarewell: %v", err)
	}
	solution := git(t, call, "rev-parse", "HEAD")

	git(t, call, "checkout", "--quiet", "--detach", base)
	if _, err := call([]byte(git(t, call, "show", solution+":"+FarewellTestFile)+"\n"), "tee", "--",
		FarewellTestFile); err != nil {
		t.Fatalf("overlay %s: %v", FarewellTestFile, err)
	}
	red, passed := goTest(t, call)
	if passed || !strings.Contains(red, "--- FAIL: "+FarewellTest) ||
		!strings.Contains(red, `farewell() = "hello", want "hello, goodbye"`) {
		t.Fatalf("at the base with the test overlaid, want %s failing on the greeting alone:\n%s", FarewellTest, red)
	}
	if got := review(t, call, "task-witness", red, base, solution, base, 1); got["assertion"] != "SUCCEEDED" ||
		got["unweakened"] != true || got["relevant"] != true {
		t.Errorf("the judge's red ruling = %v, want the assertion to hold as a genuine defect", got)
	}

	if _, err := call(nil, "rm", "--", FarewellTestFile); err != nil {
		t.Fatalf("remove the overlay: %v", err)
	}
	git(t, call, "checkout", "--quiet", "--detach", solution)
	green, passed := goTest(t, call)
	if !passed || !strings.Contains(green, "--- PASS: "+FarewellTest) {
		t.Fatalf("at the solution, want %s passing:\n%s", FarewellTest, green)
	}
	if got := review(t, call, "task-candidate", green, base, solution, solution, 0); got["assertion"] != "SUCCEEDED" {
		t.Errorf("the judge's green ruling = %v, want the assertion to hold", got)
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

// TestReviewFarewellAcceptsOnlyTheFarewellBehavior reviews the writer's change and three others under the floor
// reviewer's assertions. Only the writer's change is accepted; the others fail with one finding per failed assertion.
// Every verdict matches the gate reviewer's schema.
func TestReviewFarewellAcceptsOnlyTheFarewellBehavior(t *testing.T) {
	t.Parallel()
	defaults := reviewers.Defaults()
	i := slices.IndexFunc(defaults, func(e reviewers.Entry) bool { return e.Name == "floor" })
	if i < 0 {
		t.Fatal("orrery's defaults hold no floor reviewer")
	}
	assertions := len(defaults[i].Must) + len(defaults[i].MustNot)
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
		{name: "no change", change: func(t *testing.T, call Call) string {
			t.Helper()
			return git(t, call, "rev-parse", "HEAD")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			call, base := farewellProject(t, Fixed, FarewellSeed)
			raw, err := ReviewFarewell(call, base, tc.change(t, call), assertions)
			if err != nil {
				t.Fatalf("ReviewFarewell: %v", err)
			}
			conform(t, gates.VerdictSchema, raw)
			var verdict struct {
				Status   string            `json:"status"`
				Findings []json.RawMessage `json:"findings"`
				Results  []struct {
					Result string `json:"result"`
				} `json:"results"`
			}
			if err = json.Unmarshal(raw, &verdict); err != nil {
				t.Fatalf("decode the verdict: %v", err)
			}
			if verdict.Status != "done" || len(verdict.Results) != assertions {
				t.Fatalf("status %q with %d results, want done with %d", verdict.Status, len(verdict.Results),
					assertions)
			}
			fails := 0
			for _, r := range verdict.Results {
				if r.Result == "fails" {
					fails++
				} else if r.Result != "holds" {
					t.Errorf("result %q, want holds or fails", r.Result)
				}
			}
			if accepted := fails == 0; accepted != tc.accept || len(verdict.Findings) != fails {
				t.Errorf("%d failed assertions with %d findings, want accepted %v with one finding per failure",
					fails, len(verdict.Findings), tc.accept)
			}
		})
	}
}

// The commit, brief and capture ids of a gatherer prompt, in the forms enginehost's gatherer writes them.
const (
	farewellCommit  = "5e6f70815e6f70815e6f70815e6f70815e6f7081"
	farewellBrief   = "0123456789abcdef0123456789abcdef"
	farewellCapture = "fedcba9876543210fedcba9876543210"
)

// gathererBriefs is the Briefs part of a gatherer prompt, as enginehost's briefLines, commitCaptureLines and briefBlock
// write it, for one brief capturing argv at farewellCommit, with the capture lines given.
func gathererBriefs(argv string, captures ...string) string {
	if len(captures) == 0 {
		captures = []string{"none"}
	}
	lines := []string{"Commit " + farewellCommit + ":", "  captures at " + farewellCommit + ", oldest first:"}
	for _, c := range captures {
		lines = append(lines, "    "+c)
	}
	return strings.Join(append(lines,
		"  Brief "+farewellBrief+":",
		"    item: "+FarewellRequirement,
		"    phase: green",
		"    commit: "+farewellCommit,
		"    capture argv: "+argv,
		"    limit: 60 seconds",
		"    artifacts: none",
		"    conclusion: TestFarewell passes: farewell returns hello, goodbye",
		"    earlier gatherers that held it, oldest first:",
		"      none",
	), "\n") + "\n"
}

// TestCaptureFarewellReadsTheFarewellBrief reads the farewell brief and its finished capture, and refuses a brief of
// any other command, such as the greeting's.
func TestCaptureFarewellReadsTheFarewellBrief(t *testing.T) {
	t.Parallel()
	argv, err := json.Marshal(FarewellCapture())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := CaptureFarewell(gathererBriefs(string(argv)))
	if err != nil {
		t.Fatalf("CaptureFarewell: %v", err)
	}
	if plan.Brief != farewellBrief || plan.Commit != farewellCommit || plan.Previous != "" ||
		!slices.Equal(plan.Argv, FarewellCapture()) {
		t.Errorf("plan = %+v, want brief %s at %s capturing %v afresh", plan, farewellBrief, farewellCommit,
			FarewellCapture())
	}
	finished := farewellCapture + ": epic greeting-5e11a2b/say-goodbye, argv " + string(argv) +
		", runner local, files none, ended at 2026-12-18T00:00:00Z, exit 0, timed out false, answers none"
	plan, err = CaptureFarewell(gathererBriefs(string(argv), finished))
	if err != nil || plan.Previous != farewellCapture {
		t.Errorf("with a finished capture, plan = %+v, %v, want it attached as %s", plan, err, farewellCapture)
	}
	greeting := strings.ReplaceAll(string(argv), FarewellTest, TestName)
	if _, err = CaptureFarewell(gathererBriefs(greeting)); err == nil {
		t.Error("CaptureFarewell accepted the greeting's brief")
	}
}

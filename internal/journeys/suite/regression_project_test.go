package suite

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	regressionCase     = "delivery-correction-regression"
	regressionReviewer = "terminal"
	regressionRole     = "orrery-reviewer-" + regressionReviewer
	// regressionFirst is the ledger id of the first finding, the reviewer's only one on the combined candidate.
	regressionFirst  = regressionReviewer + "-1"
	diagnosticFile   = "diagnostic.go"
	diagnosticTest   = "diagnostic_test.go"
	regressionStdout = "Standard output is exactly hello and one newline, including anything written before main."
	regressionStderr = "Standard error is empty."
	// regressionWitness holds the assertion the greeting's task commits. The base keeps a weaker one that passes, so
	// the diagnostic task's own gate does not wait on the greeting.
	regressionWitness = "greeting.witness"
)

// diagnosticHead opens the declaration in every version. The greeting task writes its start-up notice there.
const diagnosticHead = `// diagnostic receives start-up notices.
var diagnostic`

// regressionGreeting is right on its own: the base discards diagnostics, so the notice is never seen.
const regressionGreeting = `package main

import "fmt"

// greeting returns the line the program prints.
func greeting() string {
	return "hello"
}

func init() {
	fmt.Fprintln(diagnostic, "ready")
}
`

// regressionEdit is one version of diagnostic.go and the test that asserts it. Each is a task after the greeting's.
type regressionEdit struct{ task, name, title, source, test string }

func regressionTest(pkg, want string) string {
	return fmt.Sprintf("package main\n\nimport (\n\t%q\n\t\"testing\"\n)\n\nfunc TestDiagnostic(t *testing.T) {\n"+
		"\tif diagnostic != %s {\n\t\tt.Errorf(\"diagnostics go to %%T, want %s\", diagnostic)\n\t}\n}\n", pkg, want, want)
}

// regressionEdits are the independent contribution that meets the greeting's notice, the correction that moves the
// notice from standard output to standard error, and the correction of that.
func regressionEdits() []regressionEdit {
	const terminal = "package main\n\nimport (\n\t\"io\"\n\t\"os\"\n)\n\n" + diagnosticHead
	return []regressionEdit{
		{
			"T2", "routed", "Send diagnostics to the terminal",
			terminal + " io.Writer = os.Stdout\n", regressionTest("os", "os.Stdout"),
		},
		{
			"T3", "moved", "Keep diagnostics out of standard output",
			terminal + " io.Writer = os.Stderr\n", regressionTest("os", "os.Stderr"),
		},
		{
			"T4", "quiet", "Keep diagnostics quiet unless GREETING_DEBUG is set",
			terminal + " = diagnosticFor(os.Getenv(\"GREETING_DEBUG\"))\n\n" +
				"func diagnosticFor(debug string) io.Writer {\n" +
				"\tif debug == \"\" {\n\t\treturn io.Discard\n\t}\n\treturn os.Stderr\n}\n",
			regressionTest("io", "io.Discard"),
		},
	}
}

func (e regressionEdit) overlay() string { return e.name + "-overlay.json" }

// regressionDelivery is the greeting project with silent diagnostics and one reviewer enabled for both the combined
// Change and its release. Each later assertion is overlaid at the base, so every capture fails for its own reason.
func regressionDelivery() *delivery {
	d := newDelivery()
	d.propose = director.ProposeDiagnostics
	d.configure = recordGates
	d.files[regressionWitness] = d.files[workflow.TestFile]
	d.files["greeting-overlay.json"] = fmt.Sprintf(`{"Replace":{%q:%q}}`, workflow.TestFile, regressionWitness)
	d.files[workflow.TestFile] = "package main\n\nimport \"testing\"\n\nfunc TestGreeting(t *testing.T) {\n" +
		"\tif greeting() == \"\" {\n\t\tt.Error(\"empty greeting\")\n\t}\n}\n"
	d.files[diagnosticFile] = "package main\n\nimport \"io\"\n\n" + diagnosticHead + " io.Writer = io.Discard\n"
	for _, e := range regressionEdits() {
		d.files["testdata/"+e.name+"_test.go"] = e.test
		d.files[e.overlay()] = fmt.Sprintf(`{"Replace":{%q:"testdata/%s_test.go"}}`, diagnosticTest, e.name)
	}
	d.files[".orrery/project.toml"] += `
[[reviewers]]
name = "` + regressionReviewer + `"
stage = ["epic", "release"]
model = "sonnet"
tools = ["Read", "Bash"]
verify = true
prompt = "Build the program, run it and read both of its output streams."
must = ["` + regressionStdout + `", "` + regressionStderr + `"]
`
	return d
}

func (e regressionEdit) assignment() *planner.Task {
	const why = "One declaration and its named test fit one implementer."
	return &planner.Task{
		Title: e.title, Writer: workflow.Writer, WriterReason: why,
		Deliverable: e.title + " in " + diagnosticFile + ". TestDiagnostic in " + diagnosticTest + " asserts it.",
		Files:       []string{diagnosticFile, diagnosticTest}, TestChanges: []string{diagnosticTest},
		Requirements: []string{}, Contributes: []string{}, Gate: workflow.Gate,
		Evidence: evidence.Item{
			Kind: evidence.KindTest, Limit: 300, Judge: workflow.Judge, Tests: []string{diagnosticTest},
			Artifacts: []string{}, Supplied: []string{},
			Capture: []string{
				"/usr/bin/env",
				"go",
				"test",
				"-overlay=" + e.overlay(),
				"-count=1",
				"-v",
				"-run",
				"^TestDiagnostic$",
				".",
			},
			Conclusion: "The capture exits 0 and its -v output shows --- PASS: TestDiagnostic.",
		},
	}
}

func regressionPlan(why string, tasks ...*planner.Task) ([]byte, error) {
	return json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "verification": detourVerification, "decisions": []string{why},
		"tasks": tasks, "actions": []any{}, "questions": []any{},
	})
}

// regressionContributions plans both independent tasks. Neither depends on or names the other.
func regressionContributions() ([]byte, error) {
	const why = "The greeting and the diagnostic writer change separate files behind an existing interface."
	item := fanoutItem(workflow.TestName, workflow.TestFile)
	item.Capture = slices.Insert(slices.Clone(item.Capture), 3, "-overlay=greeting-overlay.json")
	return regressionPlan(why, &planner.Task{
		Title: "Return hello and announce readiness", Writer: workflow.Writer,
		WriterReason: "A bounded edit with an existing named test fits one implementer.",
		Deliverable: "greeting() returns hello, and init writes ready to the diagnostic writer. " +
			"Commit greeting.witness as greeting_test.go and append an Example of main.",
		Files: []string{workflow.GreetingFile, workflow.TestFile}, TestChanges: []string{workflow.TestFile},
		Requirements: []string{workflow.Requirement}, Contributes: []string{}, Gate: workflow.Gate,
		Evidence: item,
	}, regressionEdits()[0].assignment())
}

func regressionPaths() []string {
	paths := []string{workflow.GreetingFile, workflow.TestFile, diagnosticFile, diagnosticTest}
	slices.Sort(paths)
	return paths
}

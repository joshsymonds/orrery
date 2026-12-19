package suite

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFanoutPlanSelectsVerificationOnce(t *testing.T) {
	t.Parallel()
	w := &fanoutWork{d: newDelivery()}
	raw, err := w.plan()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Outcome != "complete" || len(plan.Tasks) != 3 || plan.Tasks[0].Kind != store.TaskKindDesign ||
		!slices.Equal(plan.Tasks[0].Requirements, []string{workflow.Requirement}) {
		t.Fatalf("want one complete plan with a shared interface: %+v", plan)
	}
	for i, task := range plan.Tasks {
		if task.Writer != workflow.Writer || task.Gate != workflow.Gate || task.Evidence.Judge != "verifier" ||
			!slices.Contains(
				task.Files,
				fanoutPath,
			) || !slices.Equal(task.Evidence.Capture, fanoutArgv(fanoutTests()[i])) {
			t.Errorf("T%d: wrong assignment: %+v", i+1, task)
		}
		if i > 0 && !slices.Equal(task.DependsOn, []string{plan.Tasks[0].Title}) {
			t.Errorf("T%d depends on %v", i+1, task.DependsOn)
		}
	}
	var result struct {
		Verification string `json:"verification"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	reqs := []store.ChangeRequirement{{ID: workflow.Requirement, Item: plan.Tasks[0].Evidence}}
	if why := kinds.PlannedSelectionRefusals(result.Verification, []string{workflow.Gate}, reqs); len(why) != 0 {
		t.Errorf("verification refused: %v", why)
	}
	if _, err := w.plan(); err == nil {
		t.Error("complete plan took another planner turn to close")
	}
}

// Each audience has an executable witness before its writer starts. A successful package
// reporting "no tests to run" would send the task back to the planner.
func TestFanoutAudienceCapture(t *testing.T) {
	t.Parallel()
	files := newDelivery().files
	fanoutWitnesses(files)
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range files {
		if path == "go.mod" || strings.HasPrefix(path, "testdata/") {
			write(path, content)
		}
	}
	for _, a := range fanoutAudiences() {
		argv := fanoutArgv(a.test)
		run := func() (string, error) {
			cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		write(fanoutPath, fanoutTable())
		if out, err := run(); err == nil || !strings.Contains(out, "--- FAIL: "+a.test+" ") {
			t.Fatalf("empty table did not fail %s: %v\n%s", a.test, err, out)
		}
		write(a.file, a.source())
		write(fanoutPath, fanoutTable(a.entry()))
		if out, err := run(); err != nil || !strings.Contains(out, "--- PASS: "+a.test+" ") {
			t.Fatalf("entry did not pass %s: %v\n%s", a.test, err, out)
		}
	}
}

func TestFanoutWriterRequiresItsOwnFailure(t *testing.T) {
	t.Parallel()
	head := fanoutCommit("a")
	prompt := "You implement task T3 of epic greeting in this worktree, whose task base is " + head + ".\n" +
		"Capture: /usr/bin/env go test -count=1 -v -overlay=testdata/brief.json -run '^TestBrief$' . (limit 300s)\n" +
		"Baseline receipt 0123456789abcdef0123456789abcdef at " + head + ": exit 1\n" +
		"Its stdout ends:\n--- FAIL: TestBrief (0.00s)\n"
	if task, err := fanoutBaseline(prompt, head); err != nil || task != fanoutBrief {
		t.Fatalf("got %q, %v", task, err)
	}
	for _, change := range [][2]string{
		{"T3", "T2"},
		{"brief.json", "formal.json"},
		{"at " + head, "at " + fanoutCommit("b")},
		{"exit 1", "exit 0"},
		{"--- FAIL: TestBrief", "--- FAIL: TestBriefly"},
		{"--- FAIL: TestBrief", "build failed"},
	} {
		if _, err := fanoutBaseline(strings.Replace(prompt, change[0], change[1], 1), head); err == nil {
			t.Errorf("accepted %q replaced by %q", change[0], change[1])
		}
	}
	if _, err := fanoutBaseline(prompt, fanoutCommit("b")); err == nil {
		t.Error("accepted receipt from another checkout")
	}
}

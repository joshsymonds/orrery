package suite

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	detourParent       = "Build the report interface and account for duplicate deliveries"
	detourWhy          = "The old test repeats one entry. Split the shared renderer from accounting so only real consumers wait for both."
	stalledWhy         = "The old test repeats one entry. Split the renderer from accounting and free weekly, which only joins entries. Keep the other reports behind the whole prerequisite."
	detourVerification = `{"gates":[{"gate":"check","run":true,"reason":"Run all committed tests."}],"reproductions":[{"requirement":"R1","run":true,"reason":"Challenge the new greeting test on the agreed base."}]}`
)

// The starting code compiles and the legacy accounting test passes without
// challenging retries. Each replacement witness fails on behavior, never on
// a missing symbol. The reports' new code needs the shared type to compile.
type reportTask struct {
	id, file, test, goal    string
	base, source, assertion string
}

func (v reportVariant) assignments() []reportTask {
	tasks := []reportTask{
		{"T2", "daily", "TestDaily", "Render today's entries in order.",
			`func daily() string { return "" }`,
			`func daily() string { return report{"morning", "evening"}.render() }`,
			`if got := daily(); got != "morning, evening" { t.Fatal(got) }`},
		{"T3", "weekly", "TestWeekly", "Render the week's entries in order.",
			`func weekly() string { return "" }`,
			`func weekly() string { return report{"Monday", "Friday"}.render() }`,
			`if got := weekly(); got != "Monday, Friday" { t.Fatal(got) }`},
		{"T4", "greeting", "TestGreeting", "Render the greeting ledger once despite redelivery. Include a CLI example.",
			`func greeting() string { return "before" }`,
			`func greeting() string { return report(account([]string{"hello", "hello"})).render() }`,
			`if got := greeting(); got != "hello" { t.Fatal(got) }`},
		{"T5", "report", "TestReport", "Provide report []string with render joining entries by comma and space.",
			`func render(entries []string) string { return "" }`,
			`import "strings"

type report []string

func (r report) render() string { return strings.Join(r, ", ") }
func render(entries []string) string { return report(entries).render() }`,
			`if got := render([]string{"a", "b"}); got != "a, b" { t.Fatal(got) }`},
		{
			"T6",
			"accounting",
			"TestAccounting",
			"Count redeliveries once, preserve first occurrence order and repair the repetitive test.",
			`func account(entries []string) []string { return entries }`,
			`func account(entries []string) []string {
	seen := make(map[string]bool)
	var unique []string
	for _, entry := range entries {
		if !seen[entry] {
			seen[entry] = true
			unique = append(unique, entry)
		}
	}
	return unique
}`,
			`got := account([]string{"b", "a", "b"})
	if len(got) != 2 || got[0] != "b" || got[1] != "a" { t.Fatal("duplicate delivery", got) }`,
		},
	}
	switch v {
	case detourHappy, detourRestart, detourRepairs:
		// All use the original fixture.
	case detourDailyRequired:
		// Keep T2 independent and T3 dependent, swapping which report they deliver.
		tasks[0], tasks[1] = tasks[1], tasks[0]
		tasks[0].id, tasks[1].id = "T2", "T3"
		tasks[1].goal = "Render the daily ledger in order, counting a retried evening only once."
		tasks[1].source = `func ledger(entries []string) string { return report(account(entries)).render() }
func daily() string { return ledger([]string{"morning", "evening", "evening"}) }`
		tasks[2].source = `func greeting() string { return ledger([]string{"hello","hello"}) }`
	case detourRequired:
		tasks[1].goal = "Render the weekly ledger in order, counting a retried Friday only once."
		tasks[1].source = `func ledger(entries []string) string { return report(account(entries)).render() }
func weekly() string { return ledger([]string{"Monday", "Friday", "Friday"}) }`
		tasks[2].source = `func greeting() string { return ledger([]string{"hello","hello"}) }`
	case detourLong:
		tasks[4].goal += " Check every 18-entry history over two delivery IDs."
		tasks[4].assertion += reportHistories
	case detourStalled, detourStalledAll:
		// The narrow test accepts the last occurrence. The full witness
		// distinguishes the changed order from the base's unfiltered list.
		tasks[4].source = rejectedRepairs()[0].source
	}
	return tasks
}

// Enumerate all histories, with an independent oracle based on the first ID
// and whether the other ever arrived. No sleep or elapsed-time threshold.
const reportHistories = `
	t.Run("AllHistories", func(t *testing.T) {
		for bits := range 1 << 18 {
			var entries [18]string
			for i := range entries {
				entries[i] = [2]string{"a", "b"}[(bits >> i) & 1]
			}
			want := 2
			if bits == 0 || bits == (1<<18)-1 { want = 1 }
			got := account(entries[:])
			if len(got) != want || got[0] != entries[0] || want == 2 && got[1] == entries[0] {
				t.Fatal(bits, got)
			}
		}
	})`

func (r reportTask) files() []string { return []string{r.file + ".go", r.file + "_test.go"} }

func (r reportTask) witness() string {
	return fmt.Sprintf("package main\n\nimport \"testing\"\n\nfunc %s(t *testing.T) {\n\t%s\n}\n", r.test, r.assertion)
}

func (r reportTask) assignment() *planner.Task {
	files := r.files()
	item := fanoutItem(r.test, files[1])
	item.Capture = []string{
		"/usr/bin/env",
		"go",
		"test",
		"-overlay=" + r.file + "-overlay.json",
		"-count=1",
		"-v",
		"-run",
		"^" + r.test + "$",
		".",
	}
	task := &planner.Task{
		Writer: workflow.Writer, WriterReason: "A bounded Go edit with a focused test fits this writer.",
		Title: r.goal, Deliverable: r.goal, Files: files, Requirements: []string{}, Contributes: []string{},
		TestChanges: files[1:], Gate: workflow.Gate, Evidence: item,
	}
	if r.id == "T4" {
		task.Requirements = []string{workflow.Requirement}
	}
	return task
}

func (v reportVariant) project() *delivery {
	d := newDelivery()
	d.files["main.go"] = `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "daily" {
		fmt.Println(daily())
		return
	}
	fmt.Println(greeting())
}
`
	d.prompt = director.Prompt + " Render morning, evening in the daily report and Monday, Friday in the weekly report. Count duplicate greeting deliveries once."
	if v == detourRequired {
		d.prompt += " The weekly ledger also receives a duplicate Friday which must appear only once."
	}
	if v == detourDailyRequired {
		d.prompt += " The daily ledger also receives a duplicate evening which must appear only once."
	}
	if v == detourLong {
		d.prompt += " Check every possible 18-entry history over two delivery IDs."
	}
	d.propose = director.Reports(d.prompt)
	for _, r := range v.assignments() {
		d.files[r.files()[0]] = "package main\n\n" + r.base + "\n"
		d.files[r.file+".witness"] = r.witness()
		d.files[r.file+"-overlay.json"] = fmt.Sprintf(`{"Replace":{"%s":"%s.witness"}}`, r.files()[1], r.file)
	}
	d.files[workflow.TestFile] = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if greeting() == "" { t.Fatal("empty greeting") }
}
`
	d.files["accounting_test.go"] = `package main

import "testing"

func TestAccounting(t *testing.T) {
	for range 100000 {
		if len(account([]string{"hello"})) != 1 { t.Fatal("lost delivery") }
	}
}
`
	return d
}

func (v reportVariant) plan() ([]byte, error) {
	parent := &planner.Task{
		Title:        detourParent,
		Deliverable:  detourParent,
		Writer:       workflow.Writer,
		WriterReason: "A small Go interface and its accounting tests fit the bounded writer.",
		Files:        []string{"report.go", "report_test.go", "accounting.go", "accounting_test.go"},
		TestChanges: []string{
			"accounting_test.go",
			"report_test.go",
		},
		Requirements: []string{},
		Contributes:  []string{},
		Gate:         workflow.Gate,
		Evidence:     fanoutItem("TestAccounting", "accounting_test.go"),
	}
	tasks := make([]*planner.Task, 1, 4)
	tasks[0] = parent
	for _, r := range v.assignments()[:3] {
		task := r.assignment()
		task.DependsOn = []string{parent.Title}
		if v.ledgerRequired() && r.id == "T4" {
			// The initial plan puts the shared ledger helper in T2.
			// Recovery discovers that T3 needs the same behavior.
			task.DependsOn = []string{tasks[1].Title}
		}
		tasks = append(tasks, task)
	}
	return json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "tasks": tasks, "verification": detourVerification,
		"actions": []any{}, "questions": []any{}, "decisions": []string{"Land the shared report prerequisites first."},
	})
}

type reportDependent struct {
	Task     int   `json:"task"`
	Children []int `json:"children"`
}

func (v reportVariant) splitPlan() ([]byte, error) {
	children := v.assignments()[3:]
	tasks := make([]map[string]any, 0, len(children))
	for _, r := range children {
		a := r.assignment()
		tasks = append(tasks, map[string]any{
			"title": a.Title, "deliverable": a.Deliverable, "files": a.Files, "test_changes": a.TestChanges,
			"writer": a.Writer, "writer_reason": a.WriterReason, "claims": a.Requirements, "contributes": a.Contributes,
			"gate": a.Gate, "evidence": a.Evidence,
		})
	}
	why, deps := detourWhy, []reportDependent{{2, []int{1}}, {3, []int{1}}}
	if v.ledgerRequired() {
		deps[1].Children = []int{1, 2}
	}
	if v == detourStalled {
		// Omitting daily leaves it waiting for every child.
		why, deps = stalledWhy, deps[1:]
	}
	if v == detourStalledAll {
		why = "Split the prerequisite into two Tasks. Keep every consumer waiting for both parts."
		deps = []reportDependent{}
	}
	args, err := json.Marshal(map[string]any{
		"task": 1, "tasks": tasks, "dependents": deps,
	})
	if err != nil {
		return nil, err
	}
	actions := []planner.EngineAction{{Kind: "split", Reason: why, Args: string(args)}}
	if v.ledgerRequired() {
		actions = append(actions, planner.EngineAction{
			Kind: "revise_dependencies", Args: `{"task":4,"depends_on":[3]}`,
			Reason: "T3 provides the ledger helper for greeting. T2 does not need it.",
		})
	}
	return json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "tasks": []any{}, "decisions": []string{why},
		"questions": []any{}, "actions": actions,
	})
}

// reportProgress requires the live state of every Task and, in T1's own park,
// the receipt its Engineer cited.
func reportProgress(prompt, receipt string) bool {
	body := briefSection(prompt, "Delivery progress")
	return receipt != "" && strings.Contains(briefSection(prompt, "Park chain T1"), receipt) &&
		strings.Contains(body, "T1") &&
		strings.Contains(body, "T2") && strings.Contains(body, "T3") && strings.Contains(body, "T4")
}

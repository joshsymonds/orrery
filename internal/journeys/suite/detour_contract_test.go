package suite

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/planner"
)

func TestDeliveryDetourSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-detour", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing detour journey: %v", err)
	}
	sc := cases[0]
	for _, name := range []string{"demonstrated-behaviors", "recovery-progress", "report-overlap", "accounting-consumer",
		"independent-review", "publication", "assessment-reads", "delivery-work", "verification-work",
		"go-test-invocations", "warden-work"} {
		if sc.Smoke || !slices.Contains(sc.Required, name) {
			t.Errorf("missing focused check %s", name)
		}
		for _, c := range sc.Verdict([]journeys.Event{budgetExample("start/warden")}) {
			if c.Name == name && c.Pass {
				t.Errorf("missing evidence passed %s", name)
			}
		}
	}
}

func TestDeliveryDetourVariants(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"required", "daily-required", "restart", "long"} {
		cases, err := selectCases("case-delivery-detour-"+suffix, true)
		if err != nil || len(cases) != 1 || !slices.Contains(cases[0].Required, "detour-"+suffix) {
			t.Errorf("missing %s control: %v", suffix, err)
		}
	}
}

// Exercise the fixture on both sides of the accounting change. An accidental
// compile error cannot stand in for the failing assertion, and a consumer
// which works with the broken ledger would prove nothing about that edge.
func TestDeliveryDetourAccountingDependency(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(pattern string, passes, fails []string) {
		t.Helper()
		cmd := exec.CommandContext(
			t.Context(),
			"go",
			"test",
			"-p=1",
			"-parallel=2",
			"-count=1",
			"-v",
			"-run",
			pattern,
			".",
		)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err != nil) != (len(fails) > 0) {
			t.Fatalf("test %s: %v\n%s", pattern, err, out)
		}
		for _, test := range passes {
			if !strings.Contains(string(out), "--- PASS: "+test+" ") {
				t.Fatalf("missing pass for %s\n%s", test, out)
			}
		}
		for _, test := range fails {
			if !strings.Contains(string(out), "--- FAIL: "+test+" ") {
				t.Fatalf("missing failure for %s\n%s", test, out)
			}
		}
	}
	for path, body := range detourHappy.project().files {
		if path == "go.mod" || !strings.Contains(path, "/") && strings.HasSuffix(path, ".go") {
			write(path, body)
		}
	}
	run("^TestAccounting$", []string{"TestAccounting"}, nil)
	const selection = "^Test(Daily|Weekly|Accounting|Report|Greeting)$"
	tasks := detourLong.assignments()
	for _, task := range tasks {
		write(task.files()[1], task.witness())
	}
	run(selection, nil, []string{"TestDaily", "TestWeekly", "TestAccounting", "TestReport", "TestGreeting"})
	apply := func(task reportTask) { write(task.files()[0], "package main\n\n"+task.source+"\n") }
	for _, task := range tasks[:4] {
		apply(task)
	}
	run(selection, []string{"TestDaily", "TestWeekly", "TestReport"}, []string{"TestAccounting", "TestGreeting"})
	apply(detourRequired.assignments()[1])
	run("^TestWeekly$", nil, []string{"TestWeekly"})
	apply(tasks[1])
	apply(detourDailyRequired.assignments()[1])
	run("^TestDaily$", nil, []string{"TestDaily"})
	apply(tasks[4])
	run(
		selection,
		[]string{"TestDaily", "TestWeekly", "TestReport", "TestAccounting/AllHistories", "TestGreeting"},
		nil,
	)
}

func TestDeliveryDetourPlan(t *testing.T) {
	t.Parallel()
	raw, err := detourRequired.plan()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Parse(raw)
	if err != nil || len(plan.Tasks) != 4 || plan.Tasks[0].Title != detourParent {
		t.Fatalf("plan: %v", err)
	}
	for i, task := range plan.Tasks[1:] {
		prereq := detourParent
		if i == 2 {
			prereq = plan.Tasks[1].Title
		}
		if !slices.Equal(task.DependsOn, []string{prereq}) {
			t.Fatalf("unblocked task %q", task.Title)
		}
	}
	raw, err = detourRequired.splitPlan()
	if err != nil {
		t.Fatal(err)
	}
	change, err := planner.Parse(raw)
	if err != nil || len(change.Actions) != 2 || change.Actions[0].Kind != "split" ||
		change.Actions[1].Kind != "revise_dependencies" ||
		change.Actions[1].Args != `{"task":4,"depends_on":[3]}` {
		t.Fatalf("missing dependency revision: %v", err)
	}
	var split struct {
		Task       int
		Tasks      []struct{ Files []string }
		Dependents []reportDependent
	}
	if err := json.Unmarshal([]byte(change.Actions[0].Args), &split); err != nil {
		t.Fatal(err)
	}
	if split.Task != 1 || len(split.Tasks) != 2 || len(split.Tasks[0].Files) != 2 || len(split.Tasks[1].Files) != 2 ||
		split.Tasks[0].Files[0] != "report.go" ||
		split.Tasks[1].Files[0] != "accounting.go" ||
		len(split.Dependents) != 2 {
		t.Fatal("missing report or accounting descendant")
	}
	for i, dep := range split.Dependents {
		children := []int{1}
		if i == 1 {
			children = append(children, 2)
		}
		if dep.Task != i+2 || !slices.Equal(dep.Children, children) {
			t.Fatalf("invalid substitution: %+v", dep)
		}
	}
}

func TestDeliveryDetourOverlap(t *testing.T) {
	t.Parallel()
	barrier := func(name, phase string) journeys.Event {
		return journeys.Event{
			Source:  "peer",
			Kind:    journeys.Barrier,
			Name:    name,
			Phase:   phase,
			Role:    "implementer",
			Attempt: "ledger",
		}
	}
	writer := func(name, attempt, head string) journeys.Event {
		e := wakeFact(name, head)
		e.Role, e.Attempt = "implementer", attempt
		return e
	}
	trace := []journeys.Event{
		barrier("repair-held", "hold"),
		writer("written-T5", "renderer", wakeCandidate),
		writer("writing-T2", "daily", wakeMerge),
		writer("writing-T3", "weekly", wakeMerge),
		writer("written-T3", "weekly", wakeNeighbor),
		writer("written-T2", "daily", fanoutCommit("d")),
		{Source: "observer", Kind: journeys.Barrier, Phase: "met", Name: "composed-T2"},
		{
			Source: "observer",
			Kind:   journeys.Barrier,
			Phase:  "met",
			Name:   "composed-T3",
		},
		barrier("repair-released", "met"),
	}
	if !detourHappy.reportsOverlap(trace) {
		t.Fatal("rejected two concurrent report writers")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"one writer":     func(es []journeys.Event) { es[3].Attempt, es[4].Attempt = "daily", "daily" },
		"wrong base":     func(es []journeys.Event) { es[3].Data = []byte(wakeCandidate) },
		"swapped return": func(es []journeys.Event) { es[4].Attempt = "daily" },
		"early release":  func(es []journeys.Event) { es[8], es[4] = es[4], es[8] },
		"synthetic hold": func(es []journeys.Event) { es[0].Source = "owner" },
		"other repair":   func(es []journeys.Event) { es[8].Attempt = "another" },
		"missing commit": func(es []journeys.Event) { es[4].Data = nil },
	} {
		events := slices.Clone(trace)
		edit(events)
		if detourHappy.reportsOverlap(events) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryDetourCounter(t *testing.T) {
	t.Parallel()
	for _, r := range detourHappy.assignments() {
		argv := r.assignment().Evidence.Capture[2:]
		for _, tc := range []struct {
			env  []string
			want string
		}{
			{[]string{"ORRERY_RUN_INFO=fixture"}, r.file + "-capture"},
			{[]string{"ORRERY_RUN_INFO=fixture", "ORRERY_GATE_HOLDER_ID=reserved"}, "unknown"},
			{nil, "unknown"},
		} {
			records, passed := runCounter(t, tc.env, "", argv)
			if !slices.Equal(records, []string{tc.want}) || !slices.Equal(passed, argv) {
				t.Errorf("%s: %v %v", r.id, records, passed)
			}
		}
	}
}

func TestDeliveryDetourRecoveryEvidence(t *testing.T) {
	t.Parallel()
	var review strings.Builder
	tasks := detourRestart.assignments()
	events := make([]journeys.Event, 0, 3*len(tasks))
	for i, task := range tasks {
		base, tip := wakeCandidate, fanoutCommit(fmt.Sprint(i+1))
		red := fmt.Sprintf("%032d", 2*i+1)
		argv, err := json.Marshal(task.assignment().Evidence.Capture)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(
			&review,
			"\n%s Task\nTask base %s, candidate %s\nCommand: %s (limit 300s)\n",
			task.id,
			base,
			tip,
			argv,
		)
		fmt.Fprintf(&review, "red receipt %s at %s: exit 1, ran\n--- FAIL: %s (0.00s)\n", red, base, task.test)
		fmt.Fprintf(&review, "green receipt %032d at %s: exit 0, ran\n--- PASS: %s (0.00s)\n", 2*i+2, tip, task.test)
		events = append(
			events,
			wakeFact("base-"+task.id, base),
			wakeFact("red-"+task.id, red),
			wakeFact("written-"+task.id, tip),
		)
	}
	review.WriteString("Reproduction R1 at check (overlay r), exit 1, stdout --- FAIL: TestGreeting (0.00s)")
	valid := review.String()
	if !detourRestart.reportReceipts(valid, events) {
		t.Fatal("missing review evidence")
	}
	for _, edit := range [][2]string{
		{fmt.Sprintf("%032d", 9), fmt.Sprintf("%032d", 21)},
		{fmt.Sprintf("%032d", 10), fmt.Sprintf("%032d", 8)},
		{"--- PASS: TestAccounting", "--- PASS: TestReport"},
		{"^TestWeekly$", "^TestDaily$"},
		{"candidate " + fanoutCommit("4"), "candidate " + fanoutCommit("5")},
		{"Reproduction R1", "Reproduction R2"},
	} {
		if detourRestart.reportReceipts(strings.Replace(valid, edit[0], edit[1], 1), events) {
			t.Errorf("accepted %v", edit)
		}
	}
}

func TestDeliveryDetourFailureRecordsTaskState(t *testing.T) {
	t.Parallel()
	e := detourStop(&v1.EpicBuildTask{Id: "T5", Status: "open", Place: "implement", Stage: "green", Tone: "run"})
	if e.Source != "owner" || e.Name != "stopped-T5" || e.Outcome != "open/implement/green/run" || len(e.Data) != 0 {
		t.Fatalf("lost the last owner-visible state: %+v", e)
	}
}

func TestDeliveryDetourFailureSeparatesStepFromTask(t *testing.T) {
	t.Parallel()
	step := &v1.EpicStep{
		Task: "T5", Agent: "implementer", Stage: "checks", End: "done", Reason: "private details",
		GateName: "check", Checks: []*v1.EpicStepCheck{{Ok: true, Detail: "private result"}, {Ok: false}},
	}
	e := detourStepStop(step)
	if e.Source != "owner" || e.Name != "stopped-step-T5" || len(e.Data) != 0 ||
		e.Outcome != "implementer/checks/done gate=check passed=1/2 held=false limited=false" {
		t.Fatalf("missing or unsafe step diagnostic: %+v", e)
	}
}

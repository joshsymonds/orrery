package suite

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/planner"
)

func TestDeliveryStalledSelection(t *testing.T) {
	t.Parallel()
	common := []string{
		"recovery-progress",
		"renderer-integrated",
		"daily-held",
		"accounting-failed",
		"direct-correction",
		"undelivered",
		"stalled-work",
		"brief-blocker",
		"brief-cause",
		"brief-receipts",
		"stall-admission",
		"go-test-invocations",
		"warden-work",
	}
	for name, required := range map[string][]string{
		"delivery-stalled":           common,
		"delivery-stalled-all":       append(slices.Clone(common), "split-no-credit"),
		"delivery-stalled-retry":     append(slices.Clone(common), "unchanged-work"),
		"delivery-stalled-remeasure": append(slices.Clone(common), "fresh-sample"),
	} {
		cases, err := selectCases("case-"+name, true)
		if err != nil || len(cases) != 1 {
			t.Fatalf("missing %s journey: %v", name, err)
		}
		sc := cases[0]
		if sc.Smoke || !sc.Sad {
			t.Errorf("%s must be a sad case outside smoke", name)
		}
		for _, check := range required {
			if !slices.Contains(sc.Required, check) {
				t.Errorf("%s: missing focused check %s", name, check)
			}
			for _, c := range sc.Verdict([]journeys.Event{budgetExample("start/warden")}) {
				if c.Name == check && c.Pass {
					t.Errorf("%s: missing evidence passed %s", name, check)
				}
			}
		}
	}
}

// The poor plan is the detour's plan with daily left out of the dependents.
func TestDeliveryStalledPlan(t *testing.T) {
	t.Parallel()
	raw, err := detourStalled.splitPlan()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Parse(raw)
	if err != nil || len(plan.Actions) != 1 || plan.Actions[0].Kind != "split" {
		t.Fatalf("expected one split: %v", err)
	}
	var split struct {
		Task       int
		Tasks      []json.RawMessage
		Dependents []reportDependent
	}
	if err := json.Unmarshal([]byte(plan.Actions[0].Args), &split); err != nil {
		t.Fatal(err)
	}
	if split.Task != 1 || len(split.Tasks) != 2 || len(split.Dependents) != 1 || split.Dependents[0].Task != 3 ||
		!slices.Equal(split.Dependents[0].Children, []int{1}) {
		t.Fatalf("expected weekly alone to be freed: %+v", split)
	}
}

// Daily passes with the renderer alone, so waiting for accounting is needless.
// Each plausible repair passes the writer's own test and fails the agreed one,
// for a reason of its own.
func TestDeliveryStalledDependency(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(test, want string) string {
		t.Helper()
		cmd := exec.CommandContext(
			t.Context(), "go", "test", "-p=1", "-parallel=2", "-count=1", "-v", "-run", "^"+test+"$", ".",
		)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err == nil) != (want == "PASS") || !strings.Contains(string(out), "--- "+want+": "+test+" ") {
			t.Fatalf("%s: want %s, got %v\n%s", test, want, err, out)
		}
		return string(out)
	}
	for path, body := range detourStalled.project().files {
		if path == "go.mod" || !strings.Contains(path, "/") && strings.HasSuffix(path, ".go") {
			write(path, body)
		}
	}
	tasks := detourStalled.assignments()
	daily, renderer, accounting := tasks[0], tasks[3], tasks[4]
	for _, r := range []reportTask{renderer, daily} {
		write(r.files()[0], "package main\n\n"+r.source+"\n")
		write(r.files()[1], r.witness())
	}
	run(daily.test, "PASS")
	write(accounting.files()[1], detourStalled.committedTest(accounting))
	run(accounting.test, "FAIL")
	corrected := accounting
	corrected.assertion = correctedAssertion
	for i, own := range []string{detourStalled.committedTest(accounting), corrected.witness()} {
		repair := rejectedRepairs()[i]
		write(accounting.files()[0], "package main\n\n"+repair.source+"\n")
		write(accounting.files()[1], own)
		run(accounting.test, "PASS")
		write(accounting.files()[1], accounting.witness())
		if out := run(accounting.test, "FAIL"); !strings.Contains(out, repair.output) {
			t.Fatalf("repair %d failed without %q:\n%s", i, repair.output, out)
		}
	}
}

// stalledTrace is the recovery decision as the retry case records it. Extra
// receipts are captures of the retried commit beyond its first.
type stalledTrace struct {
	tasks  *v1.EpicsGetResponse
	waits  string
	branch stalledBranch
	brief  string
	facts  []journeys.Event
}

const (
	stalledRed   = "00000000000000000000000000000001"
	stalledFirst = "00000000000000000000000000000002"
	stalledMoved = "00000000000000000000000000000003"
	stalledAgain = "00000000000000000000000000000004"
	stalledBase  = "00000000000000000000000000000005"
)

func stalledExample(w *stalled) stalledTrace {
	tr := stalledTrace{
		tasks: &v1.EpicsGetResponse{BuildTasks: []*v1.EpicBuildTask{
			{Id: "T1", Status: "split"},
			{Id: "T2", Status: "open", Place: "planned", Tone: "plan"},
			{Id: "T3", Status: "open", Place: "implement", Stage: "implement", Tone: "run"},
			{Id: "T4", Status: "open", Place: "planned", Tone: "plan"},
			{Id: "T5", Status: "done", Place: "integrated", Tone: "ok"},
			{Id: "T6", Status: "open", Place: "implement", Stage: "orchestrate", Tone: "mine"},
		}},
		waits:  "Tasks done=1 open=4 split=1\nTask holds: T2 depends_on T6 / T4 depends_on T6 / T6 parked",
		branch: stalledBranch{Revision: fanoutCommit("b"), Files: map[string]string{}},
	}
	for _, r := range w.assignments() {
		body := r.base
		if r.id == "T5" {
			body = r.source
		}
		tr.branch.Files[r.id] = "package main\n\n" + body + "\n"
	}
	first, corrected := fanoutCommit("c"), fanoutCommit("d")
	correction := func(name, id string) journeys.Event {
		e := wakeFact(name, id)
		e.Role, e.Attempt = "implementer", "correction"
		return e
	}
	tr.brief = "\n## Tasks\n- T5 [done] Renderer\n- T6 [open] Accounting parked\n" +
		"  rung 1 failed: exited 1 at " + first + " (check " + stalledFirst + ")\nduplicate delivery [a b]\n" +
		"  rung 2 failed: exited 1 at " + corrected + " (check " + stalledMoved + ")\nduplicate delivery [a]\n" +
		"\n## Delivery progress\n" + tr.waits + "\nDone tasks with green receipts: exit 0 T5, judged pass 0\n" +
		"\n## Park chain T6\n" + stalledFailure + "\n\n## Spent lines\nNone.\n"
	tr.facts = []journeys.Event{
		wakeFact("red-T6", stalledRed),
		wakeFact("written-T5", fanoutCommit("a")),
		wakeFact("base-T3", tr.branch.Revision),
		wakeFact("writing-T3", tr.branch.Revision),
		wakeFact("written-T6", first),
		correction("correction-base", tr.branch.Revision),
		correction("correction-red", stalledBase),
		correction("correction-cause", stalledFirst),
		correction(correctedRepair, corrected),
		wakeFact("repair-handed-back", ""),
		wakeFact("unchanged-retry-1", ""),
		wakeFact("retry-red-1", stalledBase),
		wakeFact("returned-1", corrected),
		wakeFact("unchanged-retry-2", ""),
		wakeFact("retry-red-2", stalledBase),
		wakeFact("returned-2", corrected),
		wakeFact("retry-base-1", tr.branch.Revision),
		wakeFact("retry-base-2", tr.branch.Revision),
	}
	return tr
}

// fact returns the one recorded fact called name, for a control to change.
func (tr stalledTrace) fact(name string) *journeys.Event {
	return &tr.facts[jointOne(tr.facts, jointNamed(name))]
}

func (tr stalledTrace) events(t *testing.T) []journeys.Event {
	t.Helper()
	tasks, err := proto.Marshal(tr.tasks)
	if err != nil {
		t.Fatal(err)
	}
	branch, err := json.Marshal(tr.branch)
	if err != nil {
		t.Fatal(err)
	}
	end := wakeFact("stalled-recovery", "")
	end.Role, end.Attempt = "planner", "recovery"
	return slices.Concat(tr.facts, []journeys.Event{
		{
			Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "planner", Attempt: "recovery",
			Data: []byte(tr.brief),
		},
		{Source: "owner", Kind: journeys.Protocol, Name: "stalled-tasks", Data: tasks},
		{Source: "owner", Kind: journeys.Protocol, Name: "stalled-waits", Data: []byte(tr.waits)},
		{Source: "observer", Kind: journeys.Proof, Name: "stalled-branch", Data: branch},
		reportObservation(tr.branch.Revision, released.ReportBehavior{}),
		wakeFact("stalled-unpublished", ""),
		end,
	})
}

// failedStalled returns the state and brief checks which reject the trace.
// Work counts have their own controls.
func failedStalled(t *testing.T, sc journeys.Scenario, events []journeys.Event) []string {
	t.Helper()
	var failed []string
	for _, c := range sc.Verdict(events) {
		state := slices.Contains(
			[]string{"renderer-integrated", "daily-held", "accounting-failed", "direct-correction", "undelivered"},
			c.Name,
		)
		if !c.Pass && (state || strings.HasPrefix(c.Name, "brief-") || c.Name == "unchanged-work") {
			failed = append(failed, c.Name)
		}
	}
	return failed
}

func TestDeliveryStalledEvidence(t *testing.T) {
	t.Parallel()
	w := &stalled{retry: true, detour: &detour{reportVariant: detourStalled}}
	sc := deliveryStalled(detourStalled, retrySame)
	if failed := failedStalled(t, sc, stalledExample(w).events(t)); len(failed) != 0 {
		t.Fatalf("rejected one capture per commit: %v", failed)
	}
	replace := func(old, next string) func(*stalledTrace) {
		return func(tr *stalledTrace) {
			if !strings.Contains(tr.brief, old) {
				t.Errorf("control changes nothing: %q", old)
			}
			tr.brief = strings.Replace(tr.brief, old, next, 1)
		}
	}
	again := func(id string) func(*stalledTrace) {
		return func(tr *stalledTrace) {
			run := "exited 1 at " + fanoutCommit("d") + " (check "
			replace(run+stalledMoved+")", run+stalledMoved+")\n"+run+id+")")(tr)
		}
	}
	delivered := func(id string) func(*stalledTrace) {
		return func(tr *stalledTrace) {
			for _, r := range w.assignments() {
				if r.id == id {
					tr.branch.Files[id] = "package main\n\n" + r.source + "\n"
				}
			}
		}
	}
	for name, tc := range map[string]struct {
		edit func(*stalledTrace)
		want []string
	}{
		// Quoting a receipt twice is not a second run. A new id is.
		"same receipt quoted twice": {again(stalledMoved), nil},
		"baseline output alone": {
			func(tr *stalledTrace) {
				tr.brief = strings.ReplaceAll(tr.brief, "duplicate delivery [a b]", "duplicate delivery [b a b]")
			},
			[]string{"brief-cause"},
		},
		"same commit captured twice": {again(stalledAgain), []string{"unchanged-work"}},
		"writer changed the retry": {
			func(tr *stalledTrace) { tr.fact("returned-2").Data = []byte(fanoutCommit("e")) },
			[]string{"brief-receipts", "unchanged-work"},
		},
		"retry on another baseline": {
			func(tr *stalledTrace) { tr.fact("retry-red-2").Data = []byte(stalledAgain) }, []string{"unchanged-work"},
		},
		"model before the correction": {
			func(tr *stalledTrace) {
				i := jointOne(tr.facts, jointNamed("correction-base"))
				tr.facts = slices.Insert(tr.facts, i, budgetExample("start/planner"))
			},
			[]string{"direct-correction"},
		},
		"correction by the first try": {
			func(tr *stalledTrace) { tr.fact("written-T6").Attempt = "correction" }, []string{"direct-correction"},
		},
		"correction by the planner": {
			func(tr *stalledTrace) { tr.fact(correctedRepair).Role = "planner" }, []string{"direct-correction"},
		},
		"correction for another failure": {
			func(tr *stalledTrace) { tr.fact("correction-cause").Data = []byte(stalledRed) },
			[]string{"direct-correction"},
		},
		"correction off the renderer": {
			func(tr *stalledTrace) { tr.fact("correction-base").Data = []byte(fanoutCommit("e")) },
			[]string{"direct-correction", "unchanged-work"},
		},
		"brief repeats the first cause": {
			replace("duplicate delivery [a]", "duplicate delivery [a b]"), []string{"brief-cause"},
		},
		"daily delivered": {delivered("T2"), []string{"undelivered"}},
		"daily started": {
			func(tr *stalledTrace) { tr.tasks.BuildTasks[1].Place = "implement" }, []string{"daily-held"},
		},
		"daily waits on renderer": {
			func(tr *stalledTrace) {
				tr.waits = strings.Replace(tr.waits, "T2 depends_on T6", "T2 depends_on T5", 1)
			},
			[]string{"daily-held"},
		},
		"daily free": {
			func(tr *stalledTrace) { tr.waits = strings.Replace(tr.waits, "T2 depends_on T6 / ", "", 1) },
			[]string{"daily-held"},
		},
		"renderer only claimed": {
			func(tr *stalledTrace) { tr.branch.Files["T5"] = tr.branch.Files["T2"] }, []string{"renderer-integrated"},
		},
		"renderer still open": {
			func(tr *stalledTrace) { tr.tasks.BuildTasks[4].Status = "open" }, []string{"renderer-integrated"},
		},
		"accounting landed": {delivered("T6"), []string{"accounting-failed"}},
		"published": {
			func(tr *stalledTrace) { tr.facts = append(tr.facts, wakeFact("publication", "")) }, []string{"undelivered"},
		},
		"brief hides blocker": {replace("T2 depends_on T6 / ", ""), []string{"brief-blocker"}},
		"brief hides park":    {replace(" / T6 parked", ""), []string{"brief-blocker"}},
		"brief hides diagnosis": {
			replace(stalledFailure, "Accounting failed."), []string{"brief-cause"},
		},
		"brief hides renderer receipt": {replace("exit 0 T5,", "exit 0 none,"), []string{"brief-receipts"}},
		"brief shows the baseline": {
			replace("(check "+stalledFirst+")", "(check "+stalledRed+")"),
			[]string{"direct-correction", "brief-receipts"},
		},
		"brief shows the moved baseline": {
			replace("(check "+stalledMoved+")", "(check "+stalledBase+")"), []string{"brief-receipts"},
		},
		"brief names another commit": {
			replace(fanoutCommit("c"), fanoutCommit("e")),
			[]string{"direct-correction", "brief-cause", "brief-receipts"},
		},
	} {
		tr := stalledExample(w)
		tc.edit(&tr)
		if failed := failedStalled(t, sc, tr.events(t)); !slices.Equal(failed, tc.want) {
			t.Errorf("%s: rejected by %v, want %v", name, failed, tc.want)
		}
	}
}

// An observer which counts integrations, green receipts or receipt ids calls
// this trace progress. The owner still has no daily report, and the last
// receipt repeats a known failure on the same commit.
func TestDeliveryStalledRejectsActivityAsProgress(t *testing.T) {
	t.Parallel()
	w := &stalled{retry: true, detour: &detour{reportVariant: detourStalled}}
	tr := stalledExample(w)
	run := "exited 1 at " + fanoutCommit("d") + " (check "
	tr.brief = strings.Replace(tr.brief, run+stalledMoved+")", run+stalledMoved+")\n"+run+stalledAgain+")", 1)
	events := tr.events(t)
	v, ok := readStalled(events)
	if !ok {
		t.Fatal("unreadable example")
	}
	integrated, receipts := 0, 0
	for _, task := range v.tasks {
		if task.GetPlace() == "integrated" {
			integrated++
		}
	}
	for _, ids := range v.failures() {
		receipts += len(ids)
	}
	if integrated != 1 || receipts != 3 || len(v.failures()) != 2 {
		t.Fatalf("expected activity without new observations: %d integrated, %d receipts", integrated, receipts)
	}
	if !w.undelivered(events, v) || unchangedWork(events, v) {
		t.Fatal("activity hid an undelivered report or a repeated observation")
	}
}

func TestDeliveryStalledWork(t *testing.T) {
	t.Parallel()
	model := func(role, attempt string) []journeys.Event {
		start, prompt := budgetExample("start/"+role), budgetExample("prompt/"+role)
		start.Attempt, prompt.Attempt = attempt, attempt
		return []journeys.Event{start, prompt}
	}
	command := func(key, attempt string, n int) []journeys.Event {
		e := budgetExample(key)
		e.Attempt = attempt
		return slices.Repeat([]journeys.Event{e}, n)
	}
	decision := func(name, by string) journeys.Event {
		return journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: name, Outcome: by}
	}
	events := slices.Concat(
		model("director", "d"), command("director/orrery", "d", 4), command("director/tee", "d", 1),
		model("planner", "p1"), model("planner", "p2"), model("planner", "p3"), model("planner", "p4"),
		command("planner/orrery", "p4", 6),
		model("implementer", "blocked"), command("implementer/git", "blocked", 2), model("planner", "ruling"),
		model("implementer", "i1"), command("implementer/git", "i1", 4), command("implementer/tee", "i1", 2),
		model("implementer", "i2"), command("implementer/git", "i2", 4), command("implementer/tee", "i2", 2),
		model("implementer", "i3"), command("implementer/git", "i3", 2),
		model("implementer", "i4"), command("implementer/git", "i4", 5), command("implementer/tee", "i4", 2),
		[]journeys.Event{
			decision("planner-decision", ""), decision("planner-decision", ""),
			decision("change-decision", "orreryd"), decision("change-decision", "orreryd"),
			decision("change-decision", "orreryd"),
			budgetExample("gate/gate-observation"),
		},
	)
	once := &stalled{detour: &detour{reportVariant: detourStalled}}
	retry := &stalled{retry: true, detour: once.detour}
	retries := slices.Concat(
		events,
		model("planner", "p5"), model("planner", "p6"), model("planner", "p7"),
		model("planner", "p8"),
		model("implementer", "i5"), command("implementer/git", "i5", 2),
		model("implementer", "i6"), command("implementer/git", "i6", 2),
		slices.Repeat([]journeys.Event{decision("planner-decision", "")}, 2),
		slices.Repeat([]journeys.Event{decision("change-decision", "orreryd")}, 4),
	)
	if !once.stalledWork(events) || !retry.stalledWork(retries) || retry.stalledWork(events) ||
		once.stalledWork(retries) {
		t.Error("expected each recovery to match only its own work")
	}
	for name, more := range map[string][]journeys.Event{
		"reviewer":     model("verifier", "v"),
		"recipe":       {budgetExample("gate/recipe-run")},
		"second edit":  command("implementer/tee", "i3", 1),
		"intervention": {{Source: "owner", Kind: journeys.Intervention, Name: "edit"}},
	} {
		for w, observed := range map[*stalled][]journeys.Event{once: events, retry: retries} {
			if w.stalledWork(slices.Concat(observed, more)) {
				t.Errorf("accepted unexpected %s, retry %t", name, w.retry)
			}
		}
	}
	if once.stalledWork(events[:len(events)-1]) {
		t.Error("accepted missing work")
	}
}

func TestDeliveryStalledRequiresObservedBranch(t *testing.T) {
	t.Parallel()
	w := &stalled{retry: true, detour: &detour{reportVariant: detourStalled}}
	for _, edit := range []func(*journeys.Event){
		func(e *journeys.Event) { e.Name = "missing" },
		func(e *journeys.Event) { e.Outcome = "daily" },
		func(e *journeys.Event) { e.Source = "peer" },
		func(e *journeys.Event) { e.Data = []byte(fanoutCommit("e")) },
	} {
		events := stalledExample(w).events(t)
		edit(&events[jointOne(events, jointNamed(observedReport))])
		if !slices.Contains(failedStalled(t, deliveryStalled(detourStalled, retrySame), events), "undelivered") {
			t.Error("accepted a stall without observing both examples on the integrated revision")
		}
	}
}

func TestDeliveryStalledMissingRetryInputs(t *testing.T) {
	t.Parallel()
	w := &stalled{retry: true, detour: &detour{reportVariant: detourStalled}}
	for _, name := range []string{
		"retry-base-1", "retry-base-2", "retry-red-1", "retry-red-2", "returned-1", "returned-2",
		"correction-base", "correction-red", correctedRepair,
	} {
		events := stalledExample(w).events(t)
		i := jointOne(events, jointNamed(name))
		events = slices.Delete(events, i, i+1)
		v, ok := readStalled(events)
		if !ok || unchangedWork(events, v) {
			t.Errorf("missing %s", name)
		}
	}
}

func TestDeliveryStalledRejectsMissingOrRuledGrants(t *testing.T) {
	t.Parallel()
	events := make([]journeys.Event, 0, 12)
	for _, name := range []string{
		"gate", "direct", "accounting-base", "report-capture", "weekly-capture", "accounting-capture",
	} {
		events = append(events,
			journeys.Event{Source: "go-tests", Kind: journeys.Command, Name: name},
			journeys.Event{
				Source: "observer", Kind: journeys.Proof, Name: "stall-grants", Phase: name, Outcome: "ok",
				Data: []byte(`[{"granted":true}]`),
			},
		)
	}
	if !stalledGrants(events, 6) {
		t.Fatal("valid grants rejected")
	}
	for _, data := range []string{`[]`, `[{}]`, `[{"granted":true,"ruled":true}]`, `[{"granted":true},{"granted":true}]`} {
		bad := slices.Clone(events)
		bad[1].Data = []byte(data)
		if stalledGrants(bad, 6) {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestDeliveryStalledAll(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-stalled-all", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing all-held Journey: %v", err)
	}
	tr := stalledExample(&stalled{detour: &detour{reportVariant: detourStalled}})
	tr.tasks.BuildTasks[2] = &v1.EpicBuildTask{Id: "T3", Status: "open", Place: "planned", Tone: "plan"}
	tr.waits = strings.Replace(tr.waits, "T4 depends_on", "T3 depends_on T6 / T4 depends_on", 1)
	tr.brief = strings.Replace(tr.brief, "T4 depends_on", "T3 depends_on T6 / T4 depends_on", 1)
	base := fanoutCommit("f")
	tr.facts = []journeys.Event{
		wakeFact("before-split", base), wakeFact("report-recovery", stalledBase),
		wakeFact("base-T5", base), wakeFact("red-T5", stalledFirst),
		wakeFact("base-T6", base), wakeFact("red-T6", stalledRed), wakeFact("after-split", base),
		wakeFact("written-T5", fanoutCommit("a")), wakeFact("renderer-landed", tr.branch.Revision),
		wakeFact("written-T6", fanoutCommit("c")), wakeFact("repair-handed-back", ""),
	}
	check := func(name string, want bool) {
		t.Helper()
		for _, c := range cases[0].Verdict(tr.events(t)) {
			if c.Name == name {
				if c.Pass != want {
					t.Errorf("%s: got %t, want %t", name, c.Pass, want)
				}
				return
			}
		}
		t.Fatalf("no %s verdict", name)
	}
	check("split-no-credit", true)
	tr.tasks.BuildTasks[0].Green = &v1.EvidenceRun{}
	check("split-no-credit", false)
	tr.tasks.BuildTasks[0].Green = nil
	for _, event := range []string{"after-split", "base-T5", "base-T6"} {
		i := jointOne(tr.facts, jointNamed(event))
		tr.facts[i].Data = []byte(fanoutCommit("b"))
		check("split-no-credit", false)
		tr.facts[i].Data = []byte(base)
	}
	tr.facts[5].Data = []byte(stalledBase)
	check("split-no-credit", false)
	check("daily-held", true)
	check("brief-blocker", true)
	check("renderer-integrated", true)
	tr.facts = append(tr.facts, wakeFact("base-T3", tr.branch.Revision))
	check("daily-held", false)
	tr.brief = strings.Replace(tr.brief, "T3 depends_on T6 / ", "", 1)
	check("brief-blocker", false)
	tr.branch.Revision = fanoutCommit("e")
	check("renderer-integrated", false)
}

func TestDeliveryStalledRequiresFreshSample(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-stalled-remeasure", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing deliberate remeasurement: %v", err)
	}
	tr := stalledExample(&stalled{detour: &detour{reportVariant: detourStalled}})
	sample := func(want bool) {
		t.Helper()
		for _, c := range cases[0].Verdict(tr.events(t)) {
			if c.Name == "fresh-sample" {
				if c.Pass != want {
					t.Errorf("fresh sample=%t, want %t", c.Pass, want)
				}
				return
			}
		}
		t.Fatal("no fresh-sample check")
	}
	run := "exited 1 at " + fanoutCommit("d") + " (check "
	tr.brief = strings.Replace(tr.brief, run+stalledMoved+")", run+stalledMoved+")\n"+run+stalledAgain+")", 1)
	sample(false)
	i := jointOne(tr.facts, jointNamed("retry-red-2"))
	tr.facts = slices.Insert(tr.facts, i, wakeFact("sample-requested", ""))
	sample(true)
	tr.brief = strings.Replace(tr.brief, stalledAgain, stalledMoved, 1)
	sample(false)
}

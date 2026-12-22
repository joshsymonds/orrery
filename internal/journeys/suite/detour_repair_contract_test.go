package suite

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// The variant keeps every check of the single repair and adds its own.
func TestDeliveryDetourRepairsSelection(t *testing.T) {
	t.Parallel()
	one, err := selectCases("case-delivery-detour", true)
	if err != nil || len(one) != 1 {
		t.Fatalf("missing single repair: %v", err)
	}
	three, err := selectCases("case-delivery-detour-repairs", true)
	if err != nil || len(three) != 1 {
		t.Fatalf("missing repeated repair: %v", err)
	}
	sc := three[0]
	for _, name := range append(slices.Clone(one[0].Required), "detour-repairs") {
		if sc.Smoke || !slices.Contains(sc.Required, name) {
			t.Errorf("missing check %s", name)
		}
	}
	if !slices.Contains(sc.Groups, "detours") {
		t.Error("not selected with the other detours")
	}
	for _, c := range sc.Verdict([]journeys.Event{budgetExample("start/judge")}) {
		if c.Name == "detour-repairs" && c.Pass {
			t.Error("passed without observing a rejection")
		}
	}
}

// Both reports pass only if their actual events equal these budgets exactly.
// The difference is therefore the whole observed cost of two more repairs.
func TestDeliveryDetourRepairsCost(t *testing.T) {
	t.Parallel()
	added := func(one, three map[string]int) map[string]int {
		diff := map[string]int{}
		for _, counts := range []map[string]int{one, three} {
			for key := range counts {
				if n := three[key] - one[key]; n != 0 {
					diff[key] = n
				}
			}
		}
		return diff
	}
	if got := added(detourHappy.reportBudget(), detourRepairs.reportBudget()); !maps.Equal(got, map[string]int{
		"prompt/implementer": 2, "implementer/git": 8, "implementer/tee": 2,
		"start/judge": 2, "prompt/judge": 2, "judge/git": 2, "gate/package-gate": 2,
	}) {
		t.Errorf("unexpected model or command work: %v", got)
	}
	if got := added(detourHappy.goTests(), detourRepairs.goTests()); !maps.Equal(got, map[string]int{"gate": 2}) {
		t.Errorf("unexpected test executions: %v", got)
	}
	if got := detourRepairs.goTests()["daily-capture"]; got != 2 {
		t.Errorf("daily captures = %d", got)
	}
	one, three := detourHappy.assignments(), detourRepairs.assignments()
	if !slices.Equal(one, three) {
		t.Error("the variants deliver different work")
	}
}

// Run the package the way its gate does. Each edit must compile, answer the
// original failure and fail the unchanged witness for its own reason only.
func TestDeliveryDetourRepairsFailDistinctly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gate := func() (string, bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "test", "-p=1", "-parallel=2", "-count=1", ".")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return "gate exited 1\n" + string(out), err == nil
	}
	for path, body := range detourRepairs.project().files {
		if path == "go.mod" || !strings.Contains(path, "/") && strings.HasSuffix(path, ".go") {
			write(path, body)
		}
	}
	task := detourRepairs.assignments()[4]
	write(task.files()[1], task.testSource())
	repairs := rejectedRepairs()
	matches := func(out string) (got []int) {
		for i, r := range repairs {
			if _, err := r.gateFailure(out); err == nil {
				got = append(got, i)
			}
		}
		return got
	}
	out, passed := gate()
	if passed || !strings.Contains(out, "duplicate delivery [b a b]") || len(matches(out)) != 0 {
		t.Fatalf("original failure passed for a rejected repair\n%s", out)
	}
	for i, r := range repairs {
		write(task.files()[0], "package main\n\n"+r.source+"\n")
		if out, passed = gate(); passed || !slices.Equal(matches(out), []int{i}) {
			t.Errorf("repair %d matched %v\n%s", i+1, matches(out), out)
		}
	}
	write(task.files()[0], "package main\n\n"+task.source+"\n")
	if out, passed = gate(); !passed {
		t.Errorf("third repair failed\n%s", out)
	}
}

func repairsTrace() []journeys.Event {
	prompt := func(role, attempt, text string) journeys.Event {
		return journeys.Event{
			Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start",
			Role: role, Attempt: attempt, Data: []byte(text),
		}
	}
	barrier := func(name string) journeys.Event {
		return journeys.Event{
			Source:  "peer",
			Kind:    journeys.Barrier,
			Name:    name,
			Role:    "implementer",
			Attempt: "ledger",
		}
	}
	first, second := fanoutCommit("1"), fanoutCommit("2")
	failure := func(i int) string {
		return "gate exited 1\n--- FAIL: TestAccounting (0.00s)\n    accounting_test.go:7: " + rejectedRepairs()[i].output
	}
	judge := func(i int, commit string) journeys.Event {
		return prompt("judge", fmt.Sprintf("judge-%d", i),
			"The gate check ran at commit "+commit+", in step s.\n"+failure(i))
	}
	back := func(i int) journeys.Event {
		return prompt("implementer", "ledger", sentBack+"\n"+failure(i)+"\n"+rejectedRepairs()[i].reason)
	}
	return []journeys.Event{
		prompt("implementer", "ledger", "You implement task T6 of epic e\nduplicate delivery [b a b]"),
		wakeFact("red-T6", "receipt"),
		wakeFact(rejectedName(0), first),
		judge(0, first),
		wakeFact(triagedName(0), first),
		back(0),
		barrier("repair-held"),
		prompt("implementer", "daily", "You implement task T2 of epic e"),
		barrier("composed-T2"),
		barrier("composed-T3"),
		barrier("repair-released"),
		wakeFact(rejectedName(1), second),
		judge(1, second),
		wakeFact(triagedName(1), second),
		back(1),
		wakeFact("written-T6", fanoutCommit("3")),
		wakeFact("base-T4", fanoutCommit("4")),
		{Source: "reviewer", Name: ordinaryReviewEvent},
		{Source: "director", Name: "combined"},
		wakeFact("repair-gates", ""),
	}
}

func TestDeliveryDetourRepairsEvidence(t *testing.T) {
	t.Parallel()
	trace := repairsTrace()
	if !repairsObserved(trace) {
		t.Fatal("rejected two observed failures and a correction")
	}
	for i, e := range trace {
		if e.Name == "turn" && e.Attempt == "daily" {
			continue
		}
		if repairsObserved(slices.Delete(slices.Clone(trace), i, i+1)) {
			t.Errorf("accepted missing event %d %s", i, e.Name)
		}
	}
	replace := func(e *journeys.Event, old, text string) {
		e.Data = []byte(strings.ReplaceAll(string(e.Data), old, text))
	}
	repairs := rejectedRepairs()
	for name, edit := range map[string]func([]journeys.Event){
		"same failure twice":       func(es []journeys.Event) { replace(&es[14], repairs[1].output, repairs[0].output) },
		"original failure again":   func(es []journeys.Event) { replace(&es[5], "[a b]", "[b a b]") },
		"another failing test":     func(es []journeys.Event) { replace(&es[5], "TestAccounting", "TestDaily") },
		"no gate exit":             func(es []journeys.Event) { replace(&es[14], "gate exited 1", "") },
		"lost triage":              func(es []journeys.Event) { replace(&es[14], repairs[1].reason, "") },
		"triage of another commit": func(es []journeys.Event) { replace(&es[12], fanoutCommit("2"), fanoutCommit("1")) },
		"unchanged candidate":      func(es []journeys.Event) { es[15].Data = es[11].Data },
		"daily judged":             func(es []journeys.Event) { es[7].Role = "judge" },
		"daily rejected":           func(es []journeys.Event) { es[7].Data = []byte(sentBack) },
		"another writer":           func(es []journeys.Event) { es[14].Attempt = "replacement" },
		"rejected while held":      func(es []journeys.Event) { es[10], es[11] = es[11], es[10] },
	} {
		events := slices.Clone(trace)
		edit(events)
		if repairsObserved(events) {
			t.Errorf("accepted %s", name)
		}
	}
	// A second turn stays an error for every other variant and role.
	if got := len(detourHappy.singleTurns(trace)); got != len(trace) {
		t.Error("single repair excused a rejected gate")
	}
	if got := len(detourRepairs.singleTurns(trace)); got != len(trace)-sessionRepairs {
		t.Errorf("excused %d turns", len(trace)-got)
	}
}

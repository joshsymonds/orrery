package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// returnOfTasks returns a planner return of n tasks that each name the gate gate and the judge judge, and differ only in
// their title and file.
func returnOfTasks(n int, gate, judge string) json.RawMessage {
	tasks := make([]string, 0, n)
	for i := range n {
		proof := fmt.Sprintf(`{"writer":"feature","writer_reason":"Implement this part together.",`+
			`"primary":{"capture":["scripts/check"],"limit":60,"artifacts":[],"supplied":[],`+
			`"conclusion":"part %d works","judge":%q,"kind":"capture"},"additional_evidence":[]}`, i, judge)
		tasks = append(tasks, fmt.Sprintf(
			`{"title":"Task %d","deliverable":"part %d","files":["internal/part%d.go"],"requirements":["R1"],`+
				`"gate":%q,"evidence":%q}`, i, i, i, gate, proof))
	}
	return json.RawMessage(`{"status":"done","decisions":[],"tasks":[` + strings.Join(tasks, ",") +
		`],"outline":"the parts","questions":[],"verification":` + runnerSelection + `,"outcome":"work"}`)
}

// hostEpic returns an epic stored on the host remote, whose repository's project file defines the gate lint, with the
// environ that names a role file defining the judge sonnet-high.
func hostEpic(t *testing.T) (store.ChangeRow, []string) {
	t.Helper()
	epic, environ := scratchEpic(t)
	epic.Host = "remote"
	epic.Requirements = []store.ChangeRequirement{{ID: "R1"}}
	epic.Base = commitScratch(t, epic.Repository, projectLint)
	return epic, withRoles(t, environ, "sonnet-high")
}

// hostCallsOfCheck runs the planner return check of epic on plan, with every host read made through a recorder, and
// returns the check's refusals and the calls the host received.
func hostCallsOfCheck(
	t *testing.T, epic store.ChangeRow, environ []string, plan json.RawMessage,
) ([]string, []hostexectest.Call) {
	t.Helper()
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	resolve := NewResolver(environ, hostexec.Map{"remote": recorder})
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	return check(t.Context(), plan), recorder.Calls()
}

// A planner's return is checked in its step's loop, and every read of the check that reaches the epic's host is a call to
// that host. The check of a plan whose tasks all name one gate must ask the host about that gate once, so its host calls
// do not grow with the plan: on 2026-12-07 four plans of 10 to 16 tasks each resolved the same agent once per task, 44
// host calls each time, and their steps ended 23 to 45 minutes after their returns arrived.
func TestReturnCheckHostCallsDoNotGrowWithThePlansTasks(t *testing.T) {
	t.Parallel()
	epic, environ := hostEpic(t)
	oneRefusals, one := hostCallsOfCheck(t, epic, environ, returnOfTasks(1, "lint", "sonnet-high"))
	manyRefusals, many := hostCallsOfCheck(t, epic, environ, returnOfTasks(16, "lint", "sonnet-high"))
	if oneRefusals != nil || manyRefusals != nil {
		t.Fatalf("refusals of the 1-task plan = %q and of the 16-task plan = %q, want none", oneRefusals, manyRefusals)
	}
	if len(one) == 0 {
		t.Fatal("the check of the 1-task plan made no host call, so the test counts nothing")
	}
	if len(many) != len(one) {
		t.Errorf("the check of 16 tasks that name one gate and one judge made %d host calls, want the %d of 1 task",
			len(many), len(one))
	}
}

// countingResolver is a Resolver that counts the asks of each gate and judge name, and refuses every name as the real
// resolver refuses one it does not know.
type countingResolver struct {
	testResolver
	gates, judges map[string]int
}

// Gate counts the ask of name and refuses it as an unknown gate.
func (r countingResolver) Gate(_ context.Context, _ store.ChangeRow, name string) error {
	r.gates[name]++
	return fmt.Errorf("resolve gate: %w: %q", gates.ErrUnknown, name)
}

// Judge counts the ask of name and refuses it as an unknown role.
func (r countingResolver) Judge(_ context.Context, _ store.ChangeRow, name string) error {
	r.judges[name]++
	return fmt.Errorf("resolve judge: %w: %q", roles.ErrNoRole, name)
}

// A name asked once still refuses every task that names it: each task keeps its own gate line and judge line, with the
// answer the one ask gave.
func TestReturnCheckAsksEachNameOnceAndRefusesEveryTaskThatNamesIt(t *testing.T) {
	t.Parallel()
	resolve := countingResolver{gates: map[string]int{}, judges: map[string]int{}}
	epic := store.ChangeRow{ID: "orrery-1234567/demo", Requirements: []store.ChangeRequirement{{ID: "R1"}}}
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	got := check(t.Context(), returnOfTasks(3, "missing", "nobody"))
	var want []string
	for i := range 3 {
		want = append(
			want,
			fmt.Sprintf(`tasks[%d] "Task %d" gate: resolve gate: unknown gate: "missing"`, i, i),
			fmt.Sprintf(
				`tasks[%d] "Task %d" evidence.judge: resolve judge: no such role: "nobody"`,
				i,
				i,
			),
		)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("refusals = %q, want %q", got, want)
	}
	if want := map[string]int{"missing": 1}; !reflect.DeepEqual(resolve.gates, want) {
		t.Errorf("gate asks = %v, want %v", resolve.gates, want)
	}
	if want := map[string]int{"nobody": 1}; !reflect.DeepEqual(resolve.judges, want) {
		t.Errorf("judge asks = %v, want %v", resolve.judges, want)
	}
	// The next return is a new check: the names are asked again, so a file changed between two returns is read.
	check(t.Context(), returnOfTasks(2, "missing", "nobody"))
	if resolve.gates["missing"] != 2 || resolve.judges["nobody"] != 2 {
		t.Errorf("after a second return, gate asks = %v and judge asks = %v, want 2 of each",
			resolve.gates, resolve.judges)
	}
}

package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// userAgents returns the names of the agent files of the user's agent folder in the host tests, as many as the folder
// a planner's judge is read from in production holds. Resolving one name reads every one of them.
func userAgents() []string {
	return []string{
		"debugger", "fable-high", "fable-high-ro", "haiku-high", "haiku-high-ro", "haiku-medium", "haiku-medium-ro",
		"home-assistant-configurator", "opus-high", "opus-high-ro", "opus-xhigh", "opus-xhigh-ro", "sonnet-high",
		"sonnet-high-ro", "sonnet-low", "sonnet-low-ro",
	}
}

// returnOfTasks returns a planner return of n tasks that each name the gate gate and the judge judge, and differ only in
// their title and file.
func returnOfTasks(n int, gate, judge string) json.RawMessage {
	tasks := make([]string, 0, n)
	for i := range n {
		tasks = append(tasks, fmt.Sprintf(
			`{"title":"Task %d","deliverable":"part %d","files":["internal/part%d.go"],"requirements":["R1"],`+
				`"gate":%q,"evidence":{"capture":["scripts/check"],"limit":60,"artifacts":[],"supplied":[],`+
				`"conclusion":"part %d works","judge":%q,"kind":"capture"}}`, i, i, i, gate, i, judge))
	}
	return json.RawMessage(`{"status":"done","decisions":[],"tasks":[` + strings.Join(tasks, ",") +
		`],"outline":"the parts","questions":[],"outcome":"work"}`)
}

// hostEpic returns an epic stored on the host remote, whose repository's project file defines the gate lint and whose
// user agent folder holds userAgents(), with the environ that names its HOME.
func hostEpic(t *testing.T) (store.EpicRow, []string) {
	t.Helper()
	epic, environ := scratchEpic(t)
	epic.Host = "remote"
	epic.Requirements = []store.EpicRequirement{{ID: "R1"}}
	writeScratchFile(t, filepath.Join(epic.Repository, ".orrery", "project.toml"), projectLint)
	home := strings.TrimPrefix(environ[0], "HOME=")
	for _, name := range userAgents() {
		writeScratchFile(t, filepath.Join(home, ".claude", "agents", name+".md"), agentDefinition(name))
	}
	return epic, environ
}

// hostCallsOfCheck runs the planner return check of epic on plan, with every host read made through a recorder, and
// returns the check's refusals and the calls the host received.
func hostCallsOfCheck(
	t *testing.T, epic store.EpicRow, environ []string, plan json.RawMessage,
) ([]string, []hostexectest.Call) {
	t.Helper()
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	resolve := NewResolver(environ, "", hostexec.Map{"remote": recorder})
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	return check(t.Context(), plan), recorder.Calls()
}

// A planner's return is checked in its step's loop, and every read of the check is a call to the epic's host. The
// check of a plan whose tasks all name one gate and one judge must ask the host about that gate and that judge once,
// so its host calls do not grow with the plan: on 2026-12-07 four plans of 10 to 16 tasks each resolved the same judge
// once per task, 44 host calls each time, and their steps ended 23 to 45 minutes after their returns arrived.
func TestReturnCheckHostCallsDoNotGrowWithThePlansTasks(t *testing.T) {
	t.Parallel()
	epic, environ := hostEpic(t)
	oneRefusals, one := hostCallsOfCheck(t, epic, environ, returnOfTasks(1, "lint", "sonnet-high-ro"))
	manyRefusals, many := hostCallsOfCheck(t, epic, environ, returnOfTasks(16, "lint", "sonnet-high-ro"))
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
	home := strings.TrimPrefix(environ[0], "HOME=")
	judgeFile := filepath.Join(home, ".claude", "agents", "sonnet-high-ro.md")
	reads := 0
	for _, call := range many {
		if call.Op == "ReadFile" && call.Path == judgeFile {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("the check of 16 tasks read %s %d times, want 1", judgeFile, reads)
	}
}

// countingResolver is a Resolver that counts the asks of each gate and judge name, and refuses every name as the real
// resolver refuses one it does not know.
type countingResolver struct {
	gates, judges map[string]int
}

// Gate counts the ask of name and refuses it as an unknown gate.
func (r countingResolver) Gate(_ context.Context, _ store.EpicRow, name string) error {
	r.gates[name]++
	return fmt.Errorf("resolve gate: %w: %q", gates.ErrUnknown, name)
}

// Judge counts the ask of name and refuses it as an unresolved agent.
func (r countingResolver) Judge(_ context.Context, _ store.EpicRow, name string) error {
	r.judges[name]++
	return fmt.Errorf("resolve judge: %w: %q", agents.ErrUnresolved, name)
}

// A name asked once still refuses every task that names it: each task keeps its own gate line and judge line, with the
// answer the one ask gave.
func TestReturnCheckAsksEachNameOnceAndRefusesEveryTaskThatNamesIt(t *testing.T) {
	t.Parallel()
	resolve := countingResolver{gates: map[string]int{}, judges: map[string]int{}}
	epic := store.EpicRow{ID: "orrery-1234567/demo", Requirements: []store.EpicRequirement{{ID: "R1"}}}
	check := returnCheck(context.Background(), epic, store.Review{}, resolve, false, nil)
	got := check(t.Context(), returnOfTasks(3, "missing", "nobody"))
	var want []string
	for i := range 3 {
		want = append(
			want,
			fmt.Sprintf(`tasks[%d] "Task %d" gate: resolve gate: unknown gate: "missing"`, i, i),
			fmt.Sprintf(
				`tasks[%d] "Task %d" evidence.judge: resolve judge: agent name does not resolve: "nobody"`,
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

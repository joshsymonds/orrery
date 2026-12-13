package enginehost

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// implementerBashTool names Claude's command tool in events recorded before tool actions.
const implementerBashTool = "Bash"

// implementerStart returns the clock reading the implementer command tests start at.
func implementerStart() time.Time { return time.Unix(1700000000, 0) }

// implementerClock is the fake clock the implementer command tests read. It stands still until a test advances it, so no
// test reads the wall clock.
type implementerClock struct{ now time.Time }

// Now returns the clock's reading.
func (c *implementerClock) Now() time.Time { return c.now }

// advance moves the clock on by d.
func (c *implementerClock) advance(d time.Duration) { c.now = c.now.Add(d) }

// implementerConfig returns the config of an invented writing step, id, that runs make check in dir for task task-1 of
// epic-1 on engine-a, recording into st, reading the clock and the loads it is given. Its gate grant is orrery's.
func implementerConfig(
	st *store.Store, clock *implementerClock, loads *processRunLoads, id, dir string,
) stepRunConfig {
	return stepRunConfig{
		id: id, store: st, logger: slog.New(slog.DiscardHandler), now: clock.Now, hostName: "engine-a",
		hostLoad: loads.read, writing: true, dir: dir, start: "rev-1", epic: "epic-1", task: "task-1",
		gate: []string{"make", "check"}, grant: grants.Request{Project: "orrery"},
	}
}

// implementerInput returns the input of a Bash call that runs command.
func implementerInput(t *testing.T, command string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(struct {
		Command string `json:"command"`
	}{command})
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	return raw
}

// runBashCall hands run the events of a top-level Bash call, tool use id, that runs command. The call starts on the clock,
// runs for elapsed, and ends at its result.
func runBashCall(t *testing.T, run *stepRun, clock *implementerClock, id, command string, elapsed time.Duration) {
	t.Helper()
	run.Event(session.ToolCallStarted{ToolUseID: id, Name: "Bash"})
	run.Event(session.Block{
		Kind: session.BlockToolCall, ToolUseID: id, Name: "Bash", Input: implementerInput(t, command),
	})
	clock.advance(elapsed)
	run.Event(session.Block{Kind: session.BlockToolResult, ToolUseID: id, Content: json.RawMessage(`"done"`)})
}

// implementerRuns returns the process runs st holds, oldest first, with their ids cleared, since a test does not know them.
func implementerRuns(t *testing.T, st *store.Store) []store.ProcessRun {
	t.Helper()
	runs, err := st.ProcessRuns(t.Context(), "")
	if err != nil {
		t.Fatalf("ProcessRuns: %v", err)
	}
	slices.Reverse(runs)
	for i := range runs {
		runs[i].ID = 0
	}
	return runs
}

func TestNativeCommandHistoryAwaitingInput(t *testing.T) {
	t.Parallel()
	run := newStepRun(stepRunConfig{
		store: &exceptionalStepStore{}, grant: grants.Request{Project: "orrery"}, now: watchEpoch,
	})
	start := session.ToolCallStarted{ToolUseID: "exec", Name: "commandExecution", Action: session.ActionCommand}
	run.Event(start)
	at := watchAt(3 * time.Minute)
	const waiting = "commandExecution has run 3m0s; its command has not been read yet."
	if got := run.commandHistory(t.Context(), at); got != waiting {
		t.Errorf("history awaiting command input = %q, want %q", got, waiting)
	}
	run.Event(callInput("exec", start.Name, `{"command":42}`))
	const malformed = "commandExecution has run 3m0s; its command could not be read: command input:"
	if got := run.commandHistory(t.Context(), at); !strings.HasPrefix(got, malformed) {
		t.Errorf("malformed command history = %q", got)
	}
}

func TestImplementerNativeCommandHistory(t *testing.T) {
	t.Parallel()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	clock := &implementerClock{now: implementerStart()}
	loads := &processRunLoads{loads: []float64{1, 2, 3, 4}}
	run := newStepRun(implementerConfig(st, clock, loads, "step-1", "/work/step-1"))
	runBashCall(t, run, clock, "prior", "make check", 3*time.Minute)
	for _, start := range []session.ToolCallStarted{
		{ToolUseID: "exec", Name: "commandExecution", Action: session.ActionCommand},
		{ToolUseID: "mcp", Name: "Bash", Action: session.ActionMCP},
		{ToolUseID: "inner", Name: "commandExecution", Action: session.ActionCommand, ParentToolUseID: "parent"},
	} {
		command := "make check"
		if start.ToolUseID != "exec" {
			command = "ignored"
		}
		run.Event(start)
		run.Event(session.Block{
			Kind: session.BlockToolCall, Name: start.Name, Action: start.Action, ToolUseID: start.ToolUseID,
			ParentToolUseID: start.ParentToolUseID, Input: implementerInput(t, command),
		})
	}
	clock.advance(3 * time.Minute)
	const want = `Command "make check" has run 3m0s. Its earlier runs in orrery, newest first:` + "\n" +
		"6m0s ago, kind implementer command: ran 3m0s, exit unknown, killed unknown, on machine engine-a."
	if history := run.commandHistory(t.Context(), clock.Now()); history != want {
		t.Errorf("command history = %q, want %q", history, want)
	}
	const label = `call commandExecution: {"command":"make check"}`
	if got := run.watch.toolLog(clock.Now()); !strings.Contains(got, label) {
		t.Errorf("tool log lost the native tool name and input: %q", got)
	}
	run.Event(callResult("exec"))
	run.Event(callResult("mcp"))
	run.Event(subCallResult("parent", "inner"))
	runs := implementerRuns(t, st)
	if len(runs) != 2 || runs[1].CommandKey != "make check" || runs[1].Output != "step step-1 tool use exec" {
		t.Fatalf("want only the historical and native top-level commands, got %+v", runs)
	}
}

// TestProcessRunRecordedImplementerCommand checks the process run entered for each long top-level Bash call of a task's
// writing step: its command, step, task, start, end and loads, and which calls are entered at all.
func TestProcessRunRecordedImplementerCommand(t *testing.T) {
	t.Parallel()
	t.Run(
		"a long Bash call of a task's writing step is entered with its command, step, task, start, end and loads",
		func(t *testing.T) {
			t.Parallel()
			st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
			clock := &implementerClock{now: implementerStart()}
			loads := &processRunLoads{loads: []float64{40, 55}}
			run := newStepRun(implementerConfig(st, clock, loads, "step-1", "/work/step-1"))
			runBashCall(t, run, clock, "tool-1", "go test ./...", 3*time.Minute)
			requireProcessRun(t, implementerRuns(t, st), store.ProcessRun{
				Kind:       store.ProcessRunImplementerCommand,
				Repository: "orrery",
				Epic:       "epic-1",
				Task:       "task-1",
				Step:       "step-1",
				Host:       "engine-a",
				Machine:    "engine-a",
				Command:    "go test ./...",
				CommandKey: "go test ./...",
				Workspace:  "/work/step-1",
				Revision:   "rev-1",
				Started:    implementerStart(),
				Ended:      implementerStart().Add(3 * time.Minute),
				RunUsec:    (3 * time.Minute).Microseconds(),
				HostLoadStart: processRunFloat(
					40,
				),
				HostLoadEnd: processRunFloat(55),
				Output:      "step step-1 tool use tool-1",
			})
		},
	)

	t.Run("a call no longer than watchToolLong is not entered", func(t *testing.T) {
		t.Parallel()
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		clock := &implementerClock{now: implementerStart()}
		loads := &processRunLoads{loads: []float64{1, 2, 3, 4}}
		run := newStepRun(implementerConfig(st, clock, loads, "step-1", "/work/step-1"))
		runBashCall(t, run, clock, "tool-1", "go vet ./...", 30*time.Second)
		runBashCall(t, run, clock, "tool-2", "go test ./...", watchToolLong)
		runBashCall(t, run, clock, "tool-3", "make check", 3*time.Minute)
		// Only the long call is entered: the two short calls before it are not, though the step records the long one.
		runs := implementerRuns(t, st)
		if len(runs) != 1 || runs[0].Command != "make check" {
			t.Fatalf("process runs entered = %+v, want only the long call make check", runs)
		}
	})

	t.Run("a read-only step's call is not entered", func(t *testing.T) {
		t.Parallel()
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		clock := &implementerClock{now: implementerStart()}
		loads := &processRunLoads{loads: []float64{1, 2}}
		readOnly := implementerConfig(st, clock, loads, "step-1", "/work/step-1")
		readOnly.writing = false
		runBashCall(t, newStepRun(readOnly), clock, "tool-1", "go test ./...", 3*time.Minute)
		writing := newStepRun(implementerConfig(st, clock, loads, "step-2", "/work/step-2"))
		runBashCall(t, writing, clock, "tool-2", "make check", 3*time.Minute)
		// Only the writing step's long call is entered: the read-only step's long call is not, though the store records.
		runs := implementerRuns(t, st)
		if len(runs) != 1 || runs[0].Step != "step-2" {
			t.Fatalf("process runs entered = %+v, want only the writing step's call", runs)
		}
	})

	t.Run("an interrupted long call is entered, ending at the interruption", func(t *testing.T) {
		t.Parallel()
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		clock := &implementerClock{now: implementerStart()}
		loads := &processRunLoads{loads: []float64{40, 55}}
		run := newStepRun(implementerConfig(st, clock, loads, "step-1", "/work/step-1"))
		run.Event(session.ToolCallStarted{ToolUseID: "tool-1", Name: "Bash"})
		run.Event(session.Block{
			Kind: session.BlockToolCall, ToolUseID: "tool-1", Name: "Bash", Input: implementerInput(t, "make check"),
		})
		clock.advance(5 * time.Minute)
		run.Event(session.TurnEnded{})
		requireProcessRun(t, implementerRuns(t, st), store.ProcessRun{
			Kind: store.ProcessRunImplementerCommand, Repository: "orrery", Epic: "epic-1", Task: "task-1",
			Step: "step-1", Host: "engine-a", Machine: "engine-a", Command: "make check", CommandKey: "make check",
			Workspace: "/work/step-1", Revision: "rev-1", Started: implementerStart(),
			Ended: implementerStart().Add(5 * time.Minute), RunUsec: (5 * time.Minute).Microseconds(),
			HostLoadStart: processRunFloat(40), HostLoadEnd: processRunFloat(55), Output: "step step-1 tool use tool-1",
		})
	})

	t.Run("two calls differing only in the step's workspace path share one command key", func(t *testing.T) {
		t.Parallel()
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		clock := &implementerClock{now: implementerStart()}
		loads := &processRunLoads{loads: []float64{1, 2, 3, 4}}
		one := newStepRun(implementerConfig(st, clock, loads, "step-1", "/work/one"))
		two := newStepRun(implementerConfig(st, clock, loads, "step-2", "/work/two"))
		runBashCall(t, one, clock, "tool-1", "make -C /work/one check", 3*time.Minute)
		runBashCall(t, two, clock, "tool-2", "make -C /work/two check", 3*time.Minute)
		runs := implementerRuns(t, st)
		if len(runs) != 2 {
			t.Fatalf("process runs entered = %d, want 2", len(runs))
		}
		if runs[0].Workspace == runs[1].Workspace || runs[0].Command == runs[1].Command {
			t.Fatalf("the two runs do not differ: workspaces %q and %q", runs[0].Workspace, runs[1].Workspace)
		}
		for _, run := range runs {
			if run.CommandKey != "make -C <workspace> check" {
				t.Errorf("command key of %q in %q = %q, want %q", run.Command, run.Workspace, run.CommandKey,
					"make -C <workspace> check")
			}
		}
	})

	t.Run("a call that ends before a re-adopted step's repository is known is entered once it is", func(t *testing.T) {
		t.Parallel()
		st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		clock := &implementerClock{now: implementerStart()}
		loads := &processRunLoads{loads: []float64{40, 55, 60, 65}}
		cfg := implementerConfig(st, clock, loads, "step-1", "/work/step-1")
		cfg.grant = grants.Request{}
		cfg.hostState = func(context.Context) (stepHostState, error) {
			return stepHostState{grant: grants.Request{Project: "orrery"}}, nil
		}
		run := newStepRun(cfg)
		runBashCall(t, run, clock, "tool-1", "make check", 3*time.Minute)
		if runs := implementerRuns(t, st); len(runs) != 0 {
			t.Fatalf("process runs entered before the host state is rebuilt = %d, want 0", len(runs))
		}
		if !run.restoreHostState(t.Context()) {
			t.Fatal("restoreHostState refused the run")
		}
		requireProcessRun(t, implementerRuns(t, st), store.ProcessRun{
			Kind: store.ProcessRunImplementerCommand, Repository: "orrery", Epic: "epic-1", Task: "task-1",
			Step: "step-1", Host: "engine-a", Machine: "engine-a", Command: "make check", CommandKey: "make check",
			Workspace: "/work/step-1", Revision: "rev-1", Started: implementerStart(),
			Ended: implementerStart().Add(3 * time.Minute), RunUsec: (3 * time.Minute).Microseconds(),
			HostLoadStart: processRunFloat(40), HostLoadEnd: processRunFloat(55), Output: "step step-1 tool use tool-1",
		})
		runBashCall(t, run, clock, "tool-2", "make check", 3*time.Minute)
		if runs := implementerRuns(t, st); len(runs) != 2 || runs[1].Repository != "orrery" {
			t.Fatalf("process runs after the host state is rebuilt = %d, want 2 with the repository orrery", len(runs))
		}
	})
}

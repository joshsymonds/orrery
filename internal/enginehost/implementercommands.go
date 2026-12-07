package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// implementerBashTool is the name of the tool an implementer's shell commands run through.
const implementerBashTool = "Bash"

// implementerCall is a top-level Bash call of a writing step that is open: when it started, the engine host's load as it
// started, and the command its input names, which is empty until the call's block has finished.
type implementerCall struct {
	started       time.Time
	hostLoadStart *float64
	command       string
}

// implementerCommands enters the long top-level Bash calls of a task's writing step as process runs of kind implementer
// command. A call is long when it runs past watchToolLong, the line the step watch keeps long calls at. It is entered with
// its command, its step, epic, task, host and workspace, its start and end on the step's clock, and the engine host's
// load as the call started and as it ended. A call that a turn's end or exit interrupts is entered with its end at the
// interruption. A run that ends before the step's repository is known waits for it (see setProject).
//
// A step records nothing unless it is writing, names a task, runs a gate and has a store to record in (see
// newImplementerCommands). The events are handed in one at a time, by stepRun.Event.
type implementerCommands struct {
	enabled   bool
	ledger    GateCostLedger
	load      func(ctx context.Context, host string) (node.Load, error)
	logger    *slog.Logger
	step      string
	epic      string
	task      string
	host      string
	workspace string
	revision  string

	// mu guards open, project, known and pending.
	mu sync.Mutex
	// open holds the top-level Bash calls not yet ended, by tool use id.
	open map[string]*implementerCall
	// project is the step's repository, its gate grant's Project, and known says whether it is known yet. A re-adopted step
	// knows it only once its host state is rebuilt (see stepRun.restoreHostState).
	project string
	known   bool
	// pending holds the runs that ended before the repository was known, oldest first. Each is written without its
	// repository, which setProject adds.
	pending []store.ProcessRun
}

// newImplementerCommands returns the implementer commands of the step cfg builds. The step's repository is cfg's gate
// grant's Project, known from the start unless the step is re-adopted, whose grant is rebuilt by its host state.
func newImplementerCommands(cfg stepRunConfig) *implementerCommands {
	return &implementerCommands{
		enabled:   cfg.writing && cfg.task != "" && len(cfg.gate) > 0 && cfg.store != nil,
		ledger:    cfg.store,
		load:      cfg.hostLoad,
		logger:    cfg.logger,
		step:      cfg.id,
		epic:      cfg.epic,
		task:      cfg.task,
		host:      cfg.hostName,
		workspace: cfg.dir,
		revision:  cfg.start,
		open:      map[string]*implementerCall{},
		project:   cfg.grant.Project,
		known:     cfg.hostState == nil,
	}
}

// event hands the tracker an event of the step's session, read at the clock reading at. A top-level Bash call opens when
// the session starts it, takes its command from its input block, and ends at its result; a turn's end or exit ends every
// call still open. A call that ended past watchToolLong is entered (see enter).
func (c *implementerCommands) event(at time.Time, event session.Event) {
	if !c.enabled {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch ev := event.(type) {
	case session.ToolCallStarted:
		if ev.ParentToolUseID == "" && ev.Name == implementerBashTool {
			c.open[ev.ToolUseID] = &implementerCall{started: at, hostLoadStart: c.readLoad(context.Background())}
		}
	case session.Block:
		if ev.ParentToolUseID != "" {
			return
		}
		if ev.Kind == session.BlockToolCall {
			if call, open := c.open[ev.ToolUseID]; open {
				call.command = c.commandOf(ev.Input)
			}
		}
		if ev.Kind == session.BlockToolResult {
			c.endCall(at, ev.ToolUseID)
		}
	case session.TurnEnded:
		c.endOpen(at)
	case session.Exited:
		c.endOpen(at)
	}
}

// bashCommand returns the command a Bash call's input names. An input that is not a JSON object with a string command is
// an error.
func bashCommand(input json.RawMessage) (string, error) {
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return "", fmt.Errorf("bash call input: %w", err)
	}
	return in.Command, nil
}

// commandOf returns the command a Bash call's input names. An input that is not a JSON object with a string command is
// logged, and names none.
func (c *implementerCommands) commandOf(input json.RawMessage) string {
	command, err := bashCommand(input)
	if err != nil {
		c.log().WarnContext(context.Background(), "implementer command input not parsed", "step", c.step, "err", err)
		return ""
	}
	return command
}

// repository returns the step's repository and whether it is known yet, as setProject sets them.
func (c *implementerCommands) repository() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.project, c.known
}

// endCall ends the open call id at the clock reading at, and enters it when it ran past watchToolLong. A call that is not
// open is left alone.
func (c *implementerCommands) endCall(at time.Time, id string) {
	call, open := c.open[id]
	if !open {
		return
	}
	delete(c.open, id)
	if at.Sub(call.started) <= watchToolLong {
		return
	}
	c.enter(at, id, call)
}

// endOpen ends every open call at the clock reading at, the earliest-started first.
func (c *implementerCommands) endOpen(at time.Time) {
	ids := make([]string, 0, len(c.open))
	for id := range c.open {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		if d := c.open[a].started.Compare(c.open[b].started); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		c.endCall(at, id)
	}
}

// enter records the call id, which ended at the clock reading at, as a process run. The engine host's load is read as the
// call ends. Until the step's repository is known the run waits in pending.
func (c *implementerCommands) enter(at time.Time, id string, call *implementerCall) {
	ctx := context.Background()
	run := store.ProcessRun{
		Kind: store.ProcessRunImplementerCommand, Epic: c.epic, Task: c.task, Step: c.step, Host: c.host,
		Command: call.command, Workspace: c.workspace, Revision: c.revision,
		Started: call.started, Ended: at, RunUsec: at.Sub(call.started).Microseconds(),
		HostLoadStart: call.hostLoadStart, HostLoadEnd: c.readLoad(ctx), Machine: c.host,
		Output: fmt.Sprintf("step %s tool use %s", c.step, id),
	}
	if !c.known {
		c.pending = append(c.pending, run)
		return
	}
	c.write(ctx, run)
}

// write records run in the ledger with the step's repository. A failed write is logged and changes nothing about the step.
func (c *implementerCommands) write(ctx context.Context, run store.ProcessRun) {
	run.Repository = c.project
	if _, err := c.ledger.RecordProcessRun(ctx, run); err != nil {
		c.log().WarnContext(ctx, "implementer command not recorded", "step", c.step, "command", run.Command, "err", err)
	}
}

// setProject sets the step's repository to project, once its host state is rebuilt, and writes the runs waiting for it.
func (c *implementerCommands) setProject(ctx context.Context, project string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.project, c.known = project, true
	for _, run := range c.pending {
		c.write(ctx, run)
	}
	c.pending = nil
}

// abandon drops the runs still waiting for the step's repository, as the step ends before its host state is rebuilt. It
// logs how many were dropped, since they are not recorded.
func (c *implementerCommands) abandon(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := len(c.pending); n > 0 {
		c.log().WarnContext(ctx, "implementer command runs not recorded", "step", c.step, "runs", n,
			"reason", "the step ended before its repository was known")
	}
	c.pending = nil
}

// readLoad reads the engine host's one-minute load through the load func, as a percent of its CPUs. It returns nil when no
// load func is set, and when the read fails: the failed read is logged and changes nothing about the step.
func (c *implementerCommands) readLoad(ctx context.Context) *float64 {
	if c.load == nil {
		return nil
	}
	got, err := c.load(ctx, c.host)
	if err != nil {
		c.log().WarnContext(ctx, "implementer command host load not read", "step", c.step, "host", c.host, "err", err)
		return nil
	}
	percent := got.LoadPercent
	return &percent
}

// log returns the logger a failed write or read is logged to, which discards when the step has none.
func (c *implementerCommands) log() *slog.Logger {
	if c.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.logger
}

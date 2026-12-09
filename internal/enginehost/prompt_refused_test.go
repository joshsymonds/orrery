package enginehost

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// refusalBlockingReason and refusalPTLReason are the reasons a step refused as too long ends with: the terminal reason,
// the prompt's bytes, and its two sections by name and bytes, as refusedPrompt builds them.
const (
	refusalBlockingReason = "Claude refused the step's prompt as too long (blocking_limit): 3,149 bytes; " +
		"largest sections: Watch 2,909, Worktree 232"
	refusalPTLReason = "Claude refused the step's prompt as too long (prompt_too_long): 3,152 bytes; " +
		"largest sections: Watch 2,909, Worktree 232"
)

// refusedRole is the role the refusal tests' steps are built for.
const refusedRole = "orchestrator"

// refusedPrompt returns a prompt that begins with token, the line the fake claude plays a refusal for, then holds the two
// sections of the refusal tests: Watch, the larger, and Worktree.
func refusedPrompt(token string) string {
	watch := "## Watch\n" + strings.Repeat("the watch reads each session\n", 100)
	worktree := "## Worktree\n" + strings.Repeat("the worktree is clean\n", 10)
	return token + "\n" + watch + worktree
}

// countedSessions is the manager as a refusal test's Steps drives it. It counts the prompts sent with Continue, which a
// step refused as too long must send none of after its refusal.
type countedSessions struct {
	stepSessions
	continued atomic.Int64
}

// Continue counts the prompt and sends it on.
func (c *countedSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	c.continued.Add(1)
	return c.stepSessions.Continue(ctx, id, prompt)
}

// refusalSteps returns a Steps over rig's store and manager that counts the prompts it sends, and the count it keeps.
func refusalSteps(t *testing.T, rig stepsRig) (*Steps, *countedSessions) {
	t.Helper()
	writer := NewWriter(WriterConfig{Applier: rig.store})
	startRun(t, writer)
	counted := &countedSessions{stepSessions: rig.manager}
	return newRigSteps(t, rig, counted, writer, rig.environ, slog.New(slog.DiscardHandler)), counted
}

// startRefusedStep starts a read-only step on steps whose first prompt is prompt, and returns its id.
func startRefusedStep(t *testing.T, steps *Steps, prompt string) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	start := stepStartReadOnly(repo, revision)
	start.Prompt = prompt
	start.Role = refusedRole
	id, err := steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start of a refused step: %v", err)
	}
	return id
}

// awaitRefusedEnd waits until the step id has an end, with steps and the manager as the work the wait can see, and returns
// its row.
func awaitRefusedEnd(t *testing.T, rig stepsRig, steps *Steps, id string) store.StepRow {
	t.Helper()
	waitUntil(t, engineOf(rig.manager, steps), "step ended", func() bool {
		return stepRowOf(t, steps, id).End != ""
	})
	return stepRowOf(t, steps, id)
}

// TestPromptRefusedRefusalEndsFailedWithPromptFault covers a turn Claude refuses as too long before the session did any
// work: blocking_limit and prompt_too_long each end the step failed with store.StepFaultPrompt, naming the terminal reason,
// the prompt's bytes and its largest sections. The refused turn is no round, so it stores no check, and no prompt is sent
// after it.
func TestPromptRefusedRefusalEndsFailedWithPromptFault(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, token, want string
	}{
		{name: "blocking limit", token: "REFUSED", want: refusalBlockingReason},
		{name: "prompt too long", token: "REFUSEDPTL", want: refusalPTLReason},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newStepsRig(t, nil)
			steps, counted := refusalSteps(t, rig)
			row := awaitRefusedEnd(t, rig, steps, startRefusedStep(t, steps, refusedPrompt(tc.token)))

			if row.End != stepLoopEndFailed || row.Fault != store.StepFaultPrompt {
				t.Fatalf("end = %q fault = %q, want %s with fault %s", row.End, row.Fault, stepLoopEndFailed,
					store.StepFaultPrompt)
			}
			if row.Reason != tc.want {
				t.Fatalf("reason = %q, want %q", row.Reason, tc.want)
			}
			if len(row.Checks) != 0 {
				t.Fatalf("checks = %+v, want none: a refused turn is no round", row.Checks)
			}
			if n := counted.continued.Load(); n != 0 {
				t.Fatalf("prompts sent after the refusal = %d, want none", n)
			}
		})
	}
}

// TestPromptRefusedToolCallBeforeRefusalFailsTurnCheck covers a session that did work before its refusal: its tool call
// makes the refused turn a turn that ended in error with no return, so its round fails the turn check and the step is not
// ended as refused.
func TestPromptRefusedToolCallBeforeRefusalFailsTurnCheck(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	steps, _ := refusalSteps(t, rig)
	id := startRefusedStep(t, steps, refusedPrompt("TOOLREFUSED"))
	waitUntil(t, engineOf(rig.manager, steps), "the turn check of round 1", func() bool {
		return len(stepLoopRoundChecks(stepRowOf(t, steps, id).Checks, 1)) > 0
	})

	row := stepRowOf(t, steps, id)
	const detail = "blocking_limit: Prompt is too long"
	round := stepLoopRoundChecks(row.Checks, 1)
	if len(round) != 1 || round[0].Name != stepLoopTurnName || round[0].OK || round[0].Detail != detail {
		t.Fatalf("round 1 checks = %+v, want one failing %s check with detail %q", round, stepLoopTurnName, detail)
	}
	if row.Fault != "" {
		t.Fatalf("fault = %q, want none: the turn had work before its refusal", row.Fault)
	}
}

// refusedBlock is the block Claude Code writes for a refused prompt: its text and the invalid_request error its message
// carries.
func refusedBlock() store.EngineBlock {
	return store.EngineBlock{
		ID: stepLoopID, Kind: "text", Role: "assistant", MessageID: "msg_refused", Text: "Prompt is too long",
		APIError: "invalid_request",
	}
}

// refusedTurnEnd is the turn end Claude Code stores for a turn that ended refused with terminal reason terminal.
func refusedTurnEnd(terminal string) store.EngineTurnEnded {
	return store.EngineTurnEnded{
		ID: stepLoopID, Subtype: "error_during_execution", IsError: true, TerminalReason: terminal,
		Result: "Prompt is too long",
	}
}

// refusedRestoreRun stores a writing step row whose prompt is prompt, with the ops its session stored after it, and returns
// the run that Steps.readoptRun rebuilds from the row. The run stops and sends through the sessions it returns.
func refusedRestoreRun(t *testing.T, prompt string, ops ...store.EngineOp) (*stepRun, *store.Store, *stepLoopSessions) {
	t.Helper()
	s, _ := openStore(t)
	ctx := t.Context()
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	// The step's workspace is a repository, since a failed round reads the tree its HEAD holds.
	add := withPromptRow(store.StepAdd{
		ID: stepLoopID, Agent: "implementer", Prompt: prompt, Schema: stepLoopSchema, Workspace: stepGitTestRepo(t),
		Revision: "abc123", Worktree: "/wt", DoneValue: stepLoopDone,
	}, StepStart{Prompt: prompt, Role: refusedRole})
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep},
		add,
	}, time.Unix(1, 0)); err != nil {
		t.Fatalf("add step row: %v", err)
	}
	if err := writer.Commit(ctx, stepLoopID, ops...); err != nil {
		t.Fatalf("commit the session's ops: %v", err)
	}
	row, err := s.Step(ctx, stepLoopID)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	sessions := &stepLoopSessions{writer: writer}
	steps := NewSteps(StepsConfig{Sessions: sessions, Store: s, Writer: writer})
	run, err := steps.readoptRun(ctx, row)
	if err != nil {
		t.Fatalf("readoptRun: %v", err)
	}
	return run, s, sessions
}

// TestPromptRefusedRestoredRefusalEndsFailedWithPromptFault covers a re-adopted step whose stored events hold the refusal
// and a turn end with a refusal's terminal reason, and no tool call: the run reads the stored turn end as a live one, and
// ends the step failed with store.StepFaultPrompt and the same reason, sending nothing.
func TestPromptRefusedRestoredRefusalEndsFailedWithPromptFault(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, token, terminal, want string
	}{
		{name: "blocking limit", token: "REFUSED", terminal: terminalBlockingLimit, want: refusalBlockingReason},
		{name: "prompt too long", token: "REFUSEDPTL", terminal: terminalPromptTooLong, want: refusalPTLReason},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run, s, sessions := refusedRestoreRun(t, refusedPrompt(tc.token), refusedBlock(),
				refusedTurnEnd(tc.terminal))
			done := make(chan struct{})
			go func() {
				defer close(done)
				run.run(t.Context())
			}()
			waitRunEnd(t, done)

			row, err := s.Step(t.Context(), stepLoopID)
			if err != nil {
				t.Fatalf("Step: %v", err)
			}
			if row.End != stepLoopEndFailed || row.Fault != store.StepFaultPrompt || row.Reason != tc.want {
				t.Fatalf("end = %q fault = %q reason %q, want %s with fault %s and reason %q", row.End, row.Fault,
					row.Reason, stepLoopEndFailed, store.StepFaultPrompt, tc.want)
			}
			if got := sessions.continuedTexts(); len(got) != 0 {
				t.Fatalf("Continue texts = %q, want none after the refusal", got)
			}
		})
	}
}

// TestPromptRefusedRestoredToolCallFailsTurnCheck covers a re-adopted step whose stored events hold a tool call before the
// refusal: the stored turn end is an error turn with no return, so its round fails the turn check, as a live run's does.
func TestPromptRefusedRestoredToolCallFailsTurnCheck(t *testing.T) {
	t.Parallel()
	tool := store.EngineBlock{
		ID: stepLoopID, Kind: "tool_call", Role: "assistant", MessageID: "msg_tool", ToolUseID: "tu1", Name: "Bash",
		Input: `{"command":"go test ./..."}`,
	}
	run, s, sessions := refusedRestoreRun(t, refusedPrompt("TOOLREFUSED"), tool, refusedBlock(),
		refusedTurnEnd(terminalBlockingLimit))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.run(ctx)
	}()
	waitUntil(t, engineOf(run), "the turn check to be sent back", func() bool {
		return len(sessions.continuedTexts()) > 0
	})
	cancel()
	waitRunEnd(t, done)

	row, err := s.Step(t.Context(), stepLoopID)
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	const detail = "blocking_limit: Prompt is too long"
	round := stepLoopRoundChecks(row.Checks, 1)
	if len(round) != 1 || round[0].Name != stepLoopTurnName || round[0].OK || round[0].Detail != detail {
		t.Fatalf("round 1 checks = %+v, want one failing %s check with detail %q", round, stepLoopTurnName, detail)
	}
	if row.Fault != "" {
		t.Fatalf("fault = %q, want none: the stored session did work before its refusal", row.Fault)
	}
}

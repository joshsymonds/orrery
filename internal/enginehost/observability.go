package enginehost

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	observedSuccess = "success"
	observedAnswer  = "answer"
	observedOutput  = "output"
	observedCancel  = "cancel"
	assistantRole   = "assistant"
)

func (w *Writer) observe(ctx context.Context, batch []entry) {
	if w.usage == nil {
		return
	}
	var events []ledger.Execution
	for _, item := range batch {
		e := ledger.Execution{Session: item.id, At: item.queued.UnixMilli()}
		if item.observation != nil {
			e = *item.observation
			e.At, e.Session = item.queued.UnixMilli(), item.id
		} else {
			projectOp(&e, item.op)
		}
		if e.Action == observedOutput && w.sawOutput[e.Session] {
			continue
		}
		switch e.Action {
		case observedOutput:
			w.sawOutput[e.Session] = true
		case "prompt", "taken", "retry", "turn_end", "exit", "end":
			delete(w.sawOutput, e.Session)
		}
		if e.Action != "" {
			events = append(events, e)
		}
	}
	if err := w.usage.Observe(ctx, events); err != nil {
		w.logger.WarnContext(ctx, "record execution timing", "error", err)
	}
}

func projectOp(e *ledger.Execution, op store.EngineOp) {
	switch v := op.(type) {
	case store.EngineAdd:
		e.Action, e.Harness, e.Model, e.Effort = "session", v.Harness, v.Model, v.Effort
	case store.EngineSet:
		projectSet(e, v)
	case store.EngineUntrack:
		e.Action = "exit"
	case store.StepAdd:
		e.Action, e.Role, e.Parent = "step", v.Agent, v.Caller.Session
	case store.StepLoop:
		switch v.Stage {
		case store.StepStageChecks, store.StepStageHeld, store.StepStageLimited:
			e.Action = v.Stage
		case store.StepStageTurn:
			e.Action = "working"
		}
	case store.StepReturn:
		e.Action, e.Outcome = "check_result", observedSuccess
		if slices.ContainsFunc(v.Checks, func(c store.StepCheck) bool { return !c.OK }) {
			e.Outcome = stateFailed
		}
	case store.StepEnd:
		e.Action, e.Outcome = "end", v.End
	default:
		projectTurn(e, op)
	}
}

func projectTurn(e *ledger.Execution, op store.EngineOp) {
	switch v := op.(type) {
	case store.EnginePrompt:
		if v.WriteID != "" {
			e.Action, e.Ref, e.Retry = "prompt", v.WriteID, v.Round > 0 && v.Sender == store.PromptSenderEngine
		}
	case store.EnginePromptState:
		projectState(e, v)
	case store.EngineBlock:
		projectBlock(e, v)
	case store.EngineText:
		if v.Text != "" {
			e.Action = observedOutput
		}
	case store.EngineRequest:
		if !v.Refused {
			e.Action, e.Ref, e.Parent = "wait", v.RequestID, v.ToolUseID
		}
	case store.EngineRequestCancelled:
		e.Action, e.Ref, e.Outcome = observedAnswer, v.RequestID, store.PromptCancelled
	case store.EngineTurnEnded:
		e.Action, e.Answered, e.Outcome = "turn_end", v.Answered, observedSuccess
		if v.IsError {
			e.Outcome, e.Failure = stateFailed, "provider"
		}
		if v.OwnerInterrupted || v.TerminalReason == "interrupted" {
			e.Outcome, e.Failure = "interrupted", observedCancel
		}
	}
}

func projectSet(e *ledger.Execution, v store.EngineSet) {
	e.Action = "bind"
	if c := v.Changes; c.ClaudeSession != nil {
		e.Thread = *c.ClaudeSession
	}
	if v.Changes.Model != nil {
		e.Model = *v.Changes.Model
	}
	if e.Thread == "" && e.Model == "" {
		e.Action = ""
	}
}

func projectBlock(e *ledger.Execution, v store.EngineBlock) {
	switch v.Kind {
	case string(session.BlockToolCall):
		if v.ToolUseID != "" {
			e.Action, e.Ref, e.Parent = "tool", v.ToolUseID, v.ParentToolUseID
			if v.Name == "Bash" || v.Name == "commandExecution" {
				e.Action = "command"
			}
		}
	case string(session.BlockToolResult):
		if v.ToolUseID != "" {
			e.Action, e.Ref, e.Outcome = "result", v.ToolUseID, observedSuccess
			if v.IsError {
				e.Outcome = stateFailed
			}
		}
	default:
		if v.Role == assistantRole && v.Text != "" {
			e.Action = observedOutput
		}
	}
}

func (m *Manager) interval(ctx context.Context, id, kind string, from time.Time, sp spawnSpec, cause error) {
	if m.nativeUsage == nil {
		return
	}
	e := ledger.Execution{
		Session: id,
		Action:  "interval",
		Role:    kind,
		From:    from.UnixMilli(),
		At:      m.now().UnixMilli(),
		Outcome: observedSuccess,
		Harness: sp.harness,
		Model:   sp.model,
	}
	if kind == "context" {
		e.Model, e.Harness = sp.requestedModel, sp.requestedHarness
	}
	if cause != nil {
		e.Outcome, e.Failure = stateFailed, kind
	}
	classifyInterval(&e, cause)
	m.capture(ctx, e)
}

func (m *Manager) capture(ctx context.Context, e ledger.Execution) {
	if err := m.nativeUsage.Observe(context.WithoutCancel(ctx), []ledger.Execution{e}); err != nil {
		m.logger.WarnContext(ctx, "record observation", "error", err)
	}
}

func (m *Manager) observeLine(ctx context.Context, live *liveSession, line session.Line) {
	if m.nativeUsage == nil {
		return
	}
	if line.Report != nil {
		if err := m.nativeUsage.RecordClaude(ctx, live.id, m.now().UnixMilli(), line.Report); err != nil {
			m.logger.WarnContext(ctx, "record Claude usage", "error", err)
		}
	}
}

// Carry the observation alongside a real store operation so a later flush
// cannot reorder prompt output, retries or replies to concurrent questions.
type observedOp struct {
	store.EngineOp
	observation ledger.Execution
}

func appendConsumed(ops []store.EngineOp, op store.EngineConsumed, line session.Line) []store.EngineOp {
	for _, event := range line.Events {
		if n, ok := event.(session.Notice); ok && n.Kind == session.NoticeAPIRetry {
			return append(
				ops,
				observedOp{op, ledger.Execution{Action: "retry", Ref: strconv.FormatInt(line.Start, 10)}},
			)
		}
	}
	return append(ops, op)
}

func classifyInterval(e *ledger.Execution, cause error) {
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		e.Outcome, e.Failure = "timeout", "deadline"
	case errors.Is(cause, context.Canceled):
		e.Outcome, e.Failure = store.PromptCancelled, observedCancel
	}
}

func projectState(e *ledger.Execution, v store.EnginePromptState) {
	e.Ref = v.WriteID
	switch v.State {
	case store.PromptStarted:
		e.Action = "taken"
	case store.PromptCancelled, store.PromptDiscarded:
		e.Action = v.State
	}
}

// Readoption may have no new EngineAdd, StepAdd or thread change.
func (m *Manager) observeBinding(ctx context.Context, id string, sp spawnSpec, readopt bool) {
	if m.nativeUsage == nil || (!readopt && sp.threadID == "" && !sp.step) {
		return
	}
	e := ledger.Execution{
		Action:  "restore",
		Session: id,
		Harness: sp.harness,
		Model:   sp.model,
		Effort:  sp.effort,
		Thread:  sp.threadID,
	}
	if sp.step && m.store != nil {
		if row, err := m.store.Step(ctx, id); err == nil {
			e.Parent, e.Role = row.Caller, row.Agent
		}
	}
	m.capture(ctx, e)
}

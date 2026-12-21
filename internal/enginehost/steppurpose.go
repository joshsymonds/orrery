package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepPurposeSchema is the structured output a purpose call must return.
const stepPurposeSchema = `{"type":"object","additionalProperties":false,"required":["purpose"],"properties":{"purpose":{"type":"string"}}}`

// stepPurposeInstruction asks for what the step in the call's input is for, in at most ten words. The step's prompt
// comes before it there.
const stepPurposeInstruction = "Say what the step above is for, in at most ten words. Answer with the purpose field " +
	"only."

// stepPurposeReply is the structured output a purpose call decodes.
type stepPurposeReply struct {
	Purpose string `json:"purpose"`
}

// askStepPurpose asks haiku for the purpose of the step id that start started, from its prompt, and stores the answer,
// in a goroutine the caller does not wait on. A start that names a purpose, or a step with no haiku caller, asks
// nothing, and nor does a start once Close has begun. The goroutine is counted in s.calls from here until it returns, so
// the work is seen as under way until then, and in s.purposes, which Close waits for. Its context is detached from the
// start's cancellation, since the call and its write outlive the start that made them, and ends when Close begins, so
// Close does not wait on a Haiku call to answer.
func (s *Steps) askStepPurpose(ctx context.Context, id string, start StepStart, haiku haikuCaller) {
	if start.Purpose != "" || haiku == nil {
		return
	}
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	s.purposes.Add(1)
	s.mu.Unlock()
	done := s.calls.enter()
	go func() {
		// Close waits on purposes. Retire the call before releasing that wait.
		defer s.purposes.Done()
		defer done()
		callCtx, cancel := cancelOnClose(context.WithoutCancel(ctx), s.closing)
		defer cancel()
		s.storeStepPurpose(changeCall(callCtx, s.store, start.Epic, store.NewModelWork), id, start.Prompt, haiku)
	}()
}

// storeStepPurpose calls haiku for the purpose of step id from prompt and stores the purpose the reply holds. A failed
// call, reply or write is logged and leaves the purpose empty.
func (s *Steps) storeStepPurpose(ctx context.Context, id, prompt string, haiku haikuCaller) {
	raw, err := haiku.Call(ctx, stepPurposeSchema,
		haikuprompt.Input(stepPurposeInstruction, haikuprompt.Part{Tag: "step_prompt", Text: prompt}))
	if err != nil {
		s.logger.ErrorContext(ctx, "ask for step purpose", "step", id, "error", err)
		return
	}
	purpose, err := stepPurposeOf(raw)
	if err != nil {
		s.logger.ErrorContext(ctx, "invalid step purpose", "step", id, "error", err)
		return
	}
	if err = s.store.SetStepPurpose(ctx, id, purpose); err != nil {
		s.logger.ErrorContext(ctx, "store step purpose", "step", id, "error", err)
	}
}

// stepPurposeOf returns the trimmed purpose raw holds. It is an error when raw is not an object with a purpose, or the
// purpose is blank.
func stepPurposeOf(raw json.RawMessage) (string, error) {
	var reply stepPurposeReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return "", fmt.Errorf("decode purpose: %w", err)
	}
	purpose := strings.TrimSpace(reply.Purpose)
	if purpose == "" {
		return "", errors.New("purpose is blank")
	}
	return purpose, nil
}

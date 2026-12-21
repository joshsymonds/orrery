package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
)

// lossSchema is the structured output a loss call must return: one of the three choices, the host load and memory a
// resume_when_room verdict waits for, and the reason.
const lossSchema = `{"type":"object","additionalProperties":false,"required":["choice","reason"],"properties":{` +
	`"choice":{"type":"string","enum":["resume_now","resume_when_room","tell_owner"]},` +
	`"maxLoadPercent":{"type":"number","minimum":0},` +
	`"maxMemoryPercent":{"type":"number","minimum":0},` +
	`"reason":{"type":"string"}}}`

// lossInstruction asks for the choice that happens to a lost session, naming the three choices and what each one does.
const lossInstruction = "A session's process was lost with its host or its holder, and the session did not finish. " +
	"Judge what happens to it, and answer with one choice:\n" +
	"- resume_now: resume the session at once, when the loss gives no reason to wait.\n" +
	"- resume_when_room: resume the session once its host has room. Give maxLoadPercent and maxMemoryPercent: " +
	"nonnegative percentages. Both measurements must be at or below their limits.\n" +
	"- tell_owner: leave the session lost and tell its owner, when nothing on the machine explains the loss.\n" +
	"Omit both limits for other choices. Give one short reason."

// HaikuLossJudge is a LossJudge that asks Haiku for the choice on each lost session.
type HaikuLossJudge struct {
	haiku haikuCaller
}

// NewLossJudge returns a LossJudge that judges through haiku.
func NewLossJudge(haiku haikuCaller) *HaikuLossJudge {
	return &HaikuLossJudge{haiku: haiku}
}

// JudgeLoss sends facts to Haiku with lossInstruction and returns the verdict of its reply. It is an error when the
// call fails or the reply is not a verdict (see lossVerdictOf).
func (j *HaikuLossJudge) JudgeLoss(ctx context.Context, facts LossFacts) (LossVerdict, error) {
	raw, err := j.haiku.Call(ctx, lossSchema, lossInput(facts))
	if err != nil {
		return LossVerdict{}, fmt.Errorf("judge loss of session %s: %w", facts.Session, err)
	}
	return lossVerdictOf(raw)
}

// lossInput returns the input of a loss call: the facts of the lost session, then its transcript tail, each inside its
// own tag, then lossInstruction.
func lossInput(facts LossFacts) string {
	session := strings.Join([]string{
		"Session: " + facts.Session,
		"Host: " + facts.Host,
		"How the holder ended: " + facts.Ended,
		lossLoadLine(facts),
	}, "\n")
	tail := strings.Join(facts.Tail, "\n\n")
	if tail == "" {
		tail = "(no conversation text)"
	}
	return haikuprompt.Input(lossInstruction,
		haikuprompt.Part{Tag: "lost_session", Text: session},
		haikuprompt.Part{Tag: "transcript_tail", Text: tail},
	)
}

// lossLoadLine returns the load line of a loss call: the host's load and memory, or why they could not be read.
func lossLoadLine(facts LossFacts) string {
	if facts.LoadErr != "" {
		return "Host load: could not be read: " + facts.LoadErr
	}
	return fmt.Sprintf("Host load: %.1f%% of its CPUs, memory %.1f%% in use",
		facts.Load.LoadPercent, facts.Load.MemoryPercent)
}

// lossReply is the structured output a loss call decodes. The bounds are pointers, so a reply that leaves one out is
// told from one that sets it to zero.
type lossReply struct {
	Choice           string   `json:"choice"`
	MaxLoadPercent   *float64 `json:"maxLoadPercent"`
	MaxMemoryPercent *float64 `json:"maxMemoryPercent"`
	Reason           string   `json:"reason"`
}

// lossVerdictOf returns the verdict raw holds. It is an error when raw is not an object, names a choice that is not one
// of the three, omits the reason or supplies bounds inconsistent with its choice.
func lossVerdictOf(raw json.RawMessage) (LossVerdict, error) {
	var reply lossReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return LossVerdict{}, fmt.Errorf("decode loss verdict: %w", err)
	}
	if strings.TrimSpace(reply.Reason) == "" {
		return LossVerdict{}, errors.New("loss verdict has no reason")
	}
	verdict := LossVerdict{Choice: LossChoice(reply.Choice), Reason: reply.Reason}
	switch verdict.Choice {
	case LossResumeNow, LossTellOwner:
		if reply.MaxLoadPercent != nil || reply.MaxMemoryPercent != nil {
			return LossVerdict{}, errors.New("only resume_when_room takes load and memory bounds")
		}
	case LossResumeWhenRoom:
		if reply.MaxLoadPercent == nil || reply.MaxMemoryPercent == nil {
			return LossVerdict{}, errors.New("loss verdict resume_when_room gives no load or memory bound")
		}
		verdict.MaxLoadPercent = *reply.MaxLoadPercent
		verdict.MaxMemoryPercent = *reply.MaxMemoryPercent
		if verdict.MaxLoadPercent < 0 || verdict.MaxMemoryPercent < 0 {
			return LossVerdict{}, errors.New("loss verdict bound is negative")
		}
	default:
		return LossVerdict{}, fmt.Errorf("loss verdict names unknown choice %q", verdict.Choice)
	}
	return verdict, nil
}

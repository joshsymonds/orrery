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
	`"max_load_percent":{"type":"number","minimum":0},` +
	`"max_memory_percent":{"type":"number","minimum":0},` +
	`"reason":{"type":"string"}}}`

// lossInstruction asks for the choice that happens to a lost session, naming the three choices and what each one does.
const lossInstruction = "A session's process was lost with its host or its holder, and the session did not finish. " +
	"Judge what happens to it, and answer with one choice:\n" +
	"- resume_now: resume the session at once, when the loss gives no reason to wait.\n" +
	"- resume_when_room: resume the session once its host has room. Give max_load_percent and max_memory_percent: " +
	"the host load and memory, in percent, below which the host has room to run it again.\n" +
	"- tell_owner: leave the session lost and tell its owner, when nothing on the machine explains the loss.\n" +
	"Give the reason in one or two sentences."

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
	MaxLoadPercent   *float64 `json:"max_load_percent"`
	MaxMemoryPercent *float64 `json:"max_memory_percent"`
	Reason           string   `json:"reason"`
}

// lossVerdictOf returns the verdict raw holds. It is an error when raw is not an object, names a choice that is not one
// of the three, gives a negative bound, or is a resume_when_room with no load or memory bound.
func lossVerdictOf(raw json.RawMessage) (LossVerdict, error) {
	var reply lossReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return LossVerdict{}, fmt.Errorf("decode loss verdict: %w", err)
	}
	for _, bound := range []*float64{reply.MaxLoadPercent, reply.MaxMemoryPercent} {
		if bound != nil && *bound < 0 {
			return LossVerdict{}, fmt.Errorf("loss verdict bound %g is negative", *bound)
		}
	}
	verdict := LossVerdict{Choice: LossChoice(reply.Choice), Reason: reply.Reason}
	switch verdict.Choice {
	case LossResumeNow, LossTellOwner:
	case LossResumeWhenRoom:
		if reply.MaxLoadPercent == nil || reply.MaxMemoryPercent == nil {
			return LossVerdict{}, errors.New("loss verdict resume_when_room gives no load or memory bound")
		}
	default:
		return LossVerdict{}, fmt.Errorf("loss verdict names unknown choice %q", reply.Choice)
	}
	if reply.MaxLoadPercent != nil {
		verdict.MaxLoadPercent = *reply.MaxLoadPercent
	}
	if reply.MaxMemoryPercent != nil {
		verdict.MaxMemoryPercent = *reply.MaxMemoryPercent
	}
	return verdict, nil
}

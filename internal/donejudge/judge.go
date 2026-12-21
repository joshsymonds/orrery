// Package donejudge asks Haiku whether a plain done needs the user.
package donejudge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
)

const instruction = "Judge whether a coding agent's final message at the end of its turn needs its user. Answer needed true when it asks anything, offers choices, reports a failure, error, blocker or unfinished work, or asks for a review, decision or action, and whenever unsure. Answer needed false only when it reports finished work that needs nothing. Answer why in one short sentence."

// schema is the structured output the judge must return.
const schema = `{"type":"object","additionalProperties":false,"required":["needed","why"],"properties":{"needed":{"type":"boolean"},"why":{"type":"string"}}}`

// Caller runs one structured Haiku call with model, its process env's base URL set to baseURL and its --settings env
// set to env. *enginehost.Haiku satisfies it.
type Caller interface {
	CallVia(
		ctx context.Context, baseURL, model string, env map[string]string, schema, input string,
	) (json.RawMessage, error)
}

// Judge asks a Caller whether a plain done needs the user.
type Judge struct {
	caller Caller
	models map[string]string
}

// verdictReply is the structured output the judge decodes. Needed is a pointer so a missing needed is told apart
// from false.
type verdictReply struct {
	Needed *bool  `json:"needed"`
	Why    string `json:"why"`
}

// New returns a Judge that calls caller and picks each pane's model from models.
func New(caller Caller, models map[string]string) *Judge {
	return &Judge{caller: caller, models: models}
}

// Done returns the verdict on message, the final message of a pane. The call runs against baseURL, with env in its
// --settings value, and its model is the one baseURL maps to. It names no directory; see DoneIn.
func (j *Judge) Done(
	ctx context.Context, baseURL string, env map[string]string, message string,
) (route.Verdict, error) {
	return j.DoneIn(ctx, "", baseURL, env, message)
}

// DoneIn returns the verdict on message, the final message of a conversation in dir. The call runs against baseURL
// with dir named in it, as gateway.NameDirectory names it, so the gateway sends the call from dir's account. Its model
// is the one baseURL maps to, read before dir is named in it. An empty dir, or a baseURL that cannot name one, runs the
// call as Done does.
func (j *Judge) DoneIn(
	ctx context.Context, dir, baseURL string, env map[string]string, message string,
) (route.Verdict, error) {
	if strings.TrimSpace(message) == "" {
		return route.Verdict{}, errors.New("done judge: empty message")
	}
	model := protocol.SummaryModel(baseURL, j.models)
	named, namedEnv := gateway.NameDirectory(baseURL, env, dir)
	raw, err := j.caller.CallVia(ctx, named, model, namedEnv, schema,
		haikuprompt.Input(instruction, haikuprompt.Part{Tag: "final_message", Text: message}))
	if err != nil {
		return route.Verdict{}, fmt.Errorf("done judge: %w", err)
	}
	var reply verdictReply
	if err = json.Unmarshal(raw, &reply); err != nil {
		return route.Verdict{}, fmt.Errorf("done judge: decode verdict: %w", err)
	}
	if reply.Needed == nil {
		return route.Verdict{}, errors.New("done judge: verdict has no boolean needed")
	}
	why := strings.TrimSpace(strings.ReplaceAll(reply.Why, "\n", " "))
	if why == "" {
		return route.Verdict{}, errors.New("done judge: verdict has no reason")
	}
	return route.Verdict{Needed: *reply.Needed, Why: why}, nil
}

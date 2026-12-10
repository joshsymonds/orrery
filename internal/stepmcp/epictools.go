package stepmcp

import (
	"context"
	"encoding/json"
	"fmt"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// epicCreateArgs is the arguments of epic_create, described for its input schema. The handler decodes the arguments
// with protojson, which refuses an unknown key, so the struct is never decoded into.
type epicCreateArgs struct {
	ID        string             `json:"id"                  jsonschema:"the id of the accepted contract the epic is made from; the epic takes the same id"`
	Base      string             `json:"base,omitempty"      jsonschema:"the commit the epic starts from, in the contract's repository; optional: omitted, the epic starts at the base that accepting the contract stored, and a named base that differs from it is recorded as a decision"`
	Decisions []epicDecisionArgs `json:"decisions,omitempty"`
	Workflow  string             `json:"workflow,omitempty"  jsonschema:"the workflow the epic pins, read at base: a repository file .orrery/workflows/<name>.yaml, else the built-in of that name; omit it to pin epic"`
	Host      string             `json:"host,omitempty"      jsonschema:"the host the epic runs on, a hosts.toml host or the controller; omitted, hosts.toml's default, else the controller; an unknown or unreachable host is refused"`
}

// epicDecisionArgs is one decision of epic_create's decisions.
type epicDecisionArgs struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// epicListArgs is the arguments of epic_list, which takes none.
type epicListArgs struct{}

// epicGetArgs is the arguments of epic_get, described for its input schema. Without part, the call returns the epic's
// one-screen summary. part names the part to read; task, question, decision and turn name the one item a single-item part
// reads. offset and limit page the part, counting items for a list part and runes for a text part or an item. They are
// pointers, so that a key given with a zero value is told from a key left out.
type epicGetArgs struct {
	ID       string `json:"id"                 jsonschema:"the id of the stored epic"`
	Part     string `json:"part,omitempty"     jsonschema:"the part of the epic to read: tasks, turns, decisions, questions or history, one line per item; contract, workflow or report, its text; or task, question, decision or turn, one item. Omit it for the one-screen summary"`
	Task     string `json:"task,omitempty"     jsonschema:"the id of the task to read, such as T3: required with part task, and refused with any other part"`
	Question string `json:"question,omitempty" jsonschema:"the id of the question to read, such as Q2: required with part question, and refused with any other part"`
	Decision string `json:"decision,omitempty" jsonschema:"the id of the decision to read, such as DL3: required with part decision, and refused with any other part"`
	Turn     string `json:"turn,omitempty"     jsonschema:"the number of the turn to read, a positive integer such as 3: required with part turn, and refused with any other part"`
	Offset   *int   `json:"offset,omitempty"   jsonschema:"the first item of a list part, or the first rune of a text part or an item, to read: 0 when omitted; needs a part"`
	Limit    *int   `json:"limit,omitempty"    jsonschema:"the most items of a list part, or runes of a text part or an item, to read: 50 items or 8000 runes when omitted or 0; needs a part"`
}

// epicAnswerArgs is the arguments of epic_answer, described for its input schema as epicCreateArgs is.
type epicAnswerArgs struct {
	EpicID   string `json:"epicId"`
	ID       string `json:"id"`
	Text     string `json:"text,omitempty"     jsonschema:"the caller's words: required with choice other, optional with a declared choice"`
	Question string `json:"question,omitempty" jsonschema:"the Q<n> the answer names; omit for a note"`
	Choice   string `json:"choice,omitempty"   jsonschema:"the choice the answer gives the question: a declared choice's id, or other; omit for a note"`
	Check    string `json:"check,omitempty"    jsonschema:"how long the choice waits before it is carried out, as a Go duration such as 30m or 8h; applies only to a choice that waits; omit for the choice's check, else the default 30m"`
	Max      string `json:"max,omitempty"      jsonschema:"the longest the choice waits, as a Go duration such as 30m or 8h; applies only to a choice that waits; omit for the choice's max, else the default 8h"`
}

// epicFollowArgs is the arguments of epic_follow, which takes none.
type epicFollowArgs struct{}

// epicRetryArgs is the arguments of epic_retry, described for its input schema. Node names the workflow node whose
// parked run reruns; omitted, the epic's park ends instead.
type epicRetryArgs struct {
	ID   string `json:"id"`
	Node string `json:"node,omitempty" jsonschema:"the workflow node id whose parked run reruns under its next attempt; omit to end the epic's park"`
}

// epicKickArgs is the arguments of epic_kick, described for its input schema. Text is the caller's words, which the
// planner reads at the epic's next plan run.
type epicKickArgs struct {
	ID   string `json:"id"`
	Text string `json:"text" jsonschema:"the caller's words, which the planner reads at the epic's next plan run"`
}

// epicTakeMainArgs is the arguments of epic_take_main, described for its input schema. Reason says why the epic takes
// origin's default branch now, and is recorded on the epic's decision.
type epicTakeMainArgs struct {
	ID     string `json:"id"`
	Reason string `json:"reason" jsonschema:"why the epic takes origin's default branch now, recorded on the epic's decision"`
}

// epicReleaseArgs is the arguments of epic_release, described for its input schema.
type epicReleaseArgs struct {
	ID string `json:"id"`
}

// epicCloseArgs is the arguments of epic_close, described for its input schema. By names the epic that replaces the
// closed one, which a superseded close requires.
type epicCloseArgs struct {
	ID   string `json:"id"`
	Kind string `json:"kind"         jsonschema:"the close kind: superseded, shipped or abandoned"`
	By   string `json:"by,omitempty" jsonschema:"the epic that replaces this one: required for superseded"`
}

// epicAmendArgs is the arguments of epic_amend, described for its input schema as epicCreateArgs is. Item is the evidence
// item the Requirement should hold, in protobuf JSON field names.
type epicAmendArgs struct {
	ID          string          `json:"id"`
	Requirement string          `json:"requirement"      jsonschema:"the id of the Requirement whose evidence item to amend, such as R2"`
	Item        json.RawMessage `json:"item"             jsonschema:"the evidence item the Requirement should hold in place of its own, in protobuf JSON field names: capture, limit, artifacts, supplied, conclusion, judge, kind and tests"`
	Reason      string          `json:"reason,omitempty" jsonschema:"why the item is amended, recorded with the amendment"`
}

// epicEscalateArgs is the arguments of epic_escalate, described for its input schema as epicCreateArgs is. Question is
// the Q<n> to escalate, and Reason says why no one before the owner can answer it.
type epicEscalateArgs struct {
	ID       string `json:"id"       jsonschema:"the id of the stored epic"`
	Question string `json:"question" jsonschema:"the Q<n> of the epic's open question to escalate, such as Q2"`
	Reason   string `json:"reason"   jsonschema:"why no one before the owner can answer the question"`
}

// epicInputs holds the input schema of each epic tool, by the arguments it takes.
type epicInputs struct {
	create, id, get, list, answer, follow, retry, kick, takeMain, release, close, amend, escalate json.RawMessage
}

// epicToolInputs returns the input schemas of the epic tools.
func epicToolInputs() (epicInputs, error) {
	var in epicInputs
	var err error
	if in.create, err = argumentSchema[epicCreateArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.id, err = argumentSchema[idArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.get, err = argumentSchema[epicGetArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.list, err = argumentSchema[epicListArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.answer, err = argumentSchema[epicAnswerArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.follow, err = argumentSchema[epicFollowArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.retry, err = argumentSchema[epicRetryArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.kick, err = argumentSchema[epicKickArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.takeMain, err = argumentSchema[epicTakeMainArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.release, err = argumentSchema[epicReleaseArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.close, err = argumentSchema[epicCloseArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.amend, err = argumentSchema[epicAmendArgs](nil); err != nil {
		return epicInputs{}, err
	}
	if in.escalate, err = argumentSchema[epicEscalateArgs](nil); err != nil {
		return epicInputs{}, err
	}
	return in, nil
}

// epicTools returns the epic tools, each calling epics: the record tools, then the control tools.
func epicTools(epics enginev1connect.EpicsClient) ([]Tool, error) {
	in, err := epicToolInputs()
	if err != nil {
		return nil, err
	}
	return append(epicRecordTools(epics, in), epicControlTools(epics, in)...), nil
}

// epicRecordTools returns the epic tools that create, read and answer epics, each calling epics with its input schema
// from in.
func epicRecordTools(epics enginev1connect.EpicsClient, in epicInputs) []Tool {
	return []Tool{
		{
			Name: "epic_create",
			Description: "Create an epic from an accepted contract, named by id; the epic takes that id and the " +
				"accepted version's words. base is the commit the epic starts from and is optional: omitted, the " +
				"epic starts at the base that accepting the contract stored, and a named base that differs from it " +
				"is recorded as a decision. decisions seeds the epic's " +
				"recorded decisions. workflow names the workflow the epic pins, epic by default. host names the " +
				"host the epic runs on: omitted, hosts.toml's default, else the controller; an unknown or " +
				"unreachable host is refused. Returns a short " +
				"acknowledgement, not the stored epic: the epic id, its phase and one line naming what changed. " +
				"A refusal names the field that failed.",
			InputSchema: in.create,
			Handler:     epicCreateHandler(epics),
		},
		{
			Name: "epic_get",
			Description: "Return a stored epic by id. Without part, it returns the one-screen text summary: its id, " +
				"title and phase, whether it is paused or why it is parked, its open questions, its task counts by " +
				"status, and each part with its item count and byte size. With part, it returns that part, one of " +
				"tasks, turns, decisions, questions, history, contract, workflow, report, task, question, decision " +
				"and turn. tasks, turns, decisions, questions and history give one line per item, 50 from offset by " +
				"default, and an offset <n> continues line when items remain past them. task (with task such as T3), " +
				"question (with question such as Q2), decision (with decision such as DL3) and turn (with turn such " +
				"as 3) return that item whole as protobuf JSON. contract, workflow, report, task, question, decision " +
				"and turn return limit runes from offset, 8000 by default, and name the offset that continues when " +
				"text remains past them.",
			InputSchema: in.get,
			Handler:     epicGetHandler(epics),
		},
		{
			Name:        "epic_list",
			Description: "List the stored epics as summaries: id, repository, title, phase, created and changed.",
			InputSchema: in.list,
			Handler:     epicListHandler(epics),
		},
		{
			Name: "epic_answer",
			Description: "Record a decision on an epic. question names the Q<n> the decision answers, and choice " +
				"names the choice it gives: a declared choice's id, or other, which needs text. A decision with " +
				"no question is a note, which takes no choice and returns a warning naming the questions still " +
				"open. A decision id already recorded with the same text returns the stored decision; other " +
				"text under that id is refused. Returns a short acknowledgement, not the stored epic: the epic id, " +
				"its phase and one line naming what changed. A note's warning is the acknowledgement's warning line.",
			InputSchema: in.answer,
			Handler:     epicAnswerHandler(epics),
		},
		{
			Name: "epic_follow",
			Description: "Return how often the owner took the advice of each question label, across all epics: " +
				"per label, the answered questions that had a recommendation and how many were answered with it.",
			InputSchema: in.follow,
			Handler:     epicFollowHandler(epics),
		},
	}
}

// epicKickDescription is the description of epic_kick.
const epicKickDescription = "Kick an epic by id: record text as a decision made by the caller and wake the epic's " +
	"planner with it at the epic's next plan run. An epic parked for its planner takes the kick, which its next turn " +
	"reads with the park. Refused for a paused epic, for an epic parked on a question the planner does not answer " +
	"(epic_answer answers the park question, or epic_retry ends the park, before a kick), and for an epic in an " +
	"ended phase, which takes no kick. Returns a short acknowledgement, not the stored epic: the epic id, its phase " +
	"and one line naming what changed."

// epicTakeMainDescription is the description of epic_take_main.
const epicTakeMainDescription = "Ask an epic that is still being built, by id, to take origin's default branch: " +
	"record reason as a decision made by the caller. Once no batch of the epic is being integrated, orrery merges " +
	"origin's default branch into the epic's stored base, runs every Done gate of the epic and the capture of each " +
	"Requirement that is green at the stored base on the merge, and moves the epic's branch, stored base and base " +
	"only when they pass. A merge that conflicts goes to a resolver step. A take that fails moves nothing and wakes " +
	"the epic's planner with why, naming the conflicted paths, and the epic's steerer is told how each take ends. " +
	"Tasks building on the old stored base compose onto the new one in their batch. The owner and any conversation " +
	"may call it. Refused for an epic in release or in a final phase. Returns a short acknowledgement, not the " +
	"stored epic: the epic id, its phase and one line naming what changed."

// takeMainChange is the line of an epic_take_main acknowledgement that names what changed.
const takeMainChange = "asked to take origin's default branch; the merge starts once no batch is being integrated, " +
	"and the epic's steerer is told how it ends"

// epicTakeMainTool returns the epic_take_main tool, which calls epics with its input schema from in.
func epicTakeMainTool(epics enginev1connect.EpicsClient, in epicInputs) Tool {
	return Tool{
		Name:        "epic_take_main",
		Description: epicTakeMainDescription,
		InputSchema: in.takeMain,
		Handler:     epicTakeMainHandler(epics),
	}
}

// epicControlTools returns the epic tools that pause, resume, stop, retry, kick, take main, release, close and amend
// epics, each calling epics with its input schema from in.
func epicControlTools(epics enginev1connect.EpicsClient, in epicInputs) []Tool {
	return []Tool{
		{
			Name: "epic_pause",
			Description: "Pause an epic by id, so the planner starts no turn for it and no limit reset resumes it. " +
				"Returns a short acknowledgement, not the stored epic: the epic id, its phase and one line naming " +
				"what changed. An epic the owner paused, or paused with no recorded source, is refused; " +
				"an epic a usage limit paused is accepted and stays paused past the reset.",
			InputSchema: in.id,
			Handler:     epicPauseHandler(epics),
		},
		{
			Name: "epic_resume",
			Description: "Clear the pause of an epic by id, if it is paused, and resume its limited task steps. " +
				"Returns a short acknowledgement, not the stored epic: the epic id, its phase and one line naming " +
				"what changed. An epic that is not paused and holds no limited task step is refused. A park " +
				"stays; epic_retry ends a park.",
			InputSchema: in.id,
			Handler:     epicResumeHandler(epics),
		},
		{
			Name: "epic_stop",
			Description: "Pause an epic by id and stop the step of its running turn. Returns a short " +
				"acknowledgement, not the stored epic: the epic id, its phase and one line naming what changed. " +
				"An epic with no running turn is refused, and nothing is stopped, unless it is releasing or its " +
				"release is stopped: then the release's open step is stopped if one runs, no further step starts, " +
				"and the epic is not paused. epic_release resumes a stopped release.",
			InputSchema: in.id,
			Handler:     epicStopHandler(epics),
		},
		{
			Name: "epic_retry",
			Description: "End the park of an epic by id, so the planner starts its turns again. With node, rerun " +
				"the parked workflow node of that id under its next attempt instead, which also ends the park. " +
				"Returns a short acknowledgement, not the stored epic: the epic id, its phase and one line naming " +
				"what changed. Without node, an epic that is not parked is refused; with node, a node " +
				"that is not parked is refused.",
			InputSchema: in.retry,
			Handler:     epicRetryHandler(epics),
		},
		{
			Name:        "epic_kick",
			Description: epicKickDescription,
			InputSchema: in.kick,
			Handler:     epicKickHandler(epics),
		},
		epicTakeMainTool(epics, in),
		{
			Name: "epic_release",
			Description: "Release an epic by id. A stopped release resumes at its first unfinished step. " +
				"An epic that ended with gaps is released on the caller's word, logged as a decision made by the caller. " +
				"Returns a short acknowledgement, not the stored epic: the epic id, its phase and one line naming " +
				"what changed. Refused unless the release is stopped or the epic ended with gaps.",
			InputSchema: in.release,
			Handler:     epicReleaseHandler(epics),
		},
		{
			Name: "epic_close",
			Description: "Close an epic by id as superseded, shipped by hand or abandoned, which ends it. kind names the " +
				"close; superseded requires by, the epic that replaces it. The close answers the epic's open questions, " +
				"ends its running turn, node runs and steps. Returns a short " +
				"acknowledgement, not the stored epic: the epic id, its phase and one line naming what changed. " +
				"Refused for a superseded close without by.",
			InputSchema: in.close,
			Handler:     epicCloseHandler(epics),
		},
		{
			Name: "epic_amend",
			Description: "Amend the evidence item of a Requirement of an epic by id: requirement names it and item " +
				"is the whole item it should hold, which must pass the shape check a created epic's items pass. The " +
				"amendment starts checking: orreryd runs the new item's red at the epic's base and applies the item " +
				"only when that red is judged not to hold there; a red that holds refuses it and the old item stays. " +
				"The owner and the epic's steering conversation may change the conclusion and kind. Returns a short " +
				"acknowledgement, not the stored epic: the epic id, its phase and one line naming what changed.",
			InputSchema: in.amend,
			Handler:     epicAmendHandler(epics),
		},
		{
			Name: "epic_escalate",
			Description: "Escalate an open question of an epic by id to the owner, with reason, so the owner is " +
				"notified. An epic's questions, parks included, are its steerer's to answer: the owner is asked one " +
				"only once it is escalated, or when no session steers the epic. " +
				"Only the conversation that steers the epic, or the owner, may escalate; a step of the " +
				"epic is refused, as are an answered, replaced or already escalated question and an empty reason. " +
				"Returns a short acknowledgement, not the stored epic: the epic id, its phase and one line naming " +
				"what changed.",
			InputSchema: in.escalate,
			Handler:     epicEscalateHandler(epics),
		},
		{
			Name: "epic_steer",
			Description: "Move the steering of an epic by id to the calling conversation, which takes the epic over " +
				"from the conversation that steers it now. Returns a short acknowledgement, not the stored epic: " +
				"the epic id, its phase and one line naming what changed. A refusal names why the steering did not move.",
			InputSchema: in.id,
			Handler:     epicSteerHandler(epics),
		},
	}
}

// CallEpicTool runs the epic tool named name with args, as the MCP server runs it, and returns its result. A name that
// is not an epic tool is an error.
func CallEpicTool(
	ctx context.Context, epics enginev1connect.EpicsClient, name string, args json.RawMessage,
) (ToolResult, error) {
	tools, err := epicTools(epics)
	if err != nil {
		return ToolResult{}, err
	}
	for _, tool := range tools {
		if tool.Name == name {
			result, callErr := tool.Handler(ctx, Call{Arguments: args})
			if callErr != nil {
				return ToolResult{}, fmt.Errorf("run %s: %w", name, callErr)
			}
			return result, nil
		}
	}
	return ToolResult{}, fmt.Errorf("unknown epic tool %q", name)
}

// decodeProto decodes a tool's arguments into msg with protojson, refusing unknown keys.
func decodeProto(raw json.RawMessage, msg proto.Message) error {
	if err := protojson.Unmarshal(raw, msg); err != nil {
		return fmt.Errorf("decode arguments: %w", err)
	}
	return nil
}

// protoResult returns msg as the protobuf JSON text of a single text content block. Unpopulated fields are emitted,
// so an empty repeated field reads as an empty array.
func protoResult(msg proto.Message) (ToolResult, error) {
	text, err := protojson.MarshalOptions{EmitUnpopulated: true}.Marshal(msg)
	if err != nil {
		return ToolResult{}, fmt.Errorf("encode result: %w", err)
	}
	return textResult(json.RawMessage(text))
}

func epicCreateHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.CreateEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		created, err := epics.CreateEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		epic := created.Msg.GetEpic()
		return epicAck(epic, req.GetId(), createChange(epic)), nil
	}
}

// epicGetHandler answers epic_get. The arguments are checked before the epic is read, which the call reads once, with its
// history: the summary counts the history, and the history part lists it. Without a part, the answer is the summary.
func epicGetHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args epicGetArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if err := checkEpicGetArgs(args); err != nil {
			return ToolResult{}, err
		}
		got, err := epics.GetEpic(ctx, connect.NewRequest(&v1.GetEpicRequest{Id: args.ID, History: true}))
		if err != nil {
			return toolFailure(err), nil
		}
		text, err := epicGetText(args, got.Msg.GetEpic())
		if err != nil {
			return ToolResult{}, err
		}
		return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
	}
}

func epicListHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.ListEpicsRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		listed, err := epics.ListEpics(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(listed.Msg)
	}
}

func epicAnswerHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.AnswerEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		answered, err := epics.AnswerEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		status := answerPhase(epics.GetEpic(ctx, connect.NewRequest(&v1.GetEpicRequest{Id: req.GetEpicId()})))
		change := answerChange(&req, answered.Msg.GetDecision())
		return ackResult(ackText(ackHead(req.GetEpicId(), status), change, answered.Msg.GetWarning())), nil
	}
}

func epicFollowHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.FollowEpicsRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		followed, err := epics.FollowEpics(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(followed.Msg)
	}
}

func epicPauseHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.PauseEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		paused, err := epics.PauseEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return epicAck(paused.Msg.GetEpic(), req.GetId(), "paused"), nil
	}
}

func epicResumeHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.ResumeEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		resumed, err := epics.ResumeEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		change := resumeChange(resumed.Msg.GetResumed())
		return epicAck(resumed.Msg.GetEpic(), req.GetId(), change), nil
	}
}

func epicStopHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.StopEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		stopped, err := epics.StopEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		epic := stopped.Msg.GetEpic()
		return epicAck(epic, req.GetId(), stopChange(epic)), nil
	}
}

func epicRetryHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.RetryEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		retried, err := epics.RetryEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return epicAck(retried.Msg.GetEpic(), req.GetId(), retryChange(req.GetNode())), nil
	}
}

func epicKickHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.KickEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		kicked, err := epics.KickEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		change := "kicked; the planner reads the words at its next plan run"
		return epicAck(kicked.Msg.GetEpic(), req.GetId(), change), nil
	}
}

func epicTakeMainHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.TakeMainEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		asked, err := epics.TakeMainEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return epicAck(asked.Msg.GetEpic(), req.GetId(), takeMainChange), nil
	}
}

func epicCloseHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.CloseEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		closed, err := epics.CloseEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		change := closeChange(req.GetKind(), req.GetBy())
		return epicAck(closed.Msg.GetEpic(), req.GetId(), change), nil
	}
}

func epicAmendHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.AmendEvidenceRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		amended, err := epics.AmendEvidence(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		change := amendChange(amended.Msg.GetAmendment())
		return epicAck(amended.Msg.GetEpic(), req.GetId(), change), nil
	}
}

// epicEscalateHandler answers epic_escalate. The escalation's reply is not read: the change names the question and the
// reason the caller gave, and the phase is read after the escalation, as epic_answer reads it.
func epicEscalateHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.EscalateEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		if _, err := epics.EscalateEpic(ctx, connect.NewRequest(&req)); err != nil {
			return toolFailure(err), nil
		}
		status := answerPhase(epics.GetEpic(ctx, connect.NewRequest(&v1.GetEpicRequest{Id: req.GetId()})))
		change := fmt.Sprintf("question %s escalated to the owner: %s", req.GetQuestion(), req.GetReason())
		return ackResult(ackText(ackHead(req.GetId(), status), change)), nil
	}
}

func epicSteerHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		// epic_steer takes the id alone, so a session key is refused and the move names the calling conversation.
		var args idArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		moved, err := epics.MoveEpic(ctx, connect.NewRequest(&v1.MoveEpicRequest{Id: args.ID}))
		if err != nil {
			return toolFailure(err), nil
		}
		return epicAck(moved.Msg.GetEpic(), args.ID, "this conversation now steers the epic"), nil
	}
}

func epicReleaseHandler(epics enginev1connect.EpicsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var req v1.ReleaseEpicRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		released, err := epics.ReleaseEpic(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		change := releaseChange()
		return epicAck(released.Msg.GetEpic(), req.GetId(), change), nil
	}
}

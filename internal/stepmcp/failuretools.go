package stepmcp

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// failureUnavailableText is the text of the tool error every failure tool answers with when there is no Failures
// client.
const failureUnavailableText = "orrery failure ledger is unavailable: there is no orreryd connection"

// failureListArgs is the arguments of failure_list, described for its input schema. The handler decodes the arguments
// with protojson, which refuses an unknown key, so the struct is never decoded into.
type failureListArgs struct {
	Repository string `json:"repository,omitempty" jsonschema:"the repository whose items are listed; omitted lists the items of every repository"`
	Open       bool   `json:"open,omitempty"       jsonschema:"list only the items in state open"`
	Search     string `json:"search,omitempty"     jsonschema:"list only the items whose package, test, file, sign, kind or description holds this text, compared without case"`
	Kind       string `json:"kind,omitempty"       jsonschema:"list only the items of this kind, such as hang, compared without case"`
}

// failureGetArgs is the arguments of failure_get, described for its input schema as failureListArgs is.
type failureGetArgs struct {
	Item int64 `json:"item" jsonschema:"the id of the ledger item to read"`
}

// failureSetArgs is the arguments of failure_set, described for its input schema. The maker is flat, as the stage tools
// take theirs, and the handler builds the request's maker from it. decodeArguments refuses an unknown key.
type failureSetArgs struct {
	Item       int64  `json:"item"                 jsonschema:"the id of the ledger item to move"`
	State      string `json:"state"                jsonschema:"the state to move it to: open, fixing, closed or set_aside"`
	Words      string `json:"words"                jsonschema:"the words the state change is made with"`
	Epic       string `json:"epic,omitempty"       jsonschema:"the Change fixing the item, for fixing"`
	Maker      string `json:"maker"                jsonschema:"owner_serve, owner_conversation or conversation"`
	Quote      string `json:"quote,omitempty"      jsonschema:"the owner's words, for owner_conversation"`
	Reason     string `json:"reason,omitempty"     jsonschema:"why the conversation decides, for conversation"`
	Design     string `json:"design,omitempty"     jsonschema:"the design whose delegation the conversation rests on, for conversation"`
	Delegation int64  `json:"delegation,omitempty" jsonschema:"the seq of that delegation in the design's delegations, for conversation"`
}

// failureTools returns the failure tools, each calling failures. A nil failures answers each call with a tool error.
func failureTools(failures enginev1connect.FailuresClient) ([]Tool, error) {
	listInput, err := argumentSchema[failureListArgs](nil)
	if err != nil {
		return nil, err
	}
	getInput, err := argumentSchema[failureGetArgs](nil)
	if err != nil {
		return nil, err
	}
	setInput, err := argumentSchema[failureSetArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name: "failure_list",
			Step: true,
			Description: "List the failure ledger: each gate failure a change did not cause, recorded once per repository " +
				"by what failed. repository limits the list to one repository; omitted, it lists every repository's " +
				"items, most recently changed first. open lists only open items, and search only the items whose " +
				"package, test, file, sign, kind or description holds its text, compared without case. kind lists only " +
				"the items of that kind, such as hang, compared without case.",
			InputSchema: listInput,
			Handler:     failureListHandler(failures),
		},
		{
			Name:        "failure_get",
			Step:        true,
			Description: "Read one failure ledger item by id, with its occurrences, oldest first.",
			InputSchema: getInput,
			Handler:     failureGetHandler(failures),
		},
		{
			Name: "failure_set",
			Description: "Move a failure ledger item to open, fixing, closed or set_aside with words, and the maker who " +
				"moved it: owner_serve for the owner through serve, owner_conversation for the owner in the conversation " +
				"with quote, or conversation for the owner's decision with reason, which names the design and delegation " +
				"it rests on. Only the owner, or a conversation naming a delegation its design holds, may set an item " +
				"aside. change names the change fixing the item, for fixing. Returns the item as moved.",
			InputSchema: setInput,
			Handler:     failureSetHandler(failures),
		},
	}, nil
}

// failureUnavailable is the tool error of a failure tool with no Failures client.
func failureUnavailable() ToolResult {
	return toolFailure(errors.New(failureUnavailableText))
}

// failureListHandler answers failure_list with the ListFailures answer for the repository it names.
func failureListHandler(failures enginev1connect.FailuresClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if failures == nil {
			return failureUnavailable(), nil
		}
		var req v1.ListFailuresRequest
		if err := decodeSignal(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		listed, err := failures.ListFailures(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(listed.Msg)
	}
}

// failureGetHandler answers failure_get with the GetFailure answer for the item it names. A missing item is refused
// before the item is read.
func failureGetHandler(failures enginev1connect.FailuresClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if failures == nil {
			return failureUnavailable(), nil
		}
		var req v1.GetFailureRequest
		if err := decodeSignal(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		if req.GetItem() == 0 {
			return ToolResult{}, errors.New("item is required")
		}
		got, err := failures.GetFailure(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(got.Msg)
	}
}

// failureSetHandler answers failure_set with the SetFailure answer for the item it moves. A missing item or blank words
// is refused before the item is moved.
func failureSetHandler(failures enginev1connect.FailuresClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if failures == nil {
			return failureUnavailable(), nil
		}
		var args failureSetArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if args.Item == 0 {
			return ToolResult{}, errors.New("item is required")
		}
		if strings.TrimSpace(args.Words) == "" {
			return ToolResult{}, errors.New("words is required")
		}
		set, err := failures.SetFailure(ctx, connect.NewRequest(&v1.SetFailureRequest{
			Item: args.Item, State: args.State, Words: args.Words, Epic: args.Epic,
			Maker: &v1.FailureMaker{
				Kind: args.Maker, Quote: args.Quote, Reason: args.Reason, Design: args.Design,
				Delegation: args.Delegation,
			},
		}))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(set.Msg)
	}
}

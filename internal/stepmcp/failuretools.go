package stepmcp

import (
	"context"
	"errors"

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
}

// failureGetArgs is the arguments of failure_get, described for its input schema as failureListArgs is.
type failureGetArgs struct {
	Item int64 `json:"item" jsonschema:"the id of the ledger item to read"`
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
	return []Tool{
		{
			Name: "failure_list",
			Description: "List the failure ledger: each gate failure an epic did not cause, recorded once per repository " +
				"by what failed. repository limits the list to one repository; omitted, it lists every repository's " +
				"items, most recently changed first.",
			InputSchema: listInput,
			Handler:     failureListHandler(failures),
		},
		{
			Name:        "failure_get",
			Description: "Read one failure ledger item by id, with its occurrences, oldest first.",
			InputSchema: getInput,
			Handler:     failureGetHandler(failures),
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
		if err := decodeProto(call.Arguments, &req); err != nil {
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
		if err := decodeProto(call.Arguments, &req); err != nil {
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

package stepmcp

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// stepCheckArgs is the arguments of step_check. Id and Check name the step and its check. Round names the round to read
// the check in, zero for its last round.
type stepCheckArgs struct {
	ID    string `json:"id"`
	Check string `json:"check"`
	Round uint32 `json:"round,omitempty"`
}

// stepCheckHandler returns the handler of step_check, which reads one check of a step and makes one call for it. The
// call is retried on Unavailable, as step_result is.
func stepCheckHandler(steps enginev1connect.StepsClient, clock rpcretry.Clock) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		var args stepCheckArgs
		if err := decodeArguments(call.Arguments, &args); err != nil {
			return ToolResult{}, err
		}
		if err := requireString("id", args.ID); err != nil {
			return ToolResult{}, err
		}
		if err := requireString("check", args.Check); err != nil {
			return ToolResult{}, err
		}
		var read *connect.Response[v1.ReadStepCheckResponse]
		err := rpcretry.Do(ctx, clock, rpcretry.Unavailable, func(callCtx context.Context) error {
			var callErr error
			read, callErr = steps.ReadStepCheck(callCtx, connect.NewRequest(&v1.ReadStepCheckRequest{
				Id:    args.ID,
				Check: args.Check,
				Round: args.Round,
			}))
			return errors.Join(callErr)
		})
		if err != nil {
			return toolFailure(err), nil
		}
		text := renderStepCheck(read.Msg)
		return ToolResult{Content: []Content{{Type: textContentType, Text: text}}}, nil
	}
}

// renderStepCheck returns the text of reply. The first line names the check, its round and whether it passed, and its
// detail follows when it is not empty.
func renderStepCheck(reply *v1.ReadStepCheckResponse) string {
	outcome := "failed"
	if reply.GetOk() {
		outcome = "passed"
	}
	line := fmt.Sprintf("%s round %d: %s", reply.GetName(), reply.GetRound(), outcome)
	if detail := reply.GetDetail(); detail != "" {
		return line + "\n" + detail
	}
	return line
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// deliveryName is the name of the subcommand that carries the owner's delivery operations.
const deliveryName = "delivery"

// errDeliveryOwner refuses an owner operation inside a session. The service decides authority from the caller it is
// sent; this refusal says so before anything is sent.
var errDeliveryOwner = errors.New("delivery: only the owner agrees, controls and inspects here, outside any orrery " +
	"session; `orrery tool --help` lists what this session can run")

// runDelivery implements `orrery delivery agree|control|inspect`, the owner's operations of the Delivery service. It
// reads the request as one protojson object on stdin, where empty stdin is {}, and prints the response as protojson. A
// session orrery started is refused.
func runDelivery(
	ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string,
) error {
	if getenv(protocol.EnvSession) != "" {
		return errDeliveryOwner
	}
	if len(args) == 0 {
		return usagef("delivery: want agree|control|inspect")
	}
	verb := args[0]
	socket, err := sessionClient(opts, getenv)
	if err != nil {
		return fmt.Errorf("delivery: %w", err)
	}
	client := enginev1connect.NewDeliveryClient(socket, cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	var call func(input []byte) (string, error)
	switch verb {
	case "agree":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Agree, input, nil)
		}
	case "control":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Control, input, nil)
		}
	case "inspect":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Inspect, input, nil)
		}
	default:
		return usagef("delivery: unknown operation %q, want agree|control|inspect", verb)
	}
	if len(args) > 1 {
		return usagef("delivery %s: takes its request as one JSON object on stdin", verb)
	}
	input, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("delivery %s: read stdin: %w", verb, err)
	}
	if len(bytes.TrimSpace(input)) == 0 {
		input = []byte("{}")
	}
	text, err := call(input)
	if errors.Is(err, stepmcp.ErrDeliveryRequest) {
		return usagef("delivery %s: %w", verb, err)
	}
	if err != nil {
		return fmt.Errorf("delivery %s: %w", verb, err)
	}
	if _, err = fmt.Fprintln(stdout, text); err != nil {
		return fmt.Errorf("delivery %s: print result: %w", verb, err)
	}
	return nil
}

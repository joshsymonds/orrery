package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery"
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

// runDelivery implements `orrery delivery agree|control|guide|inspect|fleet|tell|move|recover`, the owner's operations of the
// Delivery service. It reads the request as one protojson object on stdin, where empty stdin is {}, and prints the
// response as protojson. A session orrery started is refused. Only recover works without the service.
func runDelivery(
	ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer, getenv func(string) string,
) error {
	if getenv(protocol.EnvSession) != "" {
		return errDeliveryOwner
	}
	if len(args) == 0 {
		return usagef("delivery: want agree|control|guide|inspect|fleet|tell|move|recover")
	}
	verb := args[0]
	if verb == "recover" {
		return recoverCommand(args, stdout, getenv)
	}
	socket, err := sessionClient(opts, getenv)
	if err != nil {
		return fmt.Errorf("delivery: %w", err)
	}
	client := enginev1connect.NewDeliveryClient(socket, cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	var call func(input []byte) (string, error)
	switch verb {
	case "fleet":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Fleet, input, nil)
		}
	case "agree":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Agree, input, nil)
		}
	case "move":
		return moveDesign(ctx, args, stdout, client, opts)
	case "tell":
		return tellDirector(ctx, args, stdin, stdout, client, opts)
	case "control":
		call = func(input []byte) (string, error) {
			data, err := bindExports(input, getenv)
			if err != nil {
				return "", err
			}
			input = data
			return stepmcp.CallDelivery(ctx, opts.clock, client.Control, input, nil)
		}
	case "guide":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Guide, input, nil)
		}
	case "inspect":
		call = func(input []byte) (string, error) {
			return stepmcp.CallDelivery(ctx, opts.clock, client.Inspect, input, nil)
		}
	default:
		return usagef("delivery: unknown operation %q, want agree|control|guide|inspect|fleet|tell|move|recover", verb)
	}
	if len(args) > 1 {
		return usagef("delivery %s: takes its request as one JSON object on stdin", verb)
	}
	return deliveryJSON(verb, stdin, stdout, call)
}

// recoverCommand shows, on the host of a guarded command, what that host knows while no controller answers. With
// --restore the owner has the earlier state put back now.
func recoverCommand(args []string, stdout io.Writer, getenv func(string) string) error {
	const restore = "--restore"
	if len(args) < 2 || len(args) > 3 || args[1] == restore || len(args) == 3 && args[2] != restore {
		return usagef("delivery recover EXECUTION [--restore]")
	}
	stateDir, err := nodeStateDir(getenv)
	if err != nil {
		return err
	}
	report, err := delivery.Recover(stateDir, args[1], clock.System{}, len(args) == 3)
	if err != nil {
		return fmt.Errorf("delivery recover: %w", err)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("delivery recover: encode the report: %w", err)
	}
	if _, err = fmt.Fprintln(stdout, string(data)); err != nil {
		return fmt.Errorf("delivery recover: print the report: %w", err)
	}
	return nil
}

func deliveryJSON(verb string, stdin io.Reader, stdout io.Writer, call func([]byte) (string, error)) error {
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

func tellDirector(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	client enginev1connect.DeliveryClient,
	opts globals,
) error {
	if len(args) != 4 {
		return usagef("delivery tell DESIGN GENERATION OPERATION reads a message from stdin")
	}
	gen, err := strconv.ParseInt(args[2], 10, 64)
	if err != nil {
		return usagef("delivery tell requires an agreement generation")
	}
	message, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read message: %w", err)
	}
	data, err := protojson.Marshal(
		&v1.ControlRequest{
			DesignId:    args[1],
			Generation:  gen,
			OperationId: args[3],
			Action:      &v1.ControlRequest_Message{Message: string(message)},
		},
	)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	if _, err = stepmcp.CallDelivery(ctx, opts.clock, client.Control, data, nil); err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	if _, err = fmt.Fprintln(stdout, "Message recorded for the Director."); err != nil {
		return fmt.Errorf("print confirmation: %w", err)
	}
	return nil
}

func bindExports(input []byte, getenv func(string) string) ([]byte, error) {
	var req v1.ControlRequest
	if err := protojson.Unmarshal(input, &req); err != nil {
		return nil, fmt.Errorf("%w: %w", stepmcp.ErrDeliveryRequest, err)
	}
	if req.GetEnvironment() == nil {
		return input, nil
	}
	recipe := req.GetEnvironment()
	recipe.Bindings = map[string]string{}
	for _, name := range recipe.Export {
		if value := getenv(name); value != "" {
			recipe.Bindings[name] = value
		}
	}
	data, err := protojson.Marshal(&req)
	return data, errors.Join(err)
}

func moveDesign(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	client enginev1connect.DeliveryClient,
	opts globals,
) error {
	if len(args) != 4 || args[2] != "--host" || args[1] == "" || args[3] == "" {
		return usagef("delivery move DESIGN --host HOST")
	}
	current, err := client.Inspect(ctx, connect.NewRequest(&v1.InspectRequest{DesignId: args[1], Part: "index"}))
	if err != nil {
		return fmt.Errorf("inspect placement: %w", err)
	}
	data, err := protojson.Marshal(
		&v1.ControlRequest{
			DesignId:    args[1],
			Generation:  current.Msg.Design.GetGeneration(),
			OperationId: "move-" + rand.Text(),
			Action:      &v1.ControlRequest_MoveHost{MoveHost: args[3]},
		},
	)
	if err != nil {
		return fmt.Errorf("encode move: %w", err)
	}
	result, err := stepmcp.CallDelivery(ctx, opts.clock, client.Control, data, nil)
	if err != nil {
		return fmt.Errorf("move Design: %w", err)
	}
	_, err = fmt.Fprintln(stdout, result)
	return errors.Join(err)
}

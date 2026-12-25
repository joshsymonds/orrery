package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

func sessionPlacement(
	ctx context.Context,
	clock rpcretry.Clock,
	socket, verb string,
	args []string,
	out io.Writer,
) error {
	if len(args) == 0 || args[0] == "" || verb == "inspect" && len(args) != 1 {
		return sessionForm(verb, "ID")
	}
	req := &v1.MoveRequest{Id: args[0]}
	if verb == moveVerb {
		if err := moveArguments(req, args[1:]); err != nil {
			return err
		}
	}
	client := enginev1connect.NewSessionPlacementClient(SessionHTTPClient(socket), SessionBaseURL)
	current, err := client.InspectSession(ctx, connect.NewRequest(&v1.InspectSessionRequest{Id: req.Id}))
	if err != nil {
		return sessionFailure(verb, socket, err)
	}
	p := current.Msg.Placement
	if verb == moveVerb {
		req.ExpectedGeneration = p.GetGeneration()
		req.Operation, err = newRequestID()
		if err != nil {
			return sessionFailure(verb, socket, err)
		}
		err = rpcretry.Do(ctx, clock, rpcretry.Unavailable, func(ctx context.Context) error {
			res, e := client.Move(ctx, connect.NewRequest(req))
			if e == nil {
				p = res.Msg.Placement
			}
			return errors.Join(e)
		})
		if err != nil {
			return sessionFailure(verb, socket, err)
		}
	}
	data, err := (protojson.MarshalOptions{EmitDefaultValues: true}).Marshal(p)
	if err != nil {
		return fmt.Errorf("encode placement: %w", err)
	}
	if _, err = fmt.Fprintln(out, string(data)); err != nil {
		return fmt.Errorf("write placement: %w", err)
	}
	return nil
}

const moveForm = "ID --host HOST [--harness HARNESS] [--model MODEL]"

const moveVerb = "move"

func moveArguments(req *v1.MoveRequest, args []string) error {
	flags := args
	fields := map[string]*string{"--host": &req.Host, "--harness": &req.Harness, "--model": &req.Model}
	for len(flags) >= sessionTwoArgs {
		field := fields[flags[0]]
		if field == nil || *field != "" || flags[1] == "" {
			return sessionForm(moveVerb, moveForm)
		}
		*field = flags[1]
		flags = flags[sessionTwoArgs:]
	}
	if len(flags) > 0 || req.Host == "" {
		return sessionForm(moveVerb, moveForm)
	}
	return nil
}

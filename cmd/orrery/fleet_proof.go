package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Exercise is deliberately a single attempt, not a retrying session command.
func exerciseFleet(ctx context.Context, socket string, args []string, out io.Writer, getenv func(string) string) error {
	if len(args) != 2 || !fleetproof.ValidReceiptID(args[0]) || !fleetproof.ValidReceiptID(args[1]) {
		return usagef("fleet exercise: expected opaque SCENARIO EXERCISE_ID")
	}
	path, err := protocol.SocketPath(socket, getenv)
	if err != nil {
		return fmt.Errorf("fleet control: %w", err)
	}
	client := enginev1connect.NewFleetProofControlClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(path)),
		cli.SessionBaseURL,
	)
	req := &v1.ExerciseFleetRequest{
		Scenario:   &v1.FleetScenarioRef{Version: fleetproof.Version, ScenarioId: args[0]},
		ExerciseId: args[1],
	}
	response, err := client.ExerciseFleet(ctx, connect.NewRequest(req))
	if err != nil {
		var rpc *connect.Error
		if errors.As(err, &rpc) && connect.IsWireError(err) {
			return fmt.Errorf("fleet exercise: %s; reconcile by exercise ID before any new action", rpc.Message())
		}
		return errors.New("fleet control unavailable or reply lost; reconcile by exercise ID, do not replay")
	}
	ref := response.Msg.GetReceipt()
	if response.Msg.ExerciseId != req.ExerciseId || ref.GetReceiptId() != req.ExerciseId ||
		ref.Version != fleetproof.Version ||
		ref.Sha256 == "" {
		return errors.New("fleet exercise publication unconfirmed; reconcile by exercise ID")
	}
	_, err = fmt.Fprintf(out, "published receipt=%s sha256=%s; verify separately\n", ref.ReceiptId, ref.Sha256)
	return fleetOutputError(err)
}

func verifyFleet(ctx context.Context, args []string, out io.Writer, getenv func(string) string) error {
	requirement := "R12"
	if len(args) == 4 && args[2] == "--requirement" && (args[3] == "R10" || args[3] == "R11") {
		requirement, args = args[3], args[:2]
	}
	if !slices.Equal(args, []string{"--latest-receipt", "--allow-absent"}) {
		return usagef("fleet verify: expected --latest-receipt --allow-absent [--requirement R10|R11]")
	}
	// Resolve the same location as the controller, without opening its database.
	path, err := store.Path(getenv)
	if err != nil || !filepath.IsAbs(path) {
		return errors.New("fleet verify: absolute controller state directory required")
	}
	reader := fleetproof.ReceiptReader{StateDir: filepath.Join(filepath.Dir(path), "fleet-proof")}
	receipt, err := reader.Latest(ctx)
	if errors.Is(err, fleetproof.ErrAbsent) {
		_, err = fmt.Fprintf(out, "%s: no receipt (build observation only; not live proof)\n", requirement)
		return fleetOutputError(err)
	}
	if err != nil {
		return fmt.Errorf("fleet verify: %w", err)
	}
	exercise := new(v1.FleetExercise)
	if proto.Unmarshal(receipt.Bytes, exercise) != nil {
		return errors.New("fleet verify: unreadable receipt")
	}
	current, err := reader.Current(ctx, exercise.Scenario)
	if err != nil {
		return errors.New("fleet verify: protected deployed pins missing or invalid")
	}
	trace := fleetproof.Trace{Exercise: exercise, Current: current, Ref: receipt.Ref}
	verifier := fleetproof.Verifier{}
	verdict := (fleetproof.Contributions{Checks: verifier}).Contribution(trace, requirement)
	if _, err = fmt.Fprintf(out, "%s fleet verification\n", requirement); err != nil {
		return fleetOutputError(err)
	}
	if err = verifier.Report(out, trace, verdict); err != nil {
		return fmt.Errorf("fleet verify: %w", err)
	}
	if verdict.Outcome != fleetproof.Proven {
		return fmt.Errorf("fleet verify: %s %s", requirement, verdict.Outcome)
	}
	_, err = fmt.Fprintf(out, "sealed_base64=%s\n", base64.StdEncoding.EncodeToString(receipt.Bytes))
	return fleetOutputError(err)
}

func fleetOutputError(err error) error {
	if err != nil {
		return fmt.Errorf("write fleet report: %w", err)
	}
	return nil
}

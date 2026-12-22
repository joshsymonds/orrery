// Command proofproject exposes the reviewed project recipes over JSON.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const runAction = "run"

type handler func(context.Context, Request, proof.Recipe, Execute) (Result, error)

type goHandler func(context.Context, Request, proof.Recipe, Execute, []Expected) (Result, error)
type stages struct {
	discover  handler
	goBatch   goHandler
	auxiliary handler
}

func (s stages) dispatch(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || (args[0] != "discover" && args[0] != runAction) {
		return fmt.Errorf("usage: proofproject discover|run RECIPE")
	}
	var req Request
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("request: %w", err)
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing request data")
	}
	recipe, err := req.validate(args)
	if err != nil {
		return err
	}
	var result Result
	if args[0] == runAction {
		result, err = s.run(ctx, req, recipe)
	} else {
		result, err = s.discover(ctx, req, recipe, local(req.Root))
	}
	if err != nil {
		return err
	}
	if deliveryErr := req.verifyDelivery(ctx, result.Manifest); deliveryErr != nil {
		return deliveryErr
	}
	return writeResult(out, args[0], req, result)
}

func (s stages) run(ctx context.Context, req Request, recipe proof.Recipe) (Result, error) {
	var scope []Expected
	if len(req.Recheck) > 0 || len(req.Delivery) > 0 {
		verified, err := verifyRuntime(ctx, req, recipe)
		if err != nil {
			return Result{}, err
		}
		scope = verified
	}
	switch recipe.Discovery[0].Kind {
	case "go":
		return s.goBatch(ctx, req, recipe, local(req.Root), scope)
	case "aux", "claim":
		return s.auxiliary(ctx, req, recipe, local(req.Root))
	default:
		return Result{}, fmt.Errorf("unsupported batch kind")
	}
}

func writeResult(out io.Writer, action string, req Request, result Result) error {
	if action == runAction && len(req.Claims) > 1 {
		if aggregateErr := aggregateClaims(&result, len(req.Claims)); aggregateErr != nil {
			return aggregateErr
		}
	}
	result.Version = proof.Version
	result.DeclarationSHA256 = req.DeclarationSHA256
	result.Phase = req.Phase
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}

func main() {
	s := stages{discover, goBatch, auxiliary}
	if err := s.dispatch(context.Background(), os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// The declaration has one member. Retain each command, report and claim
// under that member and preserve any failure or mixed outcome.
func aggregateClaims(result *Result, count int) error {
	observation := result.Observation
	if observation == nil || observation.Coverage == nil || len(observation.Members) != count {
		return fmt.Errorf("incomplete claim batch")
	}
	aggregate := &v1.ProofRecord_Member{Name: "accepted-claim", Witness: "accepted-claim", State: observation.Integrity}
	for _, member := range observation.Members {
		if member.GetName() != aggregate.Name || member.Witness != aggregate.Witness {
			return fmt.Errorf("unexpected claim member")
		}
		aggregate.Reason += member.Reason + "\n"
		for _, out := range member.Outputs {
			// Claims that share a command cite the same outputs.
			if !slices.Contains(aggregate.Outputs, out) {
				aggregate.Outputs = append(aggregate.Outputs, out)
			}
		}
	}
	observation.Members = []*v1.ProofRecord_Member{aggregate}
	observation.Coverage.Members = []string{aggregate.Name}
	return nil
}

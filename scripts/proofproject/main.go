// Command proofproject exposes the reviewed project recipes over JSON.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/joshsymonds/orrery/internal/proof"
)

const runAction = "run"

type handler func(context.Context, Request, proof.Recipe, Execute) (Result, error)

type stages struct{ discover, goBatch, auxiliary handler }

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
	stage := s.discover
	if args[0] == runAction {
		if len(req.Recheck) > 0 {
			if runtimeErr := verifyRuntime(ctx, req, recipe); runtimeErr != nil {
				return runtimeErr
			}
		}
		switch recipe.Discovery[0].Kind {
		case "go":
			stage = s.goBatch
		case "aux", "claim":
			stage = s.auxiliary
		default:
			return fmt.Errorf("unsupported batch kind")
		}
	}
	result, err := stage(ctx, req, recipe, local(req.Root))
	if err != nil {
		return err
	}
	result.Version = proof.Version
	result.DeclarationSHA256 = req.DeclarationSHA256
	result.Phase = req.Phase
	if err = json.NewEncoder(out).Encode(result); err != nil {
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

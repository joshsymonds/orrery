package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func proofTrace(ctx context.Context, client orreryv1connect.ProofsClient, args []string, stdout io.Writer) error {
	var query stepmcp.ProofQuery
	flags := flag.NewFlagSet("plan trace", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&query.Design, "design", "", "design id")
	flags.StringVar(&query.Contract, contractName, "", "agreement id")
	flags.StringVar(&query.Change, changeName, "", "change id")
	flags.Int64Var(&query.Version, "version", 0, "agreement version")
	flags.Int64Var(&query.Plan, planName, 0, "plan revision")
	flags.StringVar(&query.Requirement, "requirement", "", "canonical requirement id")
	flags.StringVar(&query.Snapshot, "snapshot", "", "proof snapshot")
	flags.StringVar(&query.Continuation, "continuation", "", "cursor from previous page")
	flags.Func("page-size", "page size", func(value string) error {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return fmt.Errorf("page size: %w", err)
		}
		query.PageSize = uint32(n)
		return nil
	})
	flags.StringVar(&query.Context, "context", "", "proof context section")
	flags.StringVar(&query.Focus, "focus", "", "opaque context entry key")
	flags.StringVar(&query.RecordID, "record-id", "", "exact record")
	flags.StringVar(&query.LinkID, "link-id", "", "exact edge")
	flags.StringVar(&query.Links, "links", "", "neighbors of record")
	flags.BoolVar(&query.Reverse, "reverse", false, "incoming links")
	flags.StringVar(&query.ObservationID, "observation-id", "", "observation for output bytes")
	flags.StringVar(&query.Run, "run", "", "output run")
	flags.StringVar(&query.Kind, "kind", "", "output kind")
	flags.StringVar(&query.Name, "name", "", "artifact name")
	if err := flags.Parse(args); err != nil {
		return usagef("plan trace: %v", err)
	}
	if flags.NArg() != 0 {
		return usagef("plan trace: unexpected argument %q", flags.Arg(0))
	}
	text, err := query.Read(ctx, client)
	if err != nil {
		return fmt.Errorf("plan trace: %w", err)
	}
	if _, err = fmt.Fprintln(stdout, text); err != nil {
		return fmt.Errorf("write proof page: %w", err)
	}
	return nil
}

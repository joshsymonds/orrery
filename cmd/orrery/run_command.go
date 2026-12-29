package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func placedRun(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	q := new(v1.RunCommandRequest)
	flags.StringVar(&q.Host, "host", "", "execution host")
	flags.StringVar(&q.OwnerInstruction, "owner-instruction", "", "current owner request to schedule this checkout")
	defaults := flags.Bool("schedule", false, "schedule using .orrery.toml defaults")
	schedule := new(v1.Schedule)
	flags.Int64Var(&schedule.Cpus, "cpus", 0, "scheduled CPUs")
	flags.Int64Var(&schedule.MemoryMib, "memory-mib", 0, "scheduled memory in MiB")
	flags.BoolVar(&q.Reuse, "reuse", false, "accept equivalent scheduled work")
	flags.StringVar(&q.DesignId, "design-id", "", "Design directed by this conversation")
	flags.Int64Var(&q.Generation, "generation", 0, "agreed Design generation")
	flags.StringVar(&q.Revision, "revision", "", "base or Candidate for evidence")
	flags.StringVar(&q.OperationId, "id", "", "operation ID")
	flags.BoolVar(&q.Cancel, "cancel", false, "stop")
	flags.BoolVar(&q.Await, "await", false, "wait for a receipt")
	async := flags.Bool("async", false, "return after submission")
	if err := flags.Parse(args); err != nil {
		return usagef("run: %w", err)
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "cpus" || f.Name == "memory-mib" {
			q.Schedule = schedule
		}
	})
	if q.Schedule != nil && (schedule.Cpus < 1 || schedule.MemoryMib < 1) {
		return usagef("run: supply positive --cpus and --memory-mib together")
	}
	if *defaults {
		q.Schedule = schedule
	}
	q.Argv = flags.Args()
	if err := completeRun(q, *async, stderr, getenv); err != nil {
		return err
	}
	socket, err := sessionClient(opts, getenv)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	client := enginev1connect.NewCommandsClient(
		socket,
		cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)),
	)
	res, err := client.RunCommand(ctx, connect.NewRequest(q))
	if err != nil {
		return fmt.Errorf("run %s: %w", q.OperationId, err)
	}
	data, err := protojson.Marshal(res.Msg)
	if err != nil {
		return fmt.Errorf("encode receipt: %w", err)
	}
	if _, err = fmt.Fprintln(stdout, string(data)); err != nil {
		return errors.Join(err)
	}
	if q.Await && res.Msg.GetExitCode() != 0 {
		return statusError{code: max(1, int(res.Msg.GetExitCode()))}
	}
	return nil
}

func completeRun(q *v1.RunCommandRequest, async bool, stderr io.Writer, getenv func(string) string) error {
	if err := stepmcp.CheckRunCommand(q); err != nil {
		return usagef("run: %w", err)
	}
	if len(q.Argv) == 0 {
		if q.OperationId == "" || async || q.Schedule != nil || q.Revision != "" {
			return usagef("run --id ID [--await] [--cancel]")
		}
		return nil
	}
	if async && q.Await {
		return usagef("run: choose --async or --await")
	}
	if q.OperationId == "" {
		q.OperationId = rand.Text()
	}
	q.Await = !async
	if getenv(protocol.EnvSession) == "" {
		dir, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("run: %w", err)
		}
		q.Directory = dir
	}
	fmt.Fprintln(stderr, "command", q.OperationId)
	return nil
}

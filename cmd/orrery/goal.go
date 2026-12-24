package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/joshsymonds/orrery/internal/goal"
)

const goalListVerb = "list"

func runGoal(
	ctx context.Context,
	opts globals,
	args []string,
	out, stderr io.Writer,
	getenv func(string) string,
) error {
	if len(args) == 0 {
		return errors.New("goal list|get|set|pause|resume|cancel|extend [SESSION] [options]")
	}
	verb := args[0]
	args = args[1:]
	var a goal.Command
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		a.Session = args[0]
		args = args[1:]
	}
	f := flag.NewFlagSet("goal", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&a.Session, "session", a.Session, "target session")
	f.StringVar(&a.Duration, "duration", "", "elapsed wall time, including waits")
	f.StringVar(&a.Deadline, "deadline", "", "absolute RFC3339 deadline")
	f.StringVar(&a.AtLimit, "at-limit", "", "wrap-up guidance")
	f.StringVar(&a.Operation, "operation-id", rand.Text(), "stable retry ID")
	f.Int64Var(&a.TokenBudget, "token-budget", 0, "total tokens including cache reads and writes")
	f.Int64Var(&a.Expected, "revision", 0, "expected revision")
	if err := f.Parse(args); err != nil {
		return fmt.Errorf("goal: %w", err)
	}
	switch verb {
	case "set":
		a.Objective = strings.Join(f.Args(), " ")
	case goalListVerb, "get":
	case "pause", "resume", "cancel", "extend":
		a.Action = verb
		verb = "control"
	default:
		return fmt.Errorf("unknown goal command %q", verb)
	}
	if verb != "set" && f.NArg() != 0 {
		return errors.New("unexpected goal argument")
	}
	b, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("goal: %w", err)
	}
	return runTool(ctx, opts, []string{"goal_" + verb}, bytes.NewReader(b), out, stderr, getenv)
}

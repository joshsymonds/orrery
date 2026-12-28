// Command fleet is the Orrery project's trusted helper for distributing one package to its hosts and switching them.
// docs/delivery/orrery-fleet.md describes its commands, records and limits. It decides nothing about a Release: it
// carries out authorized requests and answers with what it observed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// Exit codes. A caller that keeps only the code still knows whether to go on, wait or stop.
const (
	exitDone  = 0
	exitError = 1
	exitStop  = 3
	exitWait  = 75
)

// Outcomes that several commands share.
const (
	outcomeReady     = "ready"
	outcomeInstalled = "installed"
	outcomePending   = "pending"
	outcomeStopped   = "stopped"
	outcomeRefused   = "refused"
	outcomeRunning   = "running"
	outcomeOffline   = "offline"
	outcomeHealthy   = "healthy"
	outcomeFailed    = "failed"
	outcomeUnknown   = "unknown"
	outcomeUncertain = "uncertain"
	outcomeRestored  = "restored"
	outcomeHeld      = "held"
	outcomeError     = "error"
)

func exitCode(outcome string) int {
	switch outcome {
	case outcomeRunning, outcomePending, outcomeOffline:
		return exitWait
	case outcomeReady, outcomeInstalled, outcomeHealthy, watchArmed, watchDisarmed, watchTransferred, watchReconciled,
		outcomeHeld, "observed", "clear", "released", "unpinned":
		return exitDone
	default:
		return exitStop
	}
}

// The loops that this helper starts for itself.
const (
	commandRecover   = "recover"
	commandSupervise = "supervise"
	commandWatch     = "watch-run"
)

// verdict is part of everything that a command prints.
type verdict struct {
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
}

func (v verdict) result() string { return v.Outcome }

// refusal is a reason not to act. Nothing was written because of the request it answers.
type refusal struct{ reason string }

func (r refusal) Error() string { return r.reason }

func refuse(format string, args ...any) error { return refusal{fmt.Sprintf(format, args...)} }

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("orrery-fleet", flag.ContinueOnError)
	flags.SetOutput(stderr)
	config := flags.String("config", "", "the project's fleet.json")
	name := flags.String("host", "", "the host in it that this command runs on")
	if err := flags.Parse(args); err != nil {
		return exitError
	}
	h, err := loadHost(*config, *name)
	if err == nil && flags.Arg(0) == "on" {
		return h.pass(ctx, flags.Args()[1:], stdin, stdout, stderr)
	}
	var out any
	if err == nil {
		out, err = h.command(ctx, flags.Arg(0), flags.Arg(1), stdin)
	}
	var no refusal
	switch {
	case errors.As(err, &no):
		out = verdict{outcomeRefused, no.reason}
	case err != nil:
		out = verdict{outcomeError, err.Error()}
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	reached, ok := out.(interface{ result() string })
	if encodeErr := encoder.Encode(out); encodeErr != nil || !ok || reached.result() == outcomeError {
		return exitError
	}
	if err == nil && (flags.Arg(0) == commandSupervise || flags.Arg(0) == commandWatch) {
		// The service manager restarts a loop that broke. One that reached an outcome has done its work.
		return exitDone
	}
	return exitCode(reached.result())
}

func (h *host) command(ctx context.Context, name, id string, stdin io.Reader) (any, error) {
	switch name {
	case "package":
		return input(ctx, stdin, h.publish)
	case "cached":
		return input(ctx, stdin, h.cached)
	case "prepare":
		return input(ctx, stdin, h.prepare)
	case "exposure":
		return input(ctx, stdin, h.exposure)
	case jointReserve:
		return input(ctx, stdin, h.reserveJoint)
	case "switch":
		return input(ctx, stdin, h.accept)
	case "watch-inbox":
		return input(ctx, stdin, func(_ context.Context, q inboxRequest) (any, error) {
			return h.inboxReceipt(id, q)
		})
	case "watch-arm":
		return input(ctx, stdin, h.arm)
	case "observe":
		now, err := h.observe(ctx)
		return observed{verdict{Outcome: "observed"}, now}, err
	case commandRecover:
		return input(ctx, stdin, func(ctx context.Context, d *decision) (any, error) { return h.recover(ctx, id, d) })
	default:
		return h.byID(ctx, name, id)
	}
}

func (h *host) byID(ctx context.Context, name, id string) (any, error) {
	if !identifier.MatchString(id) {
		return nil, fmt.Errorf(
			"unknown command %q, or its ID %q has other characters than letters, digits, . _ and -",
			name,
			id,
		)
	}
	switch name {
	case jointCancel, jointReturn, jointCheck, jointActivate, jointHandback, jointCommit, jointFinish, jointStatus:
		return h.joint(ctx, name, id, operation{})
	case "status":
		return h.status(ctx, id)
	case commandSupervise:
		return h.supervise(ctx, id)
	case "hold":
		return h.hold(id)
	case "unhold":
		return h.unhold(id)
	case "unpin":
		return h.unpin(id)
	case commandWatch:
		return h.watch(ctx, id)
	case "watch-status":
		return h.watchStatus(id)
	case "watch-disarm":
		return h.disarm(id)
	case "watch-reconcile":
		return h.reconcile(ctx, id)
	default:
		return nil, fmt.Errorf("unknown command %q", name)
	}
}

// input decodes one JSON request. An empty input is the zero request, which only recover accepts.
func input[T any](ctx context.Context, stdin io.Reader, act func(context.Context, T) (any, error)) (any, error) {
	var request T
	decoder := json.NewDecoder(stdin)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read the request: %w", err)
	}
	return act(ctx, request)
}

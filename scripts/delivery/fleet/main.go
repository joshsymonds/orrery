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
	"slices"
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
)

func exitCode(outcome string) int {
	switch outcome {
	case outcomeRunning, outcomePending, outcomeOffline:
		return exitWait
	case outcomeReady, outcomeInstalled, outcomeHealthy, watchArmed, watchDisarmed, watchTransferred, watchReconciled,
		"observed", "clear", "held", "released", "unpinned":
		return exitDone
	default:
		return exitStop
	}
}

// answer is what a command prints: any JSON object with an outcome.
type answer interface{ result() string }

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
	var out answer
	if err == nil {
		out, err = h.command(ctx, flags.Args(), stdin)
	}
	var no refusal
	switch {
	case errors.As(err, &no):
		out = verdict{outcomeRefused, no.reason}
	case err != nil:
		out = verdict{"error", err.Error()}
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if encodeErr := encoder.Encode(out); encodeErr != nil || out.result() == "error" {
		return exitError
	}
	return exitCode(out.result())
}

func (h *host) command(ctx context.Context, args []string, stdin io.Reader) (answer, error) {
	name, id := "", ""
	if len(args) > 0 {
		name = args[0]
	}
	takesID := slices.Contains([]string{
		"status", "supervise", "recover", "hold", "unhold", "unpin",
		"watch-run", "watch-status", "watch-disarm", "watch-reconcile",
	}, name)
	if takesID {
		if len(args) <= 1 || !identifier.MatchString(args[1]) {
			return nil, fmt.Errorf("%s needs one ID of letters, digits, dots, dashes and underscores", name)
		}
		id = args[1]
	}
	switch name {
	case "package":
		return input(stdin, func(r packageRequest) (answer, error) { return h.publish(ctx, r) })
	case "prepare":
		return input(stdin, func(r prepareRequest) (answer, error) { return h.prepare(ctx, r) })
	case "exposure":
		return input(stdin, func(r exposureRequest) (answer, error) { return h.exposure(ctx, r) })
	case "observe":
		now, err := h.observe(ctx)
		return observed{verdict{Outcome: "observed"}, now}, err
	case "switch":
		return input(stdin, func(o operation) (answer, error) { return h.accept(ctx, o) })
	case "status":
		return h.status(ctx, id)
	case "supervise":
		return h.supervise(ctx, id)
	case "recover":
		return input(stdin, func(d *decision) (answer, error) { return h.recover(ctx, id, d) })
	case "hold":
		return h.hold(id)
	case "unhold":
		return h.unhold(id)
	case "unpin":
		return h.unpin(id)
	case "watch-arm":
		return input(stdin, func(r watchRequest) (answer, error) { return h.arm(ctx, r) })
	case "watch-run":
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
func input[T any](stdin io.Reader, act func(T) (answer, error)) (answer, error) {
	var request T
	decoder := json.NewDecoder(stdin)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read the request: %w", err)
	}
	return act(request)
}

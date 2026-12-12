package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	getVerb      = "get"
	planName     = "plan"
	changeName   = "change"
	contractName = "contract"
	planDecide   = "decide"
	planProof    = "proof"
	planHistory  = "history"
	planReadForm = "plan get|proof|history (--design ID | --contract ID | --change ID) [--version N] [--plan N] [--requirement ID] [--snapshot ID]"
)

type planTarget struct{ url, device, file string }

// Only the authenticated public endpoint handles owner decisions. Never downgrade a missing
// model identity to an owner or substitute the owner's transport for a session's socket.
func planDecisionTarget(opts globals, args []string, getenv func(string) string) (planTarget, error) {
	session, tmux, pane := getenv(protocol.EnvSession), getenv("TMUX"), getenv("TMUX_PANE")
	if viaServeURL(args) {
		if len(args) != 5 || args[1] == "" || args[2] != "--device" || args[3] == "" || opts.daemonSocket != "" {
			return planTarget{}, usagef("want plan decide --url URL --device ID FILE|- without --socket")
		}
		if session != "" || tmux != "" || pane != "" {
			return planTarget{}, usagef("plan decide: a session cannot act as the owner through --url")
		}
		return planTarget{url: args[1], device: args[3], file: args[4]}, nil
	}
	if session == "" && (tmux == "" || pane == "") {
		return planTarget{}, usagef(
			"plan decide: a session is required on the daemon; owners use --url URL --device ID outside a session",
		)
	}
	return planTarget{}, nil
}

func planCommand(
	ctx context.Context,
	client orreryv1connect.DeliveryClient,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	device string,
) error {
	if len(args) == 0 {
		return usagef("want %s or plan decide [--url URL --device ID] FILE|-", planReadForm)
	}
	var record *v1.DeliveryRecord
	var err error
	switch args[0] {
	case getVerb, planProof, planHistory:
		record, err = readPlan(ctx, client, args[0], args[1:])
	case planDecide:
		record, err = decidePlan(ctx, client, args[1:], stdin, device)
	default:
		return usagef("want %s or plan decide [--url URL --device ID] FILE|-", planReadForm)
	}
	if err != nil {
		return err
	}
	if record == nil {
		return fmt.Errorf("plan %s: missing delivery record", args[0])
	}
	data, err := protojson.Marshal(record)
	if err != nil {
		return fmt.Errorf("plan %s: encode record: %w", args[0], err)
	}
	if _, err = fmt.Fprintln(stdout, string(data)); err != nil {
		return fmt.Errorf("plan %s: write record: %w", args[0], err)
	}
	return nil
}

func planQuery(args []string) (*v1.DeliveryGetRequest, error) {
	query := &v1.DeliveryGetRequest{}
	flags := flag.NewFlagSet(planName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&query.Design, "design", "", "design id")
	flags.StringVar(&query.Contract, contractName, "", "agreement id")
	flags.StringVar(&query.Change, changeName, "", "change id, including past plans")
	flags.Int64Var(&query.Version, "version", 0, "agreement version")
	flags.Int64Var(&query.Plan, planName, 0, "plan revision")
	flags.StringVar(&query.Requirement, "requirement", "", "canonical requirement id")
	flags.Func("snapshot", "judgment snapshot from plan history", func(value string) error {
		if value == "" {
			return errors.New("use a nonempty snapshot from plan history")
		}
		query.Snapshot = value
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return nil, usagef("%s: %w", planReadForm, err)
	}
	roots := 0
	for _, id := range []string{query.GetDesign(), query.GetContract(), query.GetChange()} {
		if id != "" {
			roots++
		}
	}
	if flags.NArg() != 0 || roots != 1 || query.GetVersion() < 0 || query.GetPlan() < 0 {
		return nil, usagef("want %s", planReadForm)
	}
	return query, nil
}

// Keep the parent identifiers and snapshot in both focused reads, without repeating execution specifications.
func readPlan(
	ctx context.Context,
	client orreryv1connect.DeliveryClient,
	verb string,
	args []string,
) (*v1.DeliveryRecord, error) {
	query, err := planQuery(args)
	if err != nil {
		return nil, err
	}
	response, err := client.Get(ctx, connect.NewRequest(query))
	if err != nil {
		return nil, fmt.Errorf("plan %s: %w", verb, err)
	}
	record := response.Msg.GetRecord()
	if record == nil {
		return nil, fmt.Errorf("plan %s: missing delivery record", verb)
	}
	if verb == planProof {
		record.Decisions = nil
	}
	if verb == planHistory {
		record.Requirements = nil
	}
	if verb != getVerb {
		record.Body, record.OwnerBody, record.PendingBody, record.PendingPlan = "", "", "", nil
		if record.GetPlan() != nil {
			record.GetPlan().Changes = nil
		}
	}
	return record, nil
}

func decidePlan(
	ctx context.Context,
	client orreryv1connect.DeliveryClient,
	args []string,
	stdin io.Reader,
	device string,
) (*v1.DeliveryRecord, error) {
	if len(args) != 1 {
		return nil, usagef("want plan decide [--url URL --device ID] FILE|-")
	}
	var data []byte
	var err error
	if args[0] == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(filepath.Clean(args[0]))
	}
	if err != nil {
		return nil, fmt.Errorf("plan decide: read %s: %w", args[0], err)
	}
	decision := &v1.DeliveryDecideRequest{}
	if err = protojson.Unmarshal(data, decision); err != nil {
		return nil, usagef("plan decide: %w", err)
	}
	if decision.GetCaller() != "" {
		return nil, usagef("plan decide: caller comes from the session")
	}
	if device == "" && (decision.GetQuote() != "" || len(decision.GetAccepting()) != 0) {
		return nil, usagef("plan decide: only the authenticated owner can supply quote or accepting")
	}
	request := connect.NewRequest(decision)
	if device != "" {
		request.Header().Set(clientinbox.HeaderDevice, device)
	}
	response, err := client.Decide(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("plan decide: %w", err)
	}
	return response.Msg.GetRecord(), nil
}

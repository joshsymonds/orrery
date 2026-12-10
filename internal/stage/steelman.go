package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The openings of a steelman pass's prompt, after the steelman contract: the discovery pass's and the closure pass's.
const (
	discoveryOpening = "Pass: discovery\n\n"
	closureOpening   = "Pass: closure\n\n"
)

// passes is what a design's steps show of its steelman passes: whether a discovery or a closure step is still running,
// and whether a discovery pass counts.
type passes struct {
	running, discoveryCounted bool
}

// runningRefusal is the message a steelman pass on contract is refused with while another pass whose reads name it
// runs. It names design_stage, which shows the step that runs.
func runningRefusal(contract string) string {
	return fmt.Sprintf("steelman: another pass of the design is still running on %s; design_stage shows it", contract)
}

// Steelman starts a steelman pass on the one contract or draft of the design its request names (testedContractOf) and
// answers with the step it started and whether the pass counted. A pass is refused only while another discovery or
// closure step whose reads name that contract runs. Otherwise it is a discovery pass when that contract has no counted
// discovery or the request sets fresh, and a closure pass on the contract's packet, the frozen ledger's items shown to
// it and the delta, which is required, in every other case. Passes have no budget: each call starts one.
func (s *Service) Steelman(
	ctx context.Context,
	req *connect.Request[v1.SteelmanRequest],
) (*connect.Response[v1.SteelmanResponse], error) {
	design := req.Msg.GetDesign()
	record, err := s.readDesign(ctx, design)
	if err != nil {
		return nil, err
	}
	contract, err := testedContractOf(record, req.Msg.GetContract())
	if err != nil {
		return nil, err
	}
	steps, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return nil, internalError(fmt.Errorf("list steps of design %s: %w", design, err))
	}
	state, err := contractPassesOf(ctx, s.cfg.Store, steps, contract)
	if err != nil {
		return nil, internalError(err)
	}
	if state.running {
		return nil, refuse(connect.CodeFailedPrecondition, runningRefusal(contract))
	}
	if len(state.discovery) == 0 || req.Msg.GetFresh() {
		return s.startDiscovery(ctx, req, record, contract)
	}
	return s.startClosure(ctx, req, record, contract)
}

// testedContractOf returns the contract or draft of record that a pass tests: requested when it names one of the design's
// contracts and drafts, and the design's one when requested is empty and the design holds exactly one. A design of more
// than one is refused without a requested contract, and any requested contract the design does not hold is refused too,
// each refusal naming the design's contracts and drafts. A design holding neither is refused as a failed precondition.
func testedContractOf(record store.DesignRecord, requested string) (string, error) {
	members := designMembers(record)
	switch {
	case len(members) == 0:
		return "", refuse(connect.CodeFailedPrecondition,
			fmt.Sprintf("steelman: design %s holds no contract or draft to steelman", record.ID))
	case requested == "" && len(members) == 1:
		return members[0], nil
	case requested == "":
		return "", refuse(connect.CodeInvalidArgument, fmt.Sprintf(
			"contract: design %s holds more than one contract or draft, so the pass names the one it tests; "+
				"the design holds %s", record.ID, strings.Join(members, ", ")))
	case !slices.Contains(members, requested):
		return "", refuse(connect.CodeInvalidArgument, fmt.Sprintf(
			"contract: %s is not a contract or draft of design %s; the design holds %s",
			requested, record.ID, strings.Join(members, ", ")))
	}
	return requested, nil
}

// designMembers returns the ids of the contracts of record in position order, then the ids of its drafts in created
// order: the contracts and drafts a steelman pass may test.
func designMembers(record store.DesignRecord) []string {
	members := make([]string, 0, len(record.Contracts)+len(record.Drafts))
	for _, contract := range record.Contracts {
		members = append(members, contract.ID)
	}
	for _, draft := range record.Drafts {
		members = append(members, draft.ID)
	}
	return members
}

// passesOf returns what the steps of the design show of its steelman passes. A kept return that does not decode is an
// error.
func (s *Service) passesOf(ctx context.Context, design string) (passes, error) {
	rows, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return passes{}, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	var state passes
	for _, row := range rows {
		if row.Kind != store.StepDiscovery && row.Kind != store.StepClosure {
			continue
		}
		step, readErr := s.cfg.Store.Step(ctx, row.Step)
		if readErr != nil {
			return passes{}, fmt.Errorf("read step %s of design %s: %w", row.Step, design, readErr)
		}
		if step.End == "" {
			state.running = true
		}
		_, counted, passErr := passOf(step)
		if passErr != nil {
			return passes{}, fmt.Errorf("decode return of %s step %s: %w", row.Kind, row.Step, passErr)
		}
		if row.Kind == store.StepDiscovery {
			state.discoveryCounted = state.discoveryCounted || counted
		}
	}
	return state, nil
}

// passOf returns the verdict of a steelman step from the return it kept, "" while it keeps none, and whether its pass
// counts. A pass counts when its step ended with a kept return whose verdict is not BLOCKED, as countedSteelmanPasses
// counts it. A kept return that does not decode is an error.
func passOf(step store.StepRow) (string, bool, error) {
	if step.Result == "" {
		return "", false, nil
	}
	ret, err := DecodeSteelman(step.Result)
	if err != nil {
		return "", false, err
	}
	return ret.Verdict, step.End != "" && ret.Verdict != blockedVerdict, nil
}

// startDiscovery starts the discovery pass on contract's packet, under the steelman role's agent, in the repository of
// the packet's first repository that has a checkout, the contract's own repository first, with every repository of the
// packet named (packetCheckouts). The step's subject is contract.
func (s *Service) startDiscovery(
	ctx context.Context, req *connect.Request[v1.SteelmanRequest], record store.DesignRecord, contract string,
) (*connect.Response[v1.SteelmanResponse], error) {
	read, err := s.packetOf(ctx, record, contract)
	if err != nil {
		return nil, err
	}
	host := s.stepHostOf(record)
	workspace, repository, opening, err := s.packetCheckouts(ctx, host, read)
	if err != nil {
		return nil, err
	}
	start, err := SteelmanStart(s.cfg.Getenv, workspace, discoveryOpening+opening+read.text)
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	start.Host = host
	start.Caller = callerOf(req.Header())
	return s.answerPass(ctx, start, store.DesignStep{
		Design: record.ID, Kind: store.StepDiscovery, Subject: contract, Repository: repository,
	}, read.reads)
}

// startClosure starts the closure pass on contract's packet, the frozen ledger's items shown to contract and the delta,
// which is required, under the steelman role's agent, in the repository packetCheckouts gives the packet's checkout.
// The step's subject is contract.
func (s *Service) startClosure(
	ctx context.Context, req *connect.Request[v1.SteelmanRequest], record store.DesignRecord, contract string,
) (*connect.Response[v1.SteelmanResponse], error) {
	delta := req.Msg.GetDelta()
	if err := requireField("delta", delta); err != nil {
		return nil, err
	}
	read, err := s.packetOf(ctx, record, contract)
	if err != nil {
		return nil, err
	}
	ledger, err := s.ledgerOf(ctx, record.ID)
	if err != nil {
		return nil, internalError(err)
	}
	host := s.stepHostOf(record)
	workspace, repository, opening, err := s.packetCheckouts(ctx, host, read)
	if err != nil {
		return nil, err
	}
	start, err := SteelmanStart(
		s.cfg.Getenv,
		workspace,
		closurePrompt(opening+read.text, frozenLedgerText(itemsShownTo(ledger, contract)), delta),
	)
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	start.Host = host
	start.Caller = callerOf(req.Header())
	return s.answerPass(ctx, start, store.DesignStep{
		Design: record.ID, Kind: store.StepClosure, Subject: contract, Repository: repository,
		Delta: delta,
	}, read.reads)
}

// packetCheckouts returns the workspace a steelman pass on read runs in on host, and the text that opens its packet,
// which names every repository read's contracts and drafts are based in with its checkout on host, so a design that
// spans repositories is read in each (repositoriesText). The pass runs in the checkout of the first repository, in
// packet order, that has one, and the repository it runs in is returned with it. A repository whose checkout cannot be
// made is named with why, so the pass runs on what it can read and says what it could not. Only a design none of whose
// repositories has a checkout is refused, with the first failure, since the pass has nowhere to run.
func (s *Service) packetCheckouts(ctx context.Context, host string, read packet) (string, string, string, error) {
	places := make([]string, len(read.repositories))
	var workspace, runsIn string
	var first error
	for i, repository := range read.repositories {
		checkout, err := s.workspaceOn(ctx, host, repository.path, "")
		switch {
		case err != nil:
			if first == nil {
				first = err
			}
			places[i] = "no checkout of it could be made on the pass's host: " + err.Error()
		case workspace == "":
			workspace, runsIn = checkout, repository.path
			places[i] = "your working directory is a checkout of it"
		default:
			places[i] = "checked out at " + checkout
		}
	}
	if workspace == "" {
		return "", "", "", first
	}
	return workspace, runsIn, repositoriesText(read.repositories, places), nil
}

// answerPass starts the pass start describes, stores its step on the design as row, records the reads the pass makes
// of its packet against the step, logs the start on the design and answers with the step and whether the pass counts.
// A pass just started has not returned, so it does not count yet. The start's words are the row's delta, which a
// discovery pass does not take.
func (s *Service) answerPass(
	ctx context.Context, start enginehost.StepStart, row store.DesignStep, reads []packetRead,
) (*connect.Response[v1.SteelmanResponse], error) {
	step, err := s.startStep(ctx, start, row)
	if err != nil {
		return nil, err
	}
	err = s.recordReads(ctx, step.GetStep(), reads)
	if err != nil {
		return nil, err
	}
	session, err := s.callerSession(ctx, start.Caller)
	if err != nil {
		return nil, err
	}
	err = s.logCall(ctx, row.Design, loggedCall{
		Session: session, What: "steelman started", IDs: []string{step.GetStep()}, Words: row.Delta,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.SteelmanResponse{Step: step, Pass: step.GetCounted()}), nil
}

// recordReads stores the reads of a pass's packet as the reads of step: one for each contract and draft the packet
// holds, at the version it holds. A read the store refuses is an internal error.
func (s *Service) recordReads(ctx context.Context, step string, reads []packetRead) error {
	stored := make([]store.StepRead, 0, len(reads))
	for _, read := range reads {
		stored = append(stored, store.StepRead{Step: step, Contract: read.contract, Version: read.version})
	}
	if err := s.cfg.Store.RecordStepReads(ctx, stored); err != nil {
		return internalError(fmt.Errorf("record reads of step %s: %w", step, err))
	}
	return nil
}

// closurePrompt returns the prompt of a closure pass: the packet, the frozen ledger as frozenLedgerText writes it, and
// the delta.
func closurePrompt(packet, ledger, delta string) string {
	return closureOpening + packet + "\n## The frozen ledger\n" + ledger + "\n## The delta\n" + delta + "\n"
}

// frozenLedgerText returns the frozen ledger as a markdown table of each item's id, contract, impact, disposition,
// reason and boundary, or "None." when it holds no item. Each cell's newlines become spaces and its pipes are escaped,
// so a cell stays one cell.
func frozenLedgerText(ledger []ledgerItem) string {
	if len(ledger) == 0 {
		return "None.\n"
	}
	cellOf := strings.NewReplacer("\r\n", " ", "\n", " ", "|", `\|`).Replace
	var doc strings.Builder
	doc.WriteString("| Item | Contract | Impact | Disposition | Reason | Boundary |\n|---|---|---|---|---|---|\n")
	for _, item := range ledger {
		cells := []string{item.ID, item.Contract, item.Impact, item.Disposition, item.Reason, item.Boundary}
		for i, cell := range cells {
			cells[i] = cellOf(cell)
		}
		fmt.Fprintf(&doc, "| %s |\n", strings.Join(cells, " | "))
	}
	return doc.String()
}

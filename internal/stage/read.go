package stage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testrunner"
)

// runningStatus is the status of a stage step that has not ended.
const runningStatus = "running"

// GetStage returns the stage of the design: the steps its design_steps rows record, oldest first, each with its step
// row's status and report, and the questions its design_questions rows record, oldest first, each with its answer once
// it has one. A steelman step carries its pass's verdict, whether the pass counts, and its typed return. It also
// returns the design's ledger, read as readLedger reads it, whether the ledger is frozen, and whether the discovery and
// closure passes counted. It also returns, for each contract and draft of the design, the counted passes whose reads
// name it. It also returns the design's log, oldest first, and its approaches, oldest first, with its choice of an
// approach, which is unset until one is stored. It also returns the
// design's delegations, oldest first, each with the decisions the conversation made under it. A design no step names
// has no steps, one no question names has no questions, one no line names has no log, and one no delegation names
// has none. A research or reproduce step carries the contract rows it became, as becameByStep gives them.
func (s *Service) GetStage(
	ctx context.Context,
	req *connect.Request[v1.GetStageRequest],
) (*connect.Response[v1.GetStageResponse], error) {
	design := req.Msg.GetDesign()
	rows, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return nil, internalError(err)
	}
	became, err := s.becameByStep(ctx, design, rows)
	if err != nil {
		return nil, internalError(err)
	}
	steps := make([]*v1.StageStep, 0, len(rows))
	for _, row := range rows {
		step, readErr := s.readStageStep(ctx, row)
		if readErr != nil {
			return nil, internalError(readErr)
		}
		step.Became = became[row.Step]
		steps = append(steps, step)
	}
	questions, err := s.cfg.Store.DesignQuestions(ctx, design)
	if err != nil {
		return nil, internalError(err)
	}
	var asked []*v1.StageQuestion
	for _, question := range questions {
		asked = append(asked, stageQuestionOf(question))
	}
	ledger, frozen, err := s.readLedger(ctx, design, rows)
	if err != nil {
		return nil, internalError(err)
	}
	var items []*v1.StageLedgerItem
	for _, item := range ledger {
		items = append(items, stageLedgerItemOf(item))
	}
	discoveryCounted, closureCounted := countedPasses(steps)
	contractPasses, err := s.contractPassesOfDesign(ctx, design, rows)
	if err != nil {
		return nil, internalError(err)
	}
	lines, err := s.cfg.Store.DesignLog(ctx, design)
	if err != nil {
		return nil, internalError(err)
	}
	var logged []*v1.StageLogLine
	for _, line := range lines {
		logged = append(logged, stageLogLineOf(line))
	}
	approaches, choice, err := s.readApproaches(ctx, design)
	if err != nil {
		return nil, err
	}
	delegations, err := s.cfg.Store.DesignDelegations(ctx, design)
	if err != nil {
		return nil, internalError(err)
	}
	var delegated []*v1.StageDelegation
	for _, delegation := range delegations {
		delegated = append(delegated, stageDelegationOf(delegation))
	}
	return connect.NewResponse(&v1.GetStageResponse{
		Stage: &v1.DesignStage{
			Design: design, Steps: steps, Questions: asked, Ledger: items, Frozen: frozen,
			DiscoveryCounted: discoveryCounted, ClosureCounted: closureCounted,
			ContractPasses: contractPasses,
			Log:            logged, Approaches: approaches, Choice: choice, Delegations: delegated,
		},
	}), nil
}

// contractPassesOfDesign returns one StageContractPasses for each contract and draft of design, in designMembers order:
// the ids of the counted discovery and closure steps of steps whose reads name it, as contractPassesOf finds them.
func (s *Service) contractPassesOfDesign(
	ctx context.Context, design string, steps []store.DesignStep,
) ([]*v1.StageContractPasses, error) {
	record, err := s.cfg.Store.Design(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("read design %s: %w", design, err)
	}
	members := designMembers(record)
	passes := make([]*v1.StageContractPasses, 0, len(members))
	for _, member := range members {
		found, passErr := contractPassesOf(ctx, s.cfg.Store, steps, member)
		if passErr != nil {
			return nil, passErr
		}
		passes = append(passes, &v1.StageContractPasses{
			Contract: member, Discoveries: found.discovery, Closures: found.closure,
		})
	}
	return passes, nil
}

// countedPasses reports whether a counted discovery step and whether a counted closure step are among steps.
func countedPasses(steps []*v1.StageStep) (bool, bool) {
	var discovery, closure bool
	for _, step := range steps {
		if !step.GetCounted() {
			continue
		}
		switch step.GetKind() {
		case store.StepDiscovery:
			discovery = true
		case store.StepClosure:
			closure = true
		}
	}
	return discovery, closure
}

// designResult keeps rejected attempts in the step history without promoting
// their raw JSON to a report or a ledger entry. Earlier offers keep their
// original counting rules, even for steps that exhausted their checks.
func designResult(step store.StepRow) string {
	checks := step.Checks
	for i := len(checks) - 1; i >= 0 && checks[i].Round == checks[len(checks)-1].Round; i-- {
		if checks[i].OK {
			continue
		}
		var offer struct {
			Title string `json:"title"`
		}
		if json.Unmarshal([]byte(step.Schema), &offer) == nil {
			switch offer.Title {
			case "Design research", "Design reproduction", "Steelman discovery", "Steelman closure":
				return ""
			}
		}
		break
	}
	return step.Result
}

// readStageStep returns the StageStep of row, the design step row, read with its step row from the store. A steelman
// step's verdict, whether it counts and its typed return come from its kept return. An ended step also carries the
// records it read.
func (s *Service) readStageStep(ctx context.Context, row store.DesignStep) (*v1.StageStep, error) {
	step, err := s.cfg.Store.Step(ctx, row.Step)
	if err != nil {
		return nil, fmt.Errorf("read step %s of design %s: %w", row.Step, row.Design, err)
	}
	step.Result = designResult(step)
	message := stageStepOf(row, step)
	if row.Kind == store.StepDiscovery || row.Kind == store.StepClosure {
		verdict, counted, passErr := passOf(step)
		if passErr != nil {
			return nil, fmt.Errorf("decode return of %s step %s of design %s: %w",
				row.Kind, row.Step, row.Design, passErr)
		}
		message.Verdict, message.Counted = verdict, counted
		if step.Result != "" {
			ret, decodeErr := DecodeSteelman(step.Result)
			if decodeErr != nil {
				return nil, fmt.Errorf("decode return of %s step %s of design %s: %w",
					row.Kind, row.Step, row.Design, decodeErr)
			}
			message.Steelman = steelmanMessageOf(ret)
		}
	}
	if step.End != "" {
		reads, readsErr := s.cfg.Store.StepReadsOf(ctx, row.Step)
		if readsErr != nil {
			return nil, fmt.Errorf("read reads of step %s of design %s: %w", row.Step, row.Design, readsErr)
		}
		message.Reads = stageStepReadsOf(reads)
	}
	return message, nil
}

// steelmanMessageOf returns the StageSteelmanReturn of ret: every field of the pass, with each finding's and concern's
// affected rows, each concern's evidence and change, and the closure pass's ledger words.
func steelmanMessageOf(ret SteelmanReturn) *v1.StageSteelmanReturn {
	message := &v1.StageSteelmanReturn{
		Status:               ret.Status,
		Pass:                 ret.Pass,
		Verdict:              ret.Verdict,
		StrongestCase:        ret.StrongestCase,
		StrongestAlternative: ret.StrongestAlternative,
		EvidenceAndCoverage:  ret.EvidenceAndCoverage,
		NotInspected:         ret.NotInspected,
		AsksFor:              ret.AsksFor,
		BlockedOn:            ret.BlockedOn,
	}
	for _, finding := range ret.Findings {
		message.Findings = append(message.Findings, &v1.StageSteelmanFinding{
			Id: finding.ID, Contract: finding.Contract, Impact: finding.Impact, Evidence: finding.Evidence,
			Change: finding.Change, Affects: steelmanRowRefsOf(finding.Affects),
		})
	}
	for _, item := range ret.Ledger {
		message.Ledger = append(message.Ledger, &v1.StageSteelmanWord{Id: item.ID, Word: item.Word, Note: item.Note})
	}
	for _, concern := range ret.Concerns {
		message.Concerns = append(message.Concerns, &v1.StageSteelmanConcern{
			Id: concern.ID, Contract: concern.Contract, Text: concern.Text, Evidence: concern.Evidence,
			Change: concern.Change, Affects: steelmanRowRefsOf(concern.Affects),
		})
	}
	return message
}

// steelmanRowRefsOf returns the StageRowRef of each contract row a finding or a concern concerns, in the order given.
func steelmanRowRefsOf(refs []SteelmanRowRef) []*v1.StageRowRef {
	messages := make([]*v1.StageRowRef, 0, len(refs))
	for _, ref := range refs {
		messages = append(messages, &v1.StageRowRef{Contract: ref.Contract, Row: ref.Row})
	}
	return messages
}

// stageStepOf returns the StageStep of the design step row and its step row. The step is running while it has not
// ended, and its status is then its own status. Its report is empty until it returns. An ended step carries when it
// ended and why, and a running step carries neither. A running step carries its doing line, which is empty until it
// runs a tool call; an ended step carries no doing line.
func stageStepOf(row store.DesignStep, step store.StepRow) *v1.StageStep {
	message := &v1.StageStep{
		Step:       row.Step,
		Kind:       row.Kind,
		Subject:    row.Subject,
		Repository: row.Repository,
		Revision:   row.Revision,
		Delta:      row.Delta,
		Created:    row.Created.Unix(),
		Status:     runningStatus,
		Report:     reportOf(row.Kind, step.Result),
	}
	if step.End != "" {
		message.Status = step.Status
		message.Ended = step.Ended.Unix()
		message.Reason = endReasonOf(step)
		return message
	}
	message.Doing = row.Doing
	return message
}

// endReasonOf returns why the ended step step failed or ended without a return: its stored reason, or, when it has none
// and kept no return, its end value, so a step that ended without a return always says why. A step that kept its return
// serves its stored reason, which is empty for a step that returned.
func endReasonOf(step store.StepRow) string {
	if step.Reason != "" || step.Result != "" {
		return step.Reason
	}
	return step.End
}

// stageStepReadsOf returns the records a step read as StageStepRead messages, in the order given.
func stageStepReadsOf(reads []store.StepRead) []*v1.StageStepRead {
	messages := make([]*v1.StageStepRead, 0, len(reads))
	for _, read := range reads {
		messages = append(messages, &v1.StageStepRead{Contract: read.Contract, Version: read.Version})
	}
	return messages
}

// reportOf returns the report of a step of kind whose kept return is result: the return verbatim for research, and the
// output testrunner renders for reproduce. A step that holds no return has an empty report.
func reportOf(kind, result string) string {
	if result == "" {
		return ""
	}
	if kind == store.StepReproduce {
		return testrunner.Output(result)
	}
	return result
}

// internalError returns err as the internal error a Stage RPC answers with when the store fails.
func internalError(err error) error {
	return errors.Join(connect.NewError(connect.CodeInternal, err))
}

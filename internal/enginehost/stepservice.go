package enginehost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
)

// stepsUnavailableMessage is the message every step RPC is refused with when there is no step store.
const stepsUnavailableMessage = "step store unavailable"

// StepCommands is the set of step operations the Steps service answers with. Steps satisfies it.
type StepCommands interface {
	Start(ctx context.Context, start StepStart) (string, error)
	Stop(ctx context.Context, id string) error
	Status(ctx context.Context, id string) (store.StepRow, error)
	RunningListings(ctx context.Context) ([]store.StepListing, error)
	CallerListings(ctx context.Context, caller store.Caller) ([]store.StepListing, error)
	Hold(ctx context.Context, id string) error
	Held(id string) bool
	Nudge(ctx context.Context, id, text string) error
	Resume(ctx context.Context, id string) error
}

// stepService implements the Steps RPCs over steps.
type stepService struct {
	getenv func(string) string
	goals  *Goals
	steps  StepCommands
}

// ready returns the refusal every step RPC gets when there is no step store.
func (s *stepService) ready(session string) error {
	if protocol.DeliverySession(session) {
		return errors.Join(
			connect.NewError(connect.CodePermissionDenied, errors.New("use the commissioned Delivery tools")),
		)
	}
	if s.steps == nil {
		return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New(stepsUnavailableMessage)))
	}
	return nil
}

func (s *stepService) StartStep(
	ctx context.Context,
	req *connect.Request[v1.StartStepRequest],
) (*connect.Response[v1.StartStepResponse], error) {
	if err := s.admitGoalStart(ctx, req); err != nil {
		return nil, err
	}
	// A step's end goes back to its caller, so a call that names no caller is refused before anything is started.
	caller, ok := callerOf(req.Header())
	if !ok {
		return nil, stepCommandError(fmt.Errorf("%w: the call carries no caller headers", ErrNoCaller))
	}
	// The host the call arrived as is the one hostrelay admitted its connection as, and the host the request names is its
	// host field. A call that names no host and arrived as none leaves both empty, and the default or the Steps' own host
	// takes it.
	agent, agents, schema, err := stepAssignment(req.Msg)
	if err != nil {
		return nil, err
	}
	id, err := s.steps.Start(ctx, StepStart{
		Goal:      req.Msg.Goal,
		Agent:     agent,
		Agents:    agents,
		Prompt:    req.Msg.GetPrompt(),
		Schema:    schema,
		Workspace: req.Msg.GetWorkspace(),
		Revision:  req.Msg.GetRevision(),
		ReadOnly:  req.Msg.GetReadOnly(),
		Owned:     req.Msg.GetOwnedPaths(),
		DoneValue: req.Msg.GetDoneValue(),
		Purpose:   req.Msg.GetPurpose(),
		Caller:    caller,
		Host:      req.Msg.GetHost(),
		Arrived:   req.Header().Get(protocol.HeaderHost),
	})
	if err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.StartStepResponse{Id: id}), nil
}

// stepAssignment persists an explicit provider selection as an inline role
// so a respawn uses the original instructions, model and effort.
func stepAssignment(req *v1.StartStepRequest) (agent, agents, schema string, assignErr error) {
	agent, schema = req.GetAgent(), req.GetSchema()
	h := req.GetHarness()
	if h == "" && req.Model == "" && req.Effort == "" {
		return agent, "", schema, nil
	}
	valid := solDaybreak(h, req.Model) || (roles.Bridged(h) && checkModel(req.Model) == nil)
	if !valid || agent != "" || checkModel(req.Effort) != nil {
		return "", "", "", errors.Join(connect.NewError(
			connect.CodeInvalidArgument,
			errors.New("choose a named agent, antigravity or muse, or codex with gpt-6-sol+daybreak"),
		))
	}
	agent = "vada-" + h
	var instructions string
	if schema == "" {
		instructions = fmt.Sprintf(
			"Return status %q when the assignment is complete, or a different status if blocked. Put your answer or explanation in result.",
			cmp.Or(req.DoneValue, stepDefaultDone),
		)
	}
	if !req.ReadOnly {
		instructions += fmt.Sprintf(
			" Commit the assigned changes in this worktree before reporting completion. Only change these owned paths: %q.",
			req.OwnedPaths,
		)
	}
	def, err := json.Marshal(
		map[string]roles.Inline{
			agent: {Prompt: instructions, Harness: h, Model: req.Model, Effort: req.Effort},
		},
	)
	if err != nil {
		return "", "", "", fmt.Errorf("encode provider assignment: %w", err)
	}
	agents = string(def)
	if schema == "" {
		schema = `{"type":"object","properties":{"status":{"type":"string"},"result":{"type":"string"}},"required":["status","result"],"additionalProperties":false}`
	}
	return agent, agents, schema, nil
}

func (s *stepService) StopStep(
	ctx context.Context,
	req *connect.Request[v1.StopStepRequest],
) (*connect.Response[v1.StopStepResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	if err := s.steps.Stop(ctx, req.Msg.GetId()); err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.StopStepResponse{}), nil
}

func (s *stepService) StepStatus(
	ctx context.Context,
	req *connect.Request[v1.StepStatusRequest],
) (*connect.Response[v1.StepStatusResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	row, err := s.steps.Status(ctx, req.Msg.GetId())
	if err != nil {
		return nil, stepCommandError(err)
	}
	step, err := stepMessage(row, s.steps.Held(row.ID))
	if err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.StepStatusResponse{Step: step}), nil
}

// ReadStepResult answers one part of a step's result: its outline, one field's value, or one element of an array field.
func (s *stepService) ReadStepResult(
	ctx context.Context,
	req *connect.Request[v1.ReadStepResultRequest],
) (*connect.Response[v1.ReadStepResultResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	row, err := s.steps.Status(ctx, req.Msg.GetId())
	if err != nil {
		return nil, stepCommandError(err)
	}
	msg := req.Msg
	resp, err := readStepResult(row.Result, msg.GetField(), msg.GetItem(), msg.GetOffset(), msg.GetLimit())
	if err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(resp), nil
}

// ReadStepCheck answers one check of a step's latest round, or of the round the request names: whether it passed and
// its detail.
func (s *stepService) ReadStepCheck(
	ctx context.Context,
	req *connect.Request[v1.ReadStepCheckRequest],
) (*connect.Response[v1.ReadStepCheckResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	row, err := s.steps.Status(ctx, req.Msg.GetId())
	if err != nil {
		return nil, stepCommandError(err)
	}
	resp, err := readStepCheck(row, req.Msg)
	if err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(resp), nil
}

// ListSteps returns running steps for the inbox or the steps started by the calling session.
func (s *stepService) ListSteps(
	ctx context.Context,
	req *connect.Request[v1.ListStepsRequest],
) (*connect.Response[v1.ListStepsResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	var listings []store.StepListing
	var err error
	if req.Msg.GetRunning() {
		listings, err = s.steps.RunningListings(ctx)
	} else {
		caller, ok := callerOf(req.Header())
		if !ok {
			return nil, stepCommandError(fmt.Errorf("%w: the call carries no caller headers", ErrNoCaller))
		}
		listings, err = s.steps.CallerListings(ctx, caller)
	}
	if err != nil {
		return nil, stepCommandError(err)
	}
	steps := make([]*v1.Step, 0, len(listings))
	for _, listing := range listings {
		step, stepErr := listingMessage(listing, s.steps.Held(listing.ID))
		if stepErr != nil {
			return nil, stepCommandError(stepErr)
		}
		steps = append(steps, step)
	}
	return connect.NewResponse(&v1.ListStepsResponse{Steps: steps}), nil
}

func (s *stepService) HoldStep(
	ctx context.Context,
	req *connect.Request[v1.HoldStepRequest],
) (*connect.Response[v1.HoldStepResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	if err := s.steps.Hold(ctx, req.Msg.GetId()); err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.HoldStepResponse{}), nil
}

func (s *stepService) NudgeStep(
	ctx context.Context,
	req *connect.Request[v1.NudgeStepRequest],
) (*connect.Response[v1.NudgeStepResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	if err := s.steps.Nudge(ctx, req.Msg.GetId(), req.Msg.GetText()); err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.NudgeStepResponse{}), nil
}

func (s *stepService) ResumeStep(
	ctx context.Context,
	req *connect.Request[v1.ResumeStepRequest],
) (*connect.Response[v1.ResumeStepResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	if err := s.steps.Resume(ctx, req.Msg.GetId()); err != nil {
		return nil, stepCommandError(err)
	}
	return connect.NewResponse(&v1.ResumeStepResponse{}), nil
}

// stepMessage returns the Step message of row, with held as its held flag: the message of its listing, with its result,
// its role, the bytes of its prompt and that prompt's largest sections.
func stepMessage(row store.StepRow, held bool) (*v1.Step, error) {
	step, err := listingMessage(row.Listing(), held)
	if err != nil {
		return nil, err
	}
	step.Result = row.Result
	step.Role = row.Role
	step.PromptBytes = row.PromptBytes
	step.PromptSections = promptSectionMessages(row.PromptSections)
	return step, nil
}

// promptSectionMessages returns the Step message of each prompt section, in the order the row holds them.
func promptSectionMessages(sections []store.PromptSection) []*v1.StepPromptSection {
	messages := make([]*v1.StepPromptSection, 0, len(sections))
	for _, section := range sections {
		messages = append(messages, &v1.StepPromptSection{Name: section.Name, Bytes: section.Bytes})
	}
	return messages
}

// listingMessage returns the Step message of row, a step's listing, with held as its held flag, its host and no result.
// Ended is zero while the step runs. A check round outside uint32 is an error, since the reply cannot carry it.
func listingMessage(row store.StepListing, held bool) (*v1.Step, error) {
	checks := make([]*v1.StepCheck, 0, len(row.Checks))
	for _, check := range row.Checks {
		if int64(check.Round) < 0 || int64(check.Round) > math.MaxUint32 {
			return nil, fmt.Errorf("step %s check round %d is outside uint32", row.ID, check.Round)
		}
		checks = append(checks, &v1.StepCheck{
			Round:  uint32(check.Round),
			Name:   check.Name,
			Ok:     check.OK,
			Detail: check.Detail,
		})
	}
	step := &v1.Step{
		Id:        row.ID,
		Agent:     row.Agent,
		Harness:   row.Harness,
		Model:     row.Model,
		Purpose:   row.Purpose,
		Held:      held,
		Workspace: row.Workspace,
		Revision:  row.Revision,
		ReadOnly:  row.ReadOnly,
		Worktree:  row.Worktree,
		End:       row.End,
		Status:    row.Status,
		Checks:    checks,
		Reason:    row.Reason,
		Started:   row.Started.Unix(),
		Limited:   row.LoopLimited,
		LimitKind: row.LoopLimitKind,
		Stage:     row.LoopStage,
		Caller:    row.Caller,
		Summary:   row.Summary,
		Host:      row.Host, PlacementReason: row.PlacementReason,
	}
	if !row.Ended.IsZero() {
		step.Ended = row.Ended.Unix()
	}
	if !row.LoopLimitResets.IsZero() {
		step.LimitResets = row.LoopLimitResets.Unix()
	}
	if !row.LoopStageFrom.IsZero() {
		step.StageStarted = row.LoopStageFrom.Unix()
	}
	return step, nil
}

// stepCommandError maps a StepCommands error to its Connect code. The error's text is the message.
func stepCommandError(err error) error {
	code := connect.CodeInternal
	switch {
	case errors.Is(err, store.ErrNoStep):
		code = connect.CodeNotFound
	case errors.Is(err, ErrStepNoTurn),
		errors.Is(err, ErrStepHeld),
		errors.Is(err, ErrStepNotRunning),
		errors.Is(err, ErrStepNotLimited),
		errors.Is(err, ErrDeliveryRefused),
		errors.Is(err, ErrNoCaller):
		code = connect.CodeFailedPrecondition
	case errors.Is(err, ErrEmptyPrompt),
		errors.Is(err, ErrBadDelivery),
		errors.Is(err, ErrBadSchema),
		errors.Is(err, ErrBadAgent),
		errors.Is(err, ErrBadDir),
		errors.Is(err, ErrBadOwned),
		errors.Is(err, ErrBadResultRead),
		errors.Is(err, ErrBadCheckRead),
		errors.Is(err, ErrNotGit),
		errors.Is(err, ErrMainWorktree),
		errors.Is(err, roles.ErrNoRole),
		errors.Is(err, roles.ErrBadHarness):
		code = connect.CodeInvalidArgument
	}
	return errors.Join(connect.NewError(code, err))
}

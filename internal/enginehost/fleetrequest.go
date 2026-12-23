package enginehost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetInputs is controller provenance for one occurrence. Supply fresh inputs
// to rebuild its Binding for revalidation. Neither a project runner name nor a
// stored launch wrapper is authority for the fleet runner or its policy.
type FleetInputs struct {
	Submitted                    *fleetv1.FleetDimensions
	Provenance                   *fleetv1.FleetProvenance
	Prior                        []*fleetv1.FleetFeedback
	Selection                    fleet.Selection
	RequestID                    string
	Origin                       *fleetv1.FleetMachine
	Runner, Capabilities, Policy *fleetv1.FleetComponent
}

func (in FleetInputs) key(kind fleetv1.FleetWorkKind, id string) *fleetv1.FleetWorkKey {
	return &fleetv1.FleetWorkKey{Repository: in.Selection.Repository, Kind: kind, WorkId: id}
}

func (in FleetInputs) binding(kind fleetv1.FleetWorkKind, id string, arrived time.Time, argv []string) fleet.Binding {
	return fleet.Binding{Submitted: in.Submitted, Provenance: in.Provenance, Prior: in.Prior,
		Selection: in.Selection, RequestID: in.RequestID, Arrived: arrived,
		Keys: []*fleetv1.FleetWorkKey{in.key(kind, id)}, Argv: argv, Origin: in.Origin,
		Runner: in.Runner, Capabilities: in.Capabilities, Policy: in.Policy}
}

// Gate takes a gate run ID, not the reusable definition name. Keep its existing
// resource floors; an unrepresentable GPU fraction must never be rounded.
func (in FleetInputs) Gate(id string, arrived time.Time, gate store.EpicGate) (fleet.Binding, error) {
	defined, err := checkEpicGates([]*v1.EpicGate{epicGateMessage(gate)})
	if err != nil || gate.Agent != "" {
		return fleet.Binding{}, errors.New("invalid fleet argv gate")
	}
	return in.gateBinding(id, arrived, gate.Argv, grants.Requirement(defined[0].Starting))
}

// gateBinding also accepts requirements already resolved at the gate's base.
func (in FleetInputs) gateBinding(
	id string,
	arrived time.Time,
	argv []string,
	start grants.Requirement,
) (fleet.Binding, error) {
	if start.GPU >= math.MaxInt64 || math.Trunc(start.GPU) != start.GPU {
		return fleet.Binding{}, errors.New("gate requires an unrepresentable GPU count")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, id, arrived, argv)
	if start.Cores != 0 {
		binding.Minimum.CPUCores = &start.Cores
	}
	if start.MemBytes != 0 {
		binding.Minimum.RAMBytes = &start.MemBytes
	}
	if start.GPU != 0 {
		count := int64(start.GPU)
		binding.Minimum.GPUCount = &count
	}
	if start.VRAMBytes != 0 {
		binding.Minimum.VRAMBytes = &start.VRAMBytes
	}
	return binding, nil
}

// Evidence binds a direct capture from the evidence run's stored specification.
func (in FleetInputs) Evidence(run store.EvidenceRun) (fleet.Binding, error) {
	if run.Revision != in.Selection.CodeCommit || run.Capture != "" || len(run.Spec.Capture) == 0 {
		return fleet.Binding{}, errors.New("missing direct capture or mismatched evidence revision")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, run.ID, run.Created, run.Spec.Capture)
	binding.Files = run.Spec.Artifacts
	return binding, nil
}

// Capture binds the persisted occurrence and the briefs the actual invocation answers.
func (in FleetInputs) Capture(row store.Capture, args CaptureArgs) (fleet.Binding, error) {
	sameInput := row.Repository == in.Selection.Repository && row.Commit == in.Selection.CodeCommit
	if !sameInput || args.Commit != row.Commit || !slices.Equal(row.Argv, args.Argv) ||
		!slices.Equal(row.Briefs, args.Briefs) || !slices.Equal(row.Files, args.Files) {
		return fleet.Binding{}, errors.New("capture occurrence and invocation disagree")
	}
	if args.Estimate != nil {
		if in.Submitted != nil && !proto.Equal(args.Estimate, in.Submitted) {
			return fleet.Binding{}, errors.New("capture estimates disagree")
		}
		in.Submitted = args.Estimate
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, row.ID, row.Created, row.Argv)
	binding.Files = row.Files
	for _, id := range row.Briefs {
		binding.Keys = append(binding.Keys, in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, id))
	}
	return binding, nil
}

// Reproduction records a new occurrence, never a replay under the original key.
func (in FleetInputs) Reproduction(check store.NodeCheck, original store.EvidenceRun) (fleet.Binding, error) {
	key := in.key(fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN, original.ID)
	return in.reproduction(check, original.Epic, key)
}

func (in FleetInputs) reproduction(
	check store.NodeCheck,
	epic string,
	key *fleetv1.FleetWorkKey,
) (fleet.Binding, error) {
	if check.Revision != in.Selection.CodeCommit || check.Epic != epic || key.GetWorkId() == "" {
		return fleet.Binding{}, errors.New("mismatched reproduction revision or epic")
	}
	binding := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION, check.ID, check.Created, check.Argv)
	binding.Reproduces = key
	return binding, nil
}

// Command uses the actual queued argv, never Run's environment prefix.
func (in FleetInputs) Command(row store.CommandRun) (fleet.Binding, error) {
	if row.ID <= 0 || row.Repository != in.Selection.Repository {
		return fleet.Binding{}, errors.New("invalid command occurrence or repository")
	}
	id := strconv.FormatInt(row.ID, 10)
	return in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND, id, row.Created, row.Argv), nil
}

// estimateLedger is optional for old ledger adapters. A supplied estimate needs a durable sink.
type estimateLedger interface {
	fleet.AttemptSink
	BeginSized(context.Context, fleet.AttemptKey, time.Time, *fleetv1.FleetProvenance) error
	SignalRequest(context.Context, string) (*fleetv1.FleetRequest, error)
	LastAttempt(context.Context, string) (fleet.AttemptKey, *fleetv1.FleetFeedback, error)
	PriorEstimates(context.Context, *fleetv1.FleetProvenance) ([]*fleetv1.FleetFeedback, error)
}

func signalIdentity(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q", parts)))
}

func signalSubmission(
	session, role, project, environment string,
	argv []string,
	at time.Time,
	estimate *fleetv1.FleetDimensions,
) *fleetv1.FleetRequest {
	return &fleetv1.FleetRequest{
		Arrived:   timestamppb.New(at),
		Submitted: proto.CloneOf(estimate),
		Provenance: &fleetv1.FleetProvenance{
			Session:     session,
			Role:        role,
			Project:     project,
			Environment: environment,
			Workload:    signalIdentity(argv...),
		},
	}
}

func sizeSubmission(ctx context.Context, ledger estimateLedger, request *fleetv1.FleetRequest) error {
	prior, err := ledger.PriorEstimates(ctx, request.Provenance)
	if err != nil {
		return fmt.Errorf("read comparable history: %w", err)
	}
	request.Prior = prior
	fleet.Size(request)
	return nil
}

func (c *CommandRuns) commandSignal(
	ctx context.Context,
	run store.CommandRun,
	estimate *fleetv1.FleetDimensions,
) (*fleetv1.FleetRequest, error) {
	scope, err := estimateScope(ctx, c.cfg.Store, store.EpicCaller{Session: run.Caller})
	if err != nil {
		return nil, fmt.Errorf("%w: unverified command requester: %w", ErrCommandRefused, err)
	}
	environment := signalIdentity(
		run.Host,
		run.Repository,
		run.Dir,
		signalIdentity(run.Run[:len(run.Run)-len(run.Argv)]...),
	)
	request := signalSubmission(run.Caller, scope.Role, scope.Project, environment, run.Argv, run.Created, estimate)
	return request, sizeSubmission(ctx, c.cfg.Store, request)
}

func (c *Captures) captureSignal(
	ctx context.Context,
	row store.Capture,
	estimate *fleetv1.FleetDimensions,
) (*fleetv1.FleetRequest, error) {
	ledger, ok := c.store.(estimateLedger)
	if !ok {
		return nil, fleet.ErrSignalsUnavailable
	}
	step, err := c.steps.Status(ctx, row.Step)
	if err != nil {
		return nil, fmt.Errorf("capture requester: %w", err)
	}
	project := row.Repository
	if step.Epic != row.Epic {
		project = "session:" + row.Step
	}
	request := signalSubmission(
		row.Step,
		row.Role,
		project,
		signalIdentity(row.Host, row.Runner, row.Commit),
		row.Argv,
		row.Created,
		estimate,
	)
	request.RequestId = captureEventPrefix + row.ID
	request.Keys = []*fleetv1.FleetWorkKey{
		{Repository: row.Repository, Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, WorkId: row.ID},
	}
	return request, sizeSubmission(ctx, ledger, request)
}

// gateSignals follows one occurrence, not a reusable grant. A detached holder leaves its attempt open.
type gateSignals struct {
	ledger  estimateLedger
	request *fleetv1.FleetRequest
	key     fleet.AttemptKey
	closed  bool
}

func signalID(req grants.Request, run gateRun) string {
	switch req.Kind {
	case grants.KindCommand:
		return req.Ref
	case grants.KindCapture:
		return captureEventPrefix + req.Ref
	case grants.KindNodeCheck:
		return "check:" + req.Ref
	case grants.KindStepGate:
		return fmt.Sprintf("step:%s:%d", req.Ref, run.Run.Round)
	default:
		return ""
	}
}

func (c *gateCourse) withoutSignals() error {
	if c.req.Submitted != nil {
		return fleet.ErrSignalsUnavailable
	}
	return nil
}

func (c *gateCourse) prepareSignals(ctx context.Context, readopt string) error {
	ledger, ok := c.run.Ledger.ledger.(estimateLedger)
	id := signalID(c.req, c.run)
	if !ok || id == "" || c.req.Ref == "" {
		return c.withoutSignals()
	}
	request, err := ledger.SignalRequest(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("load submission: %w", err)
	}
	if errors.Is(err, sql.ErrNoRows) {
		// A pre-upgrade holder has no recorded submission. Never invent one at readoption.
		if readopt != "" || c.req.Kind == grants.KindCommand {
			return c.withoutSignals()
		}
		request, err = c.defaultSubmission(ctx, ledger, id)
		if err != nil {
			return err
		}
	}
	if c.req.Submitted != nil && !proto.Equal(c.req.Submitted, request.Submitted) {
		return errors.New("estimate differs from stored submission")
	}
	c.req.SignalID = request.RequestId
	c.req.Submitted, c.req.Provenance, c.req.Prior = request.Submitted, request.Provenance, request.Prior
	return c.restoreAttempt(ctx, ledger, request, readopt)
}

func (c *gateCourse) restoreAttempt(
	ctx context.Context,
	ledger estimateLedger,
	request *fleetv1.FleetRequest,
	readopt string,
) error {
	key, pair, err := ledger.LastAttempt(ctx, request.RequestId)
	if err != nil {
		return fmt.Errorf("load attempt: %w", err)
	}
	c.run.signals = &gateSignals{ledger: ledger, request: request, key: key, closed: pair != nil}
	if readopt != "" && key.AttemptID != "" && readopt != key.GrantID {
		return errors.New("grant differs from recorded attempt")
	}
	return nil
}

func (c *gateCourse) defaultSubmission(
	ctx context.Context,
	ledger estimateLedger,
	id string,
) (*fleetv1.FleetRequest, error) {
	req := c.req
	// A step runs in a disposable worktree. Key its estimates by the
	// same project as gateLedger, retaining the workspace for execution.
	project := req.Repository
	if project == "" || req.Kind == grants.KindStepGate && req.Project != "" {
		project = req.Project
	}
	if project == "" {
		project = "session:" + id
	}
	session := c.run.Run.Step
	role := string(req.Kind)
	kind := fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE
	if req.Kind == grants.KindCapture {
		kind = fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN
		role = "evidence"
	}
	if req.Kind == grants.KindNodeCheck && c.run.Gate == "" {
		kind = fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION
	}
	request := signalSubmission(
		session,
		role,
		project,
		signalIdentity(req.Host, c.run.Run.Revision, fmt.Sprint(req.Routes)),
		req.Command,
		c.run.Ledger.clock(),
		req.Submitted,
	)
	c.describeRecipe(request)
	request.RequestId = id
	request.Keys = []*fleetv1.FleetWorkKey{{Repository: project, Kind: kind, WorkId: id}}
	request.Minimum = startingDimensions(req.Starting)
	if err := sizeSubmission(ctx, ledger, request); err != nil {
		return nil, err
	}
	if err := ledger.Submit(ctx, request); err != nil {
		return nil, fmt.Errorf("record gate request: %w", err)
	}
	return request, nil
}

// describeRecipe groups cost samples across candidates under the same reviewed
// reporter. Only the exchange directory is ephemeral. Never change the launch,
// request ID, proof manifest or evidence equivalence key.
func (c *gateCourse) describeRecipe(request *fleetv1.FleetRequest) {
	check := c.run.work.proof
	if check == nil || check.spec.exchange == nil || check.exchangeDir == "" {
		return
	}
	prefix := recipePrefix(check.exchangeDir)
	argv := c.req.Command
	if len(argv) <= len(prefix) || !slices.Equal(argv[:len(prefix)], prefix) {
		return
	}
	exchange := check.spec.exchange
	pin := exchange.req.Pin
	p := request.Provenance
	p.Workload = "recipe/" + exchange.recipe.ID + "/" + signalIdentity(argv[len(prefix):]...)
	p.Environment = signalIdentity(c.req.Host, pin.Base, exchange.req.DeclarationSHA256, fmt.Sprint(c.req.Routes))
}

func startingDimensions(start grants.Requirement) *fleetv1.FleetDimensions {
	dimensions := new(fleetv1.FleetDimensions)
	if start.Cores > 0 {
		dimensions.CpuCores = &start.Cores
	}
	if start.MemBytes > 0 {
		dimensions.RamBytes = &start.MemBytes
	}
	if start.VRAMBytes > 0 {
		dimensions.VramBytes = &start.VRAMBytes
	}
	if start.GPU > 0 && start.GPU < math.MaxInt64 && math.Trunc(start.GPU) == start.GPU {
		dimensions.GpuCount = proto.Int64(int64(start.GPU))
	}
	return dimensions
}

func (s *gateSignals) begin(ctx context.Context, held grants.Grant, at time.Time) error {
	if s == nil {
		return nil
	}
	if !s.closed && s.key.AttemptID != "" {
		return errors.New("previous attempt still open")
	}
	ordinal := s.key.Ordinal + 1
	id := s.request.RequestId
	key := fleet.AttemptKey{
		RequestID: id,
		GrantID:   held.ID,
		Ordinal:   ordinal,
		AttemptID: fmt.Sprintf("%s/%d", id, ordinal),
	}
	if err := s.ledger.BeginSized(ctx, key, at, held.Provenance); err != nil {
		return fmt.Errorf("begin attempt: %w", err)
	}
	if held.Provenance != nil {
		s.request.Provenance = held.Provenance
	}
	s.key, s.closed = key, false
	return nil
}

func (s *gateSignals) finish(
	ctx context.Context,
	readings *fleetv1.FleetReadings,
	outcome fleetv1.FleetOutcome,
	at time.Time,
) error {
	if s == nil || s.closed || s.key.AttemptID == "" {
		return nil
	}
	result := &fleetv1.FleetResult{AttemptId: s.key.AttemptID, Outcome: outcome}
	pair, err := (fleet.Comparisons{}).Compare(
		fleet.Comparison{Key: s.key, Request: s.request, Readings: readings, Result: result},
	)
	if err != nil {
		return fmt.Errorf("compare execution: %w", err)
	}
	pair.Completed = timestamppb.New(at)
	if err = s.ledger.Complete(context.WithoutCancel(ctx), s.key, pair); err != nil {
		return fmt.Errorf("record attempt: %w", err)
	}
	s.closed = true
	return nil
}

// finishAbandoned closes an open attempt when recovery ends an occurrence
// before it reaches the gate (for instance, its workspace is gone). A queued
// request, a pre-upgrade holder and a recorded outcome are left alone.
func finishAbandoned(ctx context.Context, source any, id string, at time.Time, cancelled bool) error {
	ledger, ok := source.(estimateLedger)
	if !ok {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	key, pair, err := ledger.LastAttempt(ctx, id)
	if err != nil {
		return fmt.Errorf("find abandoned attempt: %w", err)
	}
	if key.AttemptID == "" || pair != nil {
		return nil
	}
	request, err := ledger.SignalRequest(ctx, id)
	if err != nil {
		return fmt.Errorf("load abandoned submission: %w", err)
	}
	outcome := fleetv1.FleetOutcome_FLEET_OUTCOME_LOST
	if cancelled {
		outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_CANCELLED
	}
	signals := gateSignals{ledger: ledger, request: request, key: key}
	return signals.finish(ctx, nil, outcome, at)
}

const estimateAdvice = "\nWeigh measured costs of comparable prior runs against the submitted estimate, current contention and uncertainty. Missing readings are unknown, not free capacity; an estimate cannot waive a hard requirement.\n"

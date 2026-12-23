package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// Task proof boundaries. The initial observation never satisfies the isolated
// witness. Both witness and candidate are keyed by the solution revision.
const (
	TaskBaseline  = proof.TaskBaseline
	TaskGate      = "task-gate"
	TaskWitness   = proof.TaskWitness
	TaskCandidate = proof.TaskCandidate
)

// TaskProofRequest identifies the lifecycle inputs to the trusted stage driver.
// Run and Baseline are existing gatherer links, never verdicts.
type TaskProofRequest struct {
	// IdentifyAfter gives a planner-requested interpretation its own step.
	// It is not an input to the measurement or its proof activation.
	IdentifyAfter string `json:"-"`

	Change      string        `json:"change"`
	Task        string        `json:"task"`
	Base        string        `json:"base"`
	Candidate   string        `json:"candidate"`
	Stage       string        `json:"stage"`
	Gate        string        `json:"gate"`
	GateDigest  string        `json:"gateDigest"`
	Step        string        `json:"step"`
	Run         string        `json:"run"`
	Witness     string        `json:"witness"`
	Baseline    string        `json:"baseline"`
	Requirement string        `json:"requirement"`
	Amender     string        `json:"amender"`
	Version     int64         `json:"version"`
	Try         int64         `json:"try"`
	Generation  int64         `json:"generation"`
	Rerun       int64         `json:"rerun"`
	Round       int64         `json:"round"`
	Amendment   int64         `json:"amendment"`
	Slot        *uint32       `json:"slot"`
	Item        evidence.Item `json:"item"`
}

// TaskProofResolver reads the retained policy and live authority. An explicit Unbound plan
// covers a command with no task assessments in the policy or an unrelated explicit gate. An activated evidence slot
// needs a plan even when the selection finds no applicable regression work.
// PrepareStage drives the reviewed inventory including witness assessment.
type TaskProofResolver interface {
	ResolveTaskProof(context.Context, TaskProofRequest) (*TaskProofPlan, error)
}

// TaskProofPlan supplies the trusted portion of the receiver and the complete
// due inventory. Lifecycle fields are set by the caller.
type TaskProofPlan struct {
	// CheckControls refuses missing companion evidence before starting the final pair.
	CheckControls func(context.Context) error
	Exclusive     bool // The declaration requires independent samples or has overrides.
	Unbound       bool
	Spec          proof.ActivationSpec
	Authority     proof.RunAuthority
	Binding       proof.StageBinding
	Obligations   []string
	Links         []string
}

// TaskPlan resolves a policy before a gate is installed or evidence is credited.
func (s ProofStages) TaskPlan(ctx context.Context, req TaskProofRequest) (*TaskProofPlan, error) {
	if req.Item.AfterRelease && req.Amendment != 0 {
		return &TaskProofPlan{Unbound: true}, nil
	}
	switch driver := s.StageService.(type) {
	case nil, proof.UnavailableStages:
		return &TaskProofPlan{Unbound: true}, nil
	case TaskProofResolver:
		plan, err := driver.ResolveTaskProof(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", req.Stage, err)
		}
		if plan == nil {
			return nil, proof.ErrUnavailable
		}
		if !plan.Unbound && !req.Item.AfterRelease &&
			(plan.Binding.Stage != req.Stage || plan.Binding.Gate != req.Gate || plan.Binding.Scope.AfterRelease || len(plan.Obligations) == 0) {
			return nil, fmt.Errorf("%s binding: %w", req.Stage, proof.ErrInvalid)
		}
		return plan, nil
	default:
		return nil, proof.ErrUnavailable
	}
}

func (req TaskProofRequest) activation(spec proof.ActivationSpec) (proof.ActivationSpec, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return spec, fmt.Errorf("encode task proof: %w", err)
	}
	spec.InputDigest = fmt.Sprintf("%x", sha256.Sum256(append(data, spec.InputDigest...)))
	spec.Change, spec.ExecutionBase, spec.Candidate = req.Change, req.Base, req.Candidate
	spec.Task, spec.TaskVersion, spec.Try, spec.Slot = req.Task, req.Version, req.Try, req.Slot
	spec.Attempt, spec.Generation, spec.Round = req.Rerun, req.Generation, req.Round
	if req.Task != "" && req.Stage != TaskGate {
		item, encodeErr := json.Marshal(req.Item)
		if encodeErr != nil {
			return spec, fmt.Errorf("encode task evidence: %w", encodeErr)
		}
		spec.TaskStage, spec.Requirement, spec.EvidenceRun = req.Stage, req.Requirement, req.Run
		spec.EvidenceDigest = fmt.Sprintf("%x", sha256.Sum256(item))
	}
	switch req.Stage {
	case TaskGate:
		spec.WriterStep, spec.Provisional = req.Step, true
	case TaskWitness:
		spec.Candidate, spec.Solution = req.Base, req.Candidate
	case TaskCandidate:
		spec.Witness = req.Witness
	}
	if req.Amendment != 0 {
		spec.Node = fmt.Sprintf("amendment/%s/A%d", req.Requirement, req.Amendment)
	}
	return spec, nil
}

// ErrBaselineRefused identifies a completed applicability refusal that still
// lacks a verdict for this exact baseline after all deliveries have settled.
const ErrBaselineRefused proof.ProtocolError = "baseline proof refused"

type baselineRefusalError struct {
	key                        proof.StageKey
	obligation, result, reason string
}

func (r *baselineRefusalError) Error() string {
	return fmt.Sprintf("%s application %s: %s", r.obligation, r.result, r.reason)
}

// Delivery joins errors from independent runs and receivers. A transport or
// authority failure must never become a planner decision about a refusal.
func collectBaselineRefusals(err error, key proof.StageKey, out *[]*baselineRefusalError) bool {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		children := joined.Unwrap()
		for _, child := range children {
			if !collectBaselineRefusals(child, key, out) {
				return false
			}
		}
		return len(children) > 0
	}
	gap, ok := errors.AsType[*baselineRefusalError](err)
	if !ok || key.Stage != TaskBaseline || gap.key != key {
		return false
	}
	*out = append(*out, gap)
	return true
}

// A sibling or replacement can supply a verdict after the first refusal.
func unresolvedBaseline(
	refusals []*baselineRefusalError,
	due []string,
	rows []proof.StageProgress,
) *baselineRefusalError {
	for _, gap := range refusals {
		if slices.Contains(due, gap.obligation) && !slices.ContainsFunc(rows, func(row proof.StageProgress) bool {
			return row.Key == gap.key && row.Obligation == gap.obligation && row.Resolved()
		}) {
			return gap
		}
	}
	return nil
}

// RequireTaskProof re-enters the same durable stage after a restart. Only
// exact receiver progress counts. Missing work cannot be inferred from exit 0.
func (s ProofStages) RequireTaskProof(ctx context.Context, req TaskProofRequest, plan *TaskProofPlan) (string, error) {
	if plan == nil || plan.Unbound || req.Item.AfterRelease || s.StageService == nil {
		return "", proof.ErrUnavailable
	}
	if plan.needsLinks(req) {
		return s.requireLinked(ctx, req, plan.Links)
	}
	spec, err := req.activation(plan.Spec)
	if err != nil {
		return "", err
	}
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		return "", fmt.Errorf("freeze %s: %w", req.Stage, err)
	}
	key, err := s.PrepareStage(ctx, plan.Authority, spec, plan.Binding)
	var refusals []*baselineRefusalError
	if err != nil && !collectBaselineRefusals(err, key, &refusals) {
		return "", fmt.Errorf("prepare %s: %w", req.Stage, err)
	}
	if key != (proof.StageKey{Activation: activation, Gate: req.Gate, Stage: req.Stage}) {
		return "", proof.ErrStale
	}
	rows, err := s.InspectDelivery(ctx, plan.Authority, activation)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", req.Stage, err)
	}
	if checkErr := req.checkDelivery(ctx, key, plan, rows, refusals); checkErr != nil {
		return key.Key(), checkErr
	}
	if req.Stage == TaskWitness {
		return proof.WitnessIdentity(key, rows), nil
	}
	return key.Key(), nil
}

func (req TaskProofRequest) checkDelivery(
	ctx context.Context,
	key proof.StageKey,
	plan *TaskProofPlan,
	rows []proof.StageProgress,
	refusals []*baselineRefusalError,
) error {
	due := plan.Obligations
	err := req.check(key, due, rows)
	if err != nil && req.Stage == TaskGate && !errors.Is(err, proof.ErrStale) {
		if detail := req.gateDiagnostics(ctx, plan.Authority, key, due, rows); detail != "" {
			return fmt.Errorf("%w%s", err, detail)
		}
	}
	if errors.Is(err, proof.ErrUnavailable) || errors.Is(err, proof.ErrMissingProgress) {
		if gap := unresolvedBaseline(refusals, due, rows); gap != nil {
			return fmt.Errorf("%w: %w", ErrBaselineRefused, gap)
		}
	}
	return err
}

func outstandingTaskProof(progress proof.StageProgress) error {
	if progress.Key.Stage == TaskBaseline {
		gap := &baselineRefusalError{
			key:        progress.Key,
			obligation: progress.Obligation,
			result:     progress.ApplicationID,
			reason:     progress.Explanation,
		}
		return fmt.Errorf("%w: %w", ErrBaselineRefused, gap)
	}
	return fmt.Errorf(
		"%s %s application %s: %s: %w",
		progress.Key.Stage,
		progress.Obligation,
		progress.ApplicationID,
		progress.Explanation,
		proof.ErrOutstanding,
	)
}

func (req TaskProofRequest) check(key proof.StageKey, due []string, rows []proof.StageProgress) error {
	seen := make(map[string]bool)
	for _, progress := range rows {
		if progress.Key != key {
			continue
		}
		if progress.Disposition == proof.Outstanding && slices.Contains(due, progress.Obligation) {
			return outstandingTaskProof(progress)
		}
		if seen[progress.Obligation] || !progress.Resolved() {
			return fmt.Errorf(
				"%s %s %s: %s: %w",
				req.Stage,
				progress.Obligation,
				progress.Disposition,
				progress.Explanation,
				proof.ErrUnavailable,
			)
		}
		seen[progress.Obligation] = true
		if progress.Disposition == proof.Inapplicable {
			if req.Stage != TaskGate {
				return fmt.Errorf("%s requires witness credit: %s", progress.Obligation, progress.Explanation)
			}
			continue
		}
		if err := req.verdict(progress); err != nil {
			return err
		}
	}
	var missing []string
	for _, id := range due {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s missing %s: %w", req.Stage, strings.Join(missing, ", "), proof.ErrMissingProgress)
	}
	return nil
}

func (req TaskProofRequest) matchConsumer(receiver *v1.ProofRecord_Consumer) error {
	if receiver.GetScope().GetChange() != req.Change ||
		receiver.GetTask() != req.Task || receiver.GetTaskVersion() != req.Version || receiver.GetTaskTry() != req.Try ||
		(req.Slot != nil && (receiver.Slot == nil || *receiver.Slot != *req.Slot)) {
		return proof.ErrStale
	}
	return req.matchPhase(receiver)
}

func (req TaskProofRequest) matchPhase(receiver *v1.ProofRecord_Consumer) error {
	candidate := req.Candidate
	if req.Stage == TaskWitness {
		candidate = req.Base
	}
	if req.Stage == TaskCandidate && receiver.GetPhase() != evidence.PhaseGreen {
		return proof.ErrStale
	}
	if (req.Stage == TaskBaseline || req.Stage == TaskWitness) && receiver.GetPhase() != evidence.PhaseRed {
		return proof.ErrStale
	}
	if receiver.GetScope().GetCandidate() != candidate {
		return proof.ErrStale
	}
	if req.Requirement != "" && receiver.GetRequirement() != req.Requirement {
		return proof.ErrStale
	}
	return nil
}

func (req TaskProofRequest) verdict(progress proof.StageProgress) error {
	receiver := progress.Verdicts.GetReceiver()
	if receiver.GetObligation() != progress.Obligation {
		return proof.ErrStale
	}
	if err := req.matchConsumer(receiver); err != nil {
		return err
	}
	execution, assertion := progress.Verdicts.Execution, progress.Verdicts.Assertion
	ok := execution.Outcome == v1.ProofRecord_OUTCOME_SUCCEEDED
	// A discriminating defect fails in isolation. Direct evidence and
	// independent preservation controls can execute successfully there.
	if req.Stage == TaskBaseline {
		// The initial run records what was observed even if the assertion already held.
		return nil
	}
	if req.Stage == TaskWitness {
		ok = ok || execution.Outcome == v1.ProofRecord_OUTCOME_FAILED
	}
	linked := matchingVerdictEvidence(execution, assertion)
	doubt := reviewDoubts(execution, assertion)
	if linked && ok && assertion.Outcome == v1.ProofRecord_OUTCOME_SUCCEEDED && doubt == "" {
		return nil
	}
	detail := fmt.Sprintf("%s %s execution %s (%s), assertion %s (%s), verdict %s%s", req.Stage, progress.Obligation,
		execution.Outcome, execution.Reason, assertion.Outcome, assertion.Reason, progress.VerdictID, doubt)
	if !linked {
		return fmt.Errorf("%w: missing or inconsistent evidence citations: %s", ErrTaskEvidenceGap, detail)
	}
	if req.Stage == TaskGate || !ok && execution.Outcome == v1.ProofRecord_OUTCOME_FAILED ||
		assertion.Outcome == v1.ProofRecord_OUTCOME_FAILED {
		return errors.New(detail)
	}
	return fmt.Errorf("%w: %s", ErrTaskEvidenceGap, detail)
}

func matchingVerdictEvidence(execution, assertion *v1.ProofRecord_Verdict) bool {
	return len(execution.ObservationIds) != 0 && len(execution.ExpectationIds) != 0 &&
		slices.Equal(execution.ObservationIds, assertion.ObservationIds) &&
		slices.Equal(execution.ExpectationIds, assertion.ExpectationIds)
}

// ErrMissingDelta means another measurement of this control cannot prove the change.
const ErrMissingDelta proof.ProtocolError = "missing independent evidence of the change"

// ErrTaskEvidenceGap marks a settled review that could not establish the
// assertion. It earns no credit and does not establish an implementation failure.
const ErrTaskEvidenceGap proof.ProtocolError = "inconclusive task evidence"

// TaskAssessmentError identifies a rejected verifier return before a decision
// was filed. The application and observation are still available for review.
type TaskAssessmentError struct {
	Stage        string   `json:"stage"`
	Request      string   `json:"request"`
	Issue        string   `json:"issue"`
	Observations []string `json:"observations"`
}

func (e *TaskAssessmentError) Error() string {
	return fmt.Sprintf("%s review %s of %s: %s", e.Stage, e.Request, strings.Join(e.Observations, ", "), e.Issue)
}

type taskAssessmentKey struct{}

// WithTaskAssessment carries a rejected proposal to its verifier on planner
// release. It grants no authority and does not change the activation.
func WithTaskAssessment(ctx context.Context, issue *TaskAssessmentError) context.Context {
	return context.WithValue(ctx, taskAssessmentKey{}, issue)
}

func (e *TaskAssessmentError) matches(stage string, request *proof.Record) bool {
	return e != nil && e.Stage == stage && e.Request == request.Id &&
		slices.Equal(e.Observations, request.GetRequest().GetReview().GetObservationIds())
}

// WitnessPreparationError preserves the cause when the pre-fix assessment
// could not even be prepared. No verdict exists against the solution.
type WitnessPreparationError struct{ Cause error }

func (e *WitnessPreparationError) Error() string { return "prepare witness: " + e.Cause.Error() }
func (e *WitnessPreparationError) Unwrap() error { return e.Cause }

// RequireSolution requires a discriminating pre-fix assessment for this
// candidate before it may receive credit. The observation at task start
// remains available to the driver as a link only.
func (s ProofStages) RequireSolution(ctx context.Context, req TaskProofRequest, plan *TaskProofPlan) error {
	if plan == nil {
		return proof.ErrUnavailable
	}
	if plan.needsLinks(req) {
		for _, id := range plan.Links {
			if id == "" {
				return proof.ErrInvalid
			}
			linked := req
			linked.Requirement = id
			sub, err := s.TaskPlan(ctx, linked)
			if err != nil {
				return err
			}
			if err = s.RequireSolution(ctx, linked, sub); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
		}
		return nil
	}
	witness := req
	witness.Stage = TaskWitness
	before, err := s.TaskPlan(ctx, witness)
	if err != nil {
		return &WitnessPreparationError{Cause: err}
	}
	if before.CheckControls != nil {
		if checkErr := before.CheckControls(ctx); checkErr != nil {
			return checkErr
		}
	}
	req.Witness, err = s.RequireTaskProof(ctx, witness, before)
	if err != nil {
		return fmt.Errorf("pre-fix witness: %w", err)
	}
	candidate := *plan
	candidate.Spec.Claim, candidate.Spec.ClaimBasis = before.Spec.Claim, before.Spec.ClaimBasis
	_, err = s.RequireTaskProof(ctx, req, &candidate)
	return err
}

// WitnessInputs returns the frozen request before assertion identification.
func (req TaskProofRequest) WitnessInputs(spec proof.ActivationSpec) (proof.ActivationSpec, error) {
	if req.Stage != TaskWitness {
		return spec, proof.ErrInvalid
	}
	return req.activation(spec)
}

func (s ProofStages) requireLinked(ctx context.Context, req TaskProofRequest, links []string) (string, error) {
	var keys []string
	for _, link := range links {
		if link == "" {
			return "", proof.ErrInvalid
		}
		linked := req
		linked.Requirement = link
		sub, err := s.TaskPlan(ctx, linked)
		if err != nil {
			return "", err
		}
		key, err := s.RequireTaskProof(ctx, linked, sub)
		if err != nil {
			return "", fmt.Errorf("%s: %w", link, err)
		}
		keys = append(keys, key)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q", keys)))), nil
}

func (plan *TaskProofPlan) needsLinks(req TaskProofRequest) bool {
	return req.Requirement == "" && len(plan.Links) > 0
}

// The verifier may attach the same doubt to both outcomes. Report it once.
func reviewDoubts(execution, assertion *v1.ProofRecord_Verdict) string {
	doubts := slices.Clone(execution.Uncertainties)
	for _, doubt := range assertion.Uncertainties {
		if !slices.Contains(doubts, doubt) {
			doubts = append(doubts, doubt)
		}
	}
	if len(doubts) == 0 {
		return ""
	}
	return " unresolved: " + strings.Join(doubts, "; ")
}

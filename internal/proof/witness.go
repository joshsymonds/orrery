package proof

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/compose"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/testfacts"
)

const (
	taskWitnessPath  = "task"
	taskWitnessStage = "task-witness"
	passed           = v1.ProofRecord_OUTCOME_SUCCEEDED
	failed           = v1.ProofRecord_OUTCOME_FAILED
	missing          = v1.ProofRecord_OUTCOME_MISSING
	contradictory    = v1.ProofRecord_OUTCOME_CONTRADICTORY
	redPhase         = "red"
	greenPhase       = "green"
)

// WitnessRun joins a recorded attempt to authenticated output and its current
// expectation. Complete and Current come from the collector, never the model.
type WitnessRun struct {
	CommandExit *int32
	RecordedObservation
	Expectation       *Record
	Previous          *Record
	Output            *v1.ProofRecord_Output
	Report            []byte
	Complete, Current bool
}

// WitnessSlot is supplied from the authorized plan, independently of discovery.
// Expected is the exact named target in the pinned assertion.
type WitnessSlot struct {
	Claim               *ClaimExpectation
	Receiver            *v1.ProofRecord_Consumer
	Basis               Basis
	Expected            string
	Inventory           compose.OverlayInventory
	Baseline, Candidate WitnessRun
}

// WitnessBatch reviews a complete set of authorized slots at one store fence.
type WitnessBatch struct {
	Context *RoleContext
	Write   Append
	Slots   []WitnessSlot
	Judge   WitnessReviewer
	Store   Appender
}

// Assessment grants credit only after the store accepts the complete batch.
type Assessment struct {
	Receipt              Receipt
	BaselineReady, Green bool
	Results, Recovery    []*Record
}

const guidance = `Owner (2026-12-11): "Intelligence over deterministic decision making, with my priorities explicitly provided."
Judge the exact named assertion independently of execution. Inspect the diff for solution code or weakened assertions.
Check report provenance, relevance, contradictions and whether the same defect is demonstrated then fixed.
A control requires separate proof of the delta. Absence proves only explicit absence.
Explain any resolution against prior evidence. Request further observation or authorized repair as needed.
Planned proof changes go to the Director or Orchestrator. Older work retains its amendment authority.`

// ReviewTask stages task proof judgments at the applied version and try.
func (b WitnessBatch) ReviewTask(ctx context.Context) (Assessment, error) {
	return b.review(ctx, taskWitnessPath)
}

// ReviewAmendment stages judgments without changing amendment authority.
func (b WitnessBatch) ReviewAmendment(ctx context.Context) (Assessment, error) {
	return b.review(ctx, "amendment")
}

// ReviewIntegration stages independent judgments for batch members.
func (b WitnessBatch) ReviewIntegration(ctx context.Context) (Assessment, error) {
	return b.review(ctx, "integration")
}

type reviewSession struct{ WitnessBatch }

func (b WitnessBatch) review(ctx context.Context, path string) (Assessment, error) {
	session := reviewSession{b}
	if !b.ready() {
		return Assessment{}, ErrInvalid
	}
	return session.run(ctx, path)
}

func (b WitnessBatch) ready() bool {
	if b.Store == nil || b.Judge == nil || len(b.Slots) == 0 || b.Write.Actor == "" || b.Write.WriteID == "" ||
		len(b.Write.Records) != 0 {
		return false
	}
	return true
}

func (b *reviewSession) run(ctx context.Context, path string) (Assessment, error) {
	b.Write.Version = Version
	var assessment Assessment
	for i := range b.Slots {
		slot := &b.Slots[i]
		if err := slot.validate(b.Write.Scope, path); err != nil {
			return Assessment{}, err
		}
		if err := b.assess(ctx, path, slot, &slot.Baseline, nil, &assessment); err != nil {
			return Assessment{}, err
		}
	}
	boundary := len(b.Write.Records)
	assessment.BaselineReady = allProven(assessment.Results) && b.controlsCovered()
	if assessment.BaselineReady {
		for i := range b.Slots {
			slot := &b.Slots[i]
			if slot.Candidate.Observation == nil {
				continue
			}
			if err := b.assess(ctx, path, slot, &slot.Candidate, assessment.Results[i], &assessment); err != nil {
				return Assessment{}, err
			}
		}
		assessment.Green = len(assessment.Results) == 2*len(b.Slots) && allProven(assessment.Results)
	}
	receipt, err := b.persist(ctx, boundary)
	if err != nil {
		return Assessment{}, fmt.Errorf("file witness reviews: %w", err)
	}
	assessment.Receipt = receipt
	return assessment, nil
}

// Allocate record IDs across the whole review before separating physical writes.
func (b *reviewSession) persist(ctx context.Context, boundary int) (Receipt, error) {
	red := b.Write
	red.Scope = b.Slots[0].Receiver.Scope
	split := !proto.Equal(red.Scope, b.Write.Scope)
	for i, record := range b.Write.Records {
		scope := red.Scope
		if i >= boundary {
			scope = b.Write.Scope
		}
		if !proto.Equal(record.Scope, scope) {
			return Receipt{}, ErrStale
		}
		if _, err := Encode(record); err != nil {
			return Receipt{}, fmt.Errorf("validate witness: %w", err)
		}
	}
	if !split {
		return b.submit(ctx, b.Write)
	}
	red.WriteID += "/red"
	red.Records = red.Records[:boundary:boundary]
	receipt, err := b.submit(ctx, red)
	if err != nil || boundary == len(b.Write.Records) {
		return receipt, err
	}
	green := b.Write
	green.WriteID += "/green"
	green.Previous = receipt.Sequence
	green.Records = green.Records[boundary:]
	return b.submit(ctx, green)
}

func (b *reviewSession) submit(ctx context.Context, write Append) (Receipt, error) {
	receipt, err := b.Store.AppendProofs(ctx, write)
	if err != nil {
		return Receipt{}, fmt.Errorf("append %s: %w", write.WriteID, err)
	}
	return receipt, nil
}

func allProven(results []*Record) bool {
	return !slices.ContainsFunc(results, func(run *Record) bool { return run.State != passed })
}

func (slot *WitnessSlot) validate(scope *v1.ProofRecord_Scope, path string) error {
	consumer := slot.Receiver
	red := scope
	if consumer.GetTask() != "" && scope != nil {
		red = proto.CloneOf(scope)
		red.Candidate = slot.Inventory.Base
	}
	if !proto.Equal(consumer.GetScope(), red) || consumer.GetPhase() != redPhase || consumer.Slot == nil ||
		consumer.Obligation == "" ||
		consumer.Expectation == "" ||
		!slot.claimAuthority(path, consumer) {
		return ErrInvalid
	}
	if (path == taskWitnessPath || consumer.Task != "") &&
		(consumer.Task == "" || consumer.TaskVersion <= 0 || consumer.TaskTry <= 0) {
		return ErrStale
	}
	return slot.validateBasis(scope)
}

func (slot *WitnessSlot) validateBasis(scope *v1.ProofRecord_Scope) error {
	if !slot.current(scope) {
		return ErrStale
	}
	if !slot.Basis.known() {
		return ErrInvalid
	}
	if slot.Claim != nil {
		return slot.validateClaim()
	}
	if !hasValue(slot.Baseline.Expectation.GetExpectation().GetAssertion(), slot.Expected) {
		return ErrInvalid
	}
	return nil
}

func (slot *WitnessSlot) current(scope *v1.ProofRecord_Scope) bool {
	inv := &slot.Inventory
	if inv.Base == "" || inv.Candidate == "" || (slot.Receiver.Task == "" && inv.Base != scope.GetBase()) ||
		inv.Candidate != scope.GetCandidate() ||
		inv.Tree == "" ||
		inv.CandidateTree == "" ||
		inv.BaseTree == "" {
		return false
	}
	return true
}

func hasValue(text, value string) bool {
	name, data, ok := strings.Cut(value, "=")
	return ok && name != "" && data != "" && slices.Contains(strings.Fields(text), value)
}

// RecordOverlay projects an inspection into the corresponding physical manifest.
func RecordOverlay(manifest *v1.ProofRecord_Manifest, inv *compose.OverlayInventory) {
	manifest.Tree = inv.Tree
	manifest.RequestedOverlays = nil
	manifest.ActualOverlays = nil
	sources := make(map[string]compose.TreeEntry, len(inv.Entries))
	for _, entry := range inv.Entries {
		sources[entry.Path] = entry.Candidate
	}
	for _, path := range inv.Requested {
		candidate := sources[path]
		manifest.RequestedOverlays = append(
			manifest.RequestedOverlays,
			&v1.ProofRecord_Overlay{Path: path, Sha256: candidate.SHA256, Mode: candidate.Mode},
		)
	}
	for _, entry := range inv.Entries {
		manifest.ActualOverlays = append(
			manifest.ActualOverlays,
			&v1.ProofRecord_Overlay{
				Path:      entry.Path,
				Operation: entry.Operation,
				Mode:      entry.Actual.Mode,
				Sha256:    entry.Actual.SHA256,
			},
		)
	}
}

func (slot *WitnessSlot) isolated(manifest *v1.ProofRecord_Manifest) bool {
	want := proto.CloneOf(manifest)
	RecordOverlay(want, &slot.Inventory)
	if !proto.Equal(manifest, want) {
		return false
	}
	if slot.Basis == Direct || slot.Basis == Absence {
		return manifest.Tree == slot.Inventory.BaseTree
	}
	injected := false
	for _, entry := range slot.Inventory.Entries {
		switch entry.Operation {
		case "added", "changed":
			if entry.Actual != entry.Candidate || entry.Actual.SHA256 == "" || entry.Actual == entry.Base {
				return false
			}
			injected = true
		case "unchanged":
		default:
			return false
		}
	}
	return injected && manifest.Tree != slot.Inventory.BaseTree
}

func (slot *WitnessSlot) bind(run *WitnessRun, green bool) error {
	consumer := proto.CloneOf(slot.Receiver)
	if green {
		consumer.Phase = greenPhase
		consumer.Scope.Candidate = slot.Inventory.Candidate
	}
	for _, record := range []*Record{run.Expectation, run.Manifest, run.Attempt, run.Observation} {
		if checkRecord(record) != nil || !proto.Equal(record.Scope, consumer.Scope) ||
			record.State == v1.ProofRecord_OUTCOME_SUPERSEDED {
			return ErrStale
		}
	}
	exp := run.Expectation.GetExpectation()
	if !proto.Equal(exp.GetConsumer(), consumer) || exp.Witness != consumer.Expectation || exp.Member == "" {
		return ErrForbidden
	}
	if green {
		if err := slot.matchCandidate(run, consumer); err != nil {
			return err
		}
	}
	if run.Previous != nil && !proto.Equal(run.Previous.GetResult().GetReview().GetReceiver(), consumer) {
		return ErrForbidden
	}
	return run.links(consumer)
}

func (slot *WitnessSlot) matchCandidate(run *WitnessRun, consumer *v1.ProofRecord_Consumer) error {
	exp := run.Expectation.GetExpectation()

	if run.Attempt.Id == slot.Baseline.Attempt.Id || run.Observation.Id == slot.Baseline.Observation.Id {
		return ErrConflict
	}
	before := proto.CloneOf(slot.Baseline.Expectation.GetExpectation())
	before.Consumer = consumer
	if !proto.Equal(before, exp) || run.Manifest.GetManifest().GetTree() != slot.Inventory.CandidateTree {
		return ErrStale
	}

	return nil
}

func (run *WitnessRun) links(consumer *v1.ProofRecord_Consumer) error {
	attempt, obs := run.Attempt.GetAttempt(), run.Observation.GetObservation()
	if attempt.GetGeneration() < 1 || obs == nil || attempt.AttemptId != run.Attempt.Id ||
		obs.AttemptId != attempt.AttemptId ||
		attempt.ManifestId != run.Manifest.Id ||
		obs.ManifestId != attempt.ManifestId ||
		run.Manifest.GetManifest() == nil {
		return ErrStale
	}
	if slices.ContainsFunc(
		attempt.Consumers,
		func(other *v1.ProofRecord_Consumer) bool { return proto.Equal(consumer, other) },
	) {
		return nil
	}
	applied := run.Applicability.GetResult().GetApplicability()
	if run.Applicability.GetState() != passed || !proto.Equal(applied.GetReceiver(), consumer) ||
		!slices.Contains(applied.ObservationIds, run.Observation.Id) {
		return ErrForbidden
	}
	return nil
}

func (run *WitnessRun) linked(member *v1.ProofRecord_Member) bool {
	out := run.Output
	artifact := run.Expectation.GetExpectation().Artifact
	if out.GetIntegrity() != passed || out.Run == "" || out.Run != run.Attempt.GetAttempt().Run || out.Size == nil ||
		out.GetSize() != int64(len(run.Report)) ||
		out.Sha256 != fmt.Sprintf("%x", sha256.Sum256(run.Report)) {
		return false
	}
	if artifact != "" && (out.Kind != "artifact" || out.Name != artifact) {
		return false
	}
	return slices.ContainsFunc(member.Outputs, func(obs *v1.ProofRecord_Output) bool { return proto.Equal(obs, out) })
}

func (b *reviewSession) record(scope *v1.ProofRecord_Scope, reason string, state v1.ProofRecord_Outcome) *Record {
	id := fmt.Sprintf("%s/%d", b.Write.WriteID, len(b.Write.Records))
	run := &Record{
		Version:   Version,
		Id:        id,
		Scope:     scope,
		Actor:     b.Write.Actor,
		Reason:    reason,
		State:     state,
		RequestId: id,
	}
	b.Write.Records = append(b.Write.Records, run)
	return run
}

func (b *reviewSession) assess(
	ctx context.Context,
	path string,
	slot *WitnessSlot,
	run *WitnessRun,
	base *Record,
	out *Assessment,
) error {
	if err := slot.bind(run, base != nil); err != nil {
		return err
	}
	exp := run.Expectation.GetExpectation()
	review := &v1.ProofRecord_Review{
		ObservationIds:  []string{run.Observation.Id},
		ExpectationIds:  []string{run.Expectation.Id},
		Assertion:       exp.Assertion,
		ApplicabilityId: run.Applicability.GetId(),
	}
	request := b.record(
		exp.Consumer.Scope,
		fmt.Sprintf("%s %s expected %s", path, slot.Basis, slot.Expected),
		v1.ProofRecord_OUTCOME_PENDING,
	)
	request.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  exp.Consumer,
			Operation: &v1.ProofRecord_Request_Review{Review: review},
		},
	}
	input := ReviewInput{
		CheckTestOnly: base == nil && slot.Basis != Direct && slot.Basis != Absence,
		Context:       b.Context,
		Request:       proto.CloneOf(request),
		Witness: &WitnessContext{
			Path: path, Claim: slot.Claim,
			Basis:        slot.Basis,
			Expected:     slot.Expected,
			OverlayDiff:  slot.Inventory.Diff,
			Current:      run.Current,
			Complete:     run.Complete,
			Output:       proto.CloneOf(run.Output),
			Report:       string(run.Report),
			Baseline:     proto.CloneOf(base),
			Previous:     proto.CloneOf(run.Previous),
			Instructions: guidance,
		},
		Assertions: []Assertion{
			{
				Receiver:         proto.CloneOf(exp.Consumer),
				ExpectationID:    run.Expectation.Id,
				Expectation:      proto.CloneOf(exp),
				Preservation:     slot.Basis == Preservation,
				AlreadySatisfied: slot.Basis == AlreadySatisfied,
				Observations:     []RecordedObservation{run.snapshot()},
			},
		},
	}
	reply, judgeErr := b.Judge.Review(ctx, input)
	if judgeErr != nil {
		return fmt.Errorf("judge witness: %w", judgeErr)
	}
	if reply == nil || len(reply.Verdicts) != 1 {
		return ErrInvalid
	}
	pair := proto.CloneOf(reply.Verdicts[0])
	if err := validatePair(pair, request, exp.Member); err != nil {
		return err
	}
	state := slot.check(pair, run, reply.Finding, base == nil)
	if len(reply.Recovery) > 0 && state == passed {
		pair.Assertion.Outcome = missing
		pair.Assertion.Reason += "; recovery requested"
		state = missing
	}
	b.file(request, pair, state, run, out)
	for _, rec := range reply.Recovery {
		if err := b.recover(run, rec, out); err != nil {
			return err
		}
	}
	return nil
}

func (run *WitnessRun) snapshot() RecordedObservation {
	return RecordedObservation{
		Observation:   proto.CloneOf(run.Observation),
		Attempt:       proto.CloneOf(run.Attempt),
		Manifest:      proto.CloneOf(run.Manifest),
		Applicability: proto.CloneOf(run.Applicability),
	}
}

func validatePair(pair *v1.ProofRecord_Verdicts, request *Record, member string) error {
	req := request.GetRequest()
	if !proto.Equal(pair.GetReceiver(), req.Receiver) {
		return ErrForbidden
	}
	for _, verdict := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if strings.TrimSpace(verdict.GetReason()) == "" || verdict.Outcome <= 0 ||
			verdict.Outcome > v1.ProofRecord_OUTCOME_SKIPPED {
			return ErrInvalid
		}
		if !slices.Equal(verdict.ExpectationIds, req.GetReview().ExpectationIds) ||
			!slices.Equal(verdict.ObservationIds, req.GetReview().ObservationIds) ||
			!slices.Equal(verdict.Members, []string{member}) {
			return ErrForbidden
		}
		verdict.Actor = request.Actor
	}
	return nil
}

func (slot *WitnessSlot) check(
	pair *v1.ProofRecord_Verdicts,
	run *WitnessRun,
	finding *Finding,
	red bool,
) v1.ProofRecord_Outcome {
	execution, assertion := pair.Execution, pair.Assertion
	reportGap := slot.checkReport(run, finding, red, pair)
	if execution.Outcome == contradictory || assertion.Outcome == contradictory {
		return contradictory
	}
	if run.Previous.GetState() == contradictory && (finding == nil || !finding.Resolved) {
		assertion.Outcome = contradictory
		assertion.Reason += "; unresolved prior contradiction"
		return contradictory
	}
	if assertion.Outcome != passed {
		return assertion.Outcome
	}
	if len(execution.Uncertainties)+len(assertion.Uncertainties) > 0 {
		assertion.Outcome = missing
		assertion.Reason += "; unresolved uncertainty"
		return missing
	}
	if gap := slot.gap(run, finding, red); gap != "" {
		assertion.Reason += "; " + gap
		assertion.Outcome = missing
	} else if reportGap != "" {
		assertion.Reason += "; " + reportGap
		assertion.Outcome = missing
	}
	return assertion.Outcome
}

func (slot *WitnessSlot) gap(run *WitnessRun, finding *Finding, red bool) string {
	if finding == nil || !finding.Relevant {
		return "missing relevant assertion"
	}
	if !finding.Unweakened {
		return "assertion weakening not ruled out"
	}
	test := slot.Basis != Direct && slot.Basis != Absence
	if red && (!slot.isolated(run.Manifest.GetManifest()) || test && !finding.TestOnly) {
		return "no isolated test injection or equivalent baseline"
	}
	return ""
}

func (b *reviewSession) file(
	req *Record,
	pair *v1.ProofRecord_Verdicts,
	state v1.ProofRecord_Outcome,
	run *WitnessRun,
	out *Assessment,
) {
	decision := b.record(req.Scope, pair.Assertion.Reason, state)
	decision.RequestId = req.Id
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Review{Review: pair},
		},
	}
	result := b.record(req.Scope, decision.Reason, state)
	result.RequestId = req.Id
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{DecisionId: decision.Id, Operation: &v1.ProofRecord_Result_Review{Review: pair}},
	}
	if run.Previous != nil {
		result.SupersedesIds = []string{run.Previous.Id}
	}
	out.Results = append(out.Results, result)
}

func (b *reviewSession) recover(run *WitnessRun, rec *v1.ProofRecord_Recovery, out *Assessment) error {
	consumer := run.Expectation.GetExpectation().Consumer
	if rec.GetInterruption() == "" || rec.AttemptId != run.Attempt.Id ||
		rec.Generation != run.Attempt.GetAttempt().Generation ||
		!slices.Equal(rec.ObservationIds, []string{run.Observation.Id}) ||
		len(rec.Consumers) != 1 ||
		!proto.Equal(rec.Consumers[0], consumer) {
		return ErrForbidden
	}
	request := b.record(consumer.Scope, rec.Interruption, v1.ProofRecord_OUTCOME_PENDING)
	request.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  consumer,
			Operation: &v1.ProofRecord_Request_Recovery{Recovery: rec},
		},
	}
	out.Recovery = append(out.Recovery, request)
	return nil
}

func (b Basis) demonstratesChange() bool { return b == Defect || b == Direct }

func (b Basis) known() bool {
	switch b {
	case Defect, Preservation, AlreadySatisfied, Direct, Absence:
		return true
	default:
		return false
	}
}

// expectedReport is what a basis requires of one report. Different means its
// measurement must differ from the claim's literal.
type expectedReport struct{ failure, different bool }

func (b Basis) expects(red bool) expectedReport {
	return expectedReport{failure: red && b == Defect, different: red && b.demonstratesChange()}
}

// UncoveredControl checks one candidate's sealed receipts. A task control
// proves preservation only. Its change needs an independent observation.
func UncoveredControl(claims []RecipeClaim) *RecipeClaim {
	for i := range claims {
		c := &claims[i]
		if c.Basis == Preservation && !slices.ContainsFunc(claims, func(d RecipeClaim) bool {
			return d.Basis.demonstratesChange() && d.Task == c.Task && d.Requirement == c.Requirement &&
				c.Run != "" && d.Run != "" && d.Run != c.Run
		}) {
			return c
		}
	}
	return nil
}

// A passing preservation control never substitutes for the requested change.
func (b WitnessBatch) controlsCovered() bool {
	claims := make([]RecipeClaim, len(b.Slots))
	for i := range b.Slots {
		slot := &b.Slots[i]
		claims[i] = RecipeClaim{
			Task: slot.Receiver.Task, Requirement: slot.Receiver.Requirement, Basis: slot.Basis,
			Run: slot.Baseline.Attempt.GetAttempt().GetRun(),
		}
	}
	return UncoveredControl(claims) == nil
}

// ClaimExpectation binds the interpretation of a versioned evidence item before
// execution. Tests are exact names, including any required subtest paths.
type ClaimExpectation struct {
	Receiver   *v1.ProofRecord_Consumer `json:"receiver"`
	ItemDigest string                   `json:"itemDigest"`
	Conclusion string                   `json:"conclusion"`
	Assertion  string                   `json:"assertion"`
	Tests      []string                 `json:"tests"`
	Literal    string                   `json:"literal"`
}

func (slot *WitnessSlot) validateClaim() error {
	claim := slot.Claim
	if !proto.Equal(claim.Receiver, slot.Receiver) || claim.ItemDigest == "" || slot.Expected != claim.Assertion {
		return ErrInvalid
	}
	if err := claim.validate(slot.Basis); err != nil {
		return err
	}
	if gap := pinnedLiteralGap(slot.Baseline.Expectation.GetExpectation().GetAssertion(), claim.Literal); gap != "" {
		return fmt.Errorf("%s: %w", gap, ErrInvalid)
	}
	return nil
}

// validate checks the declaration itself. Its receiver and item digest matter
// only where a task binds the evidence.
func (c *ClaimExpectation) validate(basis Basis) error {
	if strings.TrimSpace(c.Conclusion) == "" || strings.TrimSpace(c.Assertion) == "" {
		return ErrInvalid
	}
	if basis != Direct && basis != Absence && len(c.Tests) == 0 {
		return ErrInvalid
	}
	for i, name := range c.Tests {
		if strings.TrimSpace(name) == "" || slices.Contains(c.Tests[:i], name) {
			return ErrInvalid
		}
	}
	if gap := c.LiteralGap(); gap != "" {
		return fmt.Errorf("%s: %w", gap, ErrInvalid)
	}
	return nil
}

// CheckComparison checks existing before and after receipts against the claim.
// Before is the isolated overlay's report for tests and the base receipt for a
// direct observation. The caller establishes each receipt's command, revision,
// completion and authority, and that a control accompanies a separate delta.
// Whether the assertion is relevant remains the reviewer's judgment.
func (c *ClaimExpectation) CheckComparison(
	basis Basis,
	before, after string,
	beforeExit, afterExit int,
	beforeQuote, afterQuote string,
) error {
	if c == nil || !basis.known() {
		return ErrInvalid
	}
	if err := c.validate(basis); err != nil {
		return err
	}
	if gaps := c.receiptGaps(before, beforeQuote, beforeExit, basis.expects(true)); len(gaps) > 0 {
		return fmt.Errorf("before: %s: %w", strings.Join(gaps, "; "), ErrInvalid)
	}
	if gaps := c.receiptGaps(after, afterQuote, afterExit, basis.expects(false)); len(gaps) > 0 {
		return fmt.Errorf("after: %s: %w", strings.Join(gaps, "; "), ErrInvalid)
	}
	return nil
}

func (c *ClaimExpectation) receiptGaps(report, quote string, exit int, want expectedReport) []string {
	var gaps []string
	if (exit != 0) != want.failure {
		gaps = append(gaps, fmt.Sprintf("exit %d, claim requires failure=%t", exit, want.failure))
	}
	if gap := c.reportGap(report, want.failure); gap != "" {
		gaps = append(gaps, gap)
	}
	if strings.TrimSpace(quote) == "" {
		return append(gaps, "missing quote from the report")
	}
	if note, gap := c.observe(report, quote, nil, want.different); gap != "" {
		if note != "" {
			gap = note + ", " + gap
		}
		gaps = append(gaps, gap)
	}
	return gaps
}

func pinnedLiteralGap(text, literal string) string {
	for _, field := range strings.Fields(text) {
		if hasValue(text, field) && field != literal {
			return fmt.Sprintf("declared field %q disagrees with output literal %q", field, literal)
		}
	}
	return ""
}

// LiteralGap checks the authorized conclusion before capture and again at
// review. Describing a command in the generated assertion cannot introduce
// new output requirements, even for flags such as go test -count=1.
func (c *ClaimExpectation) LiteralGap() string {
	if gap := pinnedLiteralGap(c.Conclusion, c.Literal); gap != "" {
		return gap + ". Keep invocation details in the capture and specify the expected output in the conclusion"
	}
	if c.Literal != "" && !hasValue(c.Conclusion+" "+c.Assertion, c.Literal) {
		return fmt.Sprintf("output literal %q is missing from the conclusion and assertion", c.Literal)
	}
	return ""
}

// Check terminal results separately. A merged test summary can conceal a
// skipped or contradictory repetition of the same name.
func (c *ClaimExpectation) reportGap(report string, failure bool) string {
	if len(c.Tests) == 0 {
		return ""
	}
	results := map[string]string{}
	for line := range strings.SplitSeq(report, "\n") {
		for _, fact := range testfacts.Read(line).Tests {
			if fact.Result == "" || !slices.Contains(c.Tests, fact.Name) {
				continue
			}
			if results[fact.Name] != "" {
				return "multiple results for " + fact.Name
			}
			results[fact.Name] = fact.Result
		}
	}
	want := "passed"
	if failure {
		want = "failed"
	}
	for _, name := range c.Tests {
		switch results[name] {
		case "":
			return "no result for " + name
		case want:
		default:
			return fmt.Sprintf("%s %s, need %s", name, results[name], want)
		}
	}
	return ""
}

// CommandOutcome names the observed execution independently of the assertion
// and the outer collector's own status.
func CommandOutcome(exit int32) v1.ProofRecord_Outcome {
	if exit != 0 {
		return failed
	}
	return passed
}

type measuredField struct {
	text   string
	offset int
}

// readLiteral reads the whole report, never a verifier-selected excerpt.
// As in the declaration, each name=value must be a complete field. Even two
// identical fields leave the source of the measurement ambiguous.
func readLiteral(report, target string) (measuredField, string) {
	name, _, _ := strings.Cut(target, "=")
	var observed measuredField
	var end int
	for field := range strings.FieldsSeq(report) {
		start := end + strings.Index(report[end:], field)
		end = start + len(field)
		key, value, ok := strings.Cut(field, "=")
		if !ok || key != name {
			continue
		}
		if observed.text != "" {
			return measuredField{}, fmt.Sprintf("multiple measurements %q and %q", observed.text, field)
		}
		if value == "" {
			return measuredField{}, "empty measurement " + field
		}
		observed = measuredField{text: field, offset: start}
	}
	if observed.text == "" {
		return measuredField{}, "missing measurement for " + name
	}
	return observed, ""
}

// Anchor a supplied quote to the same complete field. A substring cut from
// another key can look like a standalone measurement in the quote alone.
func (m measuredField) citedBy(report, quote string) bool {
	cited, gap := readLiteral(quote, m.text)
	if gap != "" || cited.text != m.text {
		return false
	}
	// Layout may change in a model response. Keep every field contiguous
	// and anchored on the unique measurement in the original report.
	before := strings.Fields(report[:m.offset])
	left := strings.Fields(quote[:cited.offset])
	after := strings.Fields(report[m.offset:])
	right := strings.Fields(quote[cited.offset:])
	return len(before) >= len(left) && len(after) >= len(right) &&
		slices.Equal(before[len(before)-len(left):], left) && slices.Equal(after[:len(right)], right)
}

// A named member without an aggregate claim pins its own test and literal.
func (slot *WitnessSlot) reportClaim(member string) *ClaimExpectation {
	if slot.Claim != nil {
		return slot.Claim
	}
	claim := &ClaimExpectation{Literal: slot.Expected}
	if slot.Basis != Direct && slot.Basis != Absence {
		claim.Tests = []string{member}
	}
	return claim
}

// checkReport keeps the measured comparison on the verdict with its member,
// expectation and observation citations, even when the reviewer dissents.
func (slot *WitnessSlot) checkReport(
	run *WitnessRun,
	finding *Finding,
	red bool,
	pair *v1.ProofRecord_Verdicts,
) string {
	found, gap := claimMember(run)
	if gap != "" {
		return gap
	}
	claim := slot.reportClaim(found.Name)
	report := string(run.Report)
	want := slot.Basis.expects(red)
	var gaps []string
	if issue := run.executionGap(found, pair.Execution, want.failure); issue != "" {
		gaps = append(gaps, issue)
	}
	if testGap := claim.reportGap(report, want.failure); testGap != "" {
		gaps = append(gaps, testGap)
	}
	quote := ""
	if finding != nil {
		quote = finding.Observed
	}
	if slot.Claim != nil {
		found = nil
	}
	note, issue := claim.observe(report, quote, found, want.different)
	if note != "" {
		pair.Assertion.Reason += "; " + note
	}
	if issue != "" {
		gaps = append(gaps, issue)
	}
	return strings.Join(gaps, "; ")
}

// observe reads the claim's measurement, or the quoted observation when the
// claim declares none. A non-nil member must also confirm the measurement.
func (c *ClaimExpectation) observe(
	report, quote string,
	member *v1.ProofRecord_Member,
	different bool,
) (string, string) {
	if c.Literal != "" {
		return compareLiteral(report, c.Literal, member, quote, different)
	}
	quote = strings.TrimSpace(quote)
	if quote == "" || !strings.Contains(report, quote) {
		return "", "missing attributable observation: observed must be one contiguous quote from the linked report"
	}
	return "observed " + quote, ""
}

func (run *WitnessRun) executionGap(
	member *v1.ProofRecord_Member,
	execution *v1.ProofRecord_Verdict,
	failure bool,
) string {
	want := passed
	if failure {
		want = failed
	}
	exit := run.Observation.GetObservation().GetExitCode()
	if run.CommandExit != nil {
		exit = *run.CommandExit
	}
	if actual := CommandOutcome(exit); execution.Outcome != actual || actual != want || member.State != want {
		return fmt.Sprintf("inner command exit %d (%s), execution %s, member %s, claim requires %s",
			exit, actual, execution.Outcome, member.State, want)
	}
	return ""
}

func compareLiteral(
	report, target string,
	member *v1.ProofRecord_Member,
	quote string,
	different bool,
) (string, string) {
	expected := "expected " + target
	if different {
		expected = "expected a baseline different from " + target
	}
	value, gap := readLiteral(report, target)
	if gap != "" {
		return expected + ", " + gap, "no unique measurement"
	}
	note := fmt.Sprintf("%s, observed %s at report byte %d", expected, value.text, value.offset)
	if (value.text != target) != different {
		return note, "measurement disagrees with expectation"
	}
	if member != nil {
		if memberValue, issue := readLiteral(member.Reason, target); issue != "" || memberValue.text != value.text {
			return note, "member reason does not confirm the measurement"
		}
	}
	if quote != "" && !value.citedBy(report, quote) {
		return note, "expected one contiguous quote containing the measured field"
	}
	return note, ""
}

// ReviewCommand checks the independently retained reporter and command
// measurements. The host has already verified the stage's physical ownership.
func (run *WitnessRun) ReviewCommand(
	ctx context.Context,
	judge WitnessReviewer,
	req *Record,
	spec ActivationSpec,
) (*v1.ProofRecord_Verdicts, error) {
	receiver := req.GetRequest().GetReceiver()
	if judge == nil || spec.Claim == nil || spec.Claim.Receiver == nil || run.CommandExit == nil || receiver == nil ||
		!proto.Equal(run.Expectation.GetExpectation().GetConsumer(), receiver) {
		return nil, ErrForbidden
	}
	expected := spec.Claim.Receiver
	red := spec.TaskStage == taskWitnessStage
	if !matchingClaim(expected, receiver, spec, red) || !run.commandReferences(req) {
		return nil, ErrStale
	}
	slot := WitnessSlot{
		Receiver: expected,
		Claim:    spec.Claim,
		Basis:    spec.ClaimBasis,
		Expected: spec.Claim.Assertion,
		Baseline: *run,
	}
	if err := slot.validateClaim(); err != nil {
		return nil, err
	}
	if overlayErr := run.checkOverlay(spec, red); overlayErr != nil {
		return nil, overlayErr
	}
	input := ReviewInput{
		CheckTestOnly: red && len(spec.Overlay) > 0,
		CommandExit:   proto.Int32(*run.CommandExit),
		Request:       req,
		Assertions: []Assertion{
			{
				Receiver:      receiver,
				ExpectationID: run.Expectation.Id,
				Expectation:   run.Expectation.GetExpectation(),
				Observations:  []RecordedObservation{run.RecordedObservation},
			},
		},
		Witness: &WitnessContext{
			Claim:    spec.Claim,
			Basis:    spec.ClaimBasis,
			Path:     spec.TaskStage,
			Expected: slot.Expected,
			Current:  run.Current,
			Complete: run.Complete,
			Output:   run.Output,
			Report:   string(run.Report),
			Instructions: fmt.Sprintf(
				"Inspect exact tests and revisions. Base %s, solution %s, candidate %s, witness decision %s. Inner command exit %d. Distinguish attributable pre-fix failure from unrelated failure. Check for production edits and weakening.",
				spec.ExecutionBase,
				spec.Solution,
				spec.Candidate,
				spec.Witness,
				*run.CommandExit,
			),
		},
	}
	answer, err := judge.Review(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("task assertion: %w", err)
	}
	return slot.commandFinding(req, run, answer, red, len(spec.Overlay) > 0)
}

func (slot *WitnessSlot) commandFinding(
	req *Record,
	run *WitnessRun,
	answer *ReviewReturn,
	red, injected bool,
) (*v1.ProofRecord_Verdicts, error) {
	if answer == nil || len(answer.Verdicts) != 1 || answer.Finding == nil {
		return nil, ErrUnavailable
	}
	pair := answer.Verdicts[0]
	if err := validatePair(pair, req, run.Expectation.GetExpectation().Member); err != nil {
		return nil, err
	}
	reported := pair.Execution.Outcome
	if actual := CommandOutcome(*run.CommandExit); (reported == passed || reported == failed) && reported != actual {
		pair.Execution.Reason += fmt.Sprintf(
			"; verifier reported %s, inner command exit %d (%s)",
			reported,
			*run.CommandExit,
			actual,
		)
		pair.Execution.Outcome = contradictory
	}
	for _, recovery := range answer.Recovery {
		if strings.TrimSpace(recovery.GetInterruption()) == "" {
			return nil, ErrInvalid
		}
		pair.Assertion.Reason += "; requested recovery: " + recovery.Interruption
	}
	reportGap := slot.checkReport(run, answer.Finding, red, pair)
	if pair.Assertion.Outcome == passed {
		// As in WitnessSlot.check, record a completed disagreement. Re-entry
		// finds the same decision instead of asking for another review.
		if gap := commandGap(answer, red, injected); gap != "" {
			pair.Assertion.Outcome = missing
			pair.Assertion.Reason += "; " + gap
		} else if reportGap != "" {
			pair.Assertion.Outcome = missing
			pair.Assertion.Reason += "; " + reportGap
		}
	}
	return pair, nil
}

func commandGap(answer *ReviewReturn, red, injected bool) string {
	pair, finding := answer.Verdicts[0], answer.Finding
	switch {
	case len(answer.Recovery) > 0:
		return "further work requested"
	case !finding.Relevant:
		return "missing relevant assertion"
	case !finding.Unweakened:
		return "assertion weakening not ruled out"
	case red && injected && !finding.TestOnly:
		return "test-only overlay not established"
	case len(pair.Execution.Uncertainties)+len(pair.Assertion.Uncertainties) > 0:
		return "unresolved uncertainty"
	}
	return ""
}

// StageReport has checked authority. Bind the citations the reviewer will
// return to the exact report and attempt it was shown.
func (run *WitnessRun) commandReferences(req *Record) bool {
	for _, record := range []*Record{run.Expectation, run.Attempt, run.Manifest, run.Observation} {
		if record.GetId() == "" || !proto.Equal(record.Scope, req.Scope) ||
			record.State == v1.ProofRecord_OUTCOME_SUPERSEDED {
			return false
		}
	}
	review := req.GetRequest().GetReview()
	obs, attempt := run.Observation.GetObservation(), run.Attempt.GetAttempt()
	return review != nil && obs != nil && attempt != nil &&
		slices.Equal(review.ObservationIds, []string{run.Observation.Id}) &&
		slices.Equal(review.ExpectationIds, []string{run.Expectation.Id}) &&
		review.ApplicabilityId == run.Applicability.GetId() &&
		obs.AttemptId == run.Attempt.Id && attempt.AttemptId == run.Attempt.Id &&
		obs.ManifestId == run.Manifest.GetId() &&
		(attempt.ManifestId == "" || attempt.ManifestId == obs.ManifestId)
}

func matchingClaim(expected, c *v1.ProofRecord_Consumer, s ActivationSpec, red bool) bool {
	if expected.Task != c.Task || expected.TaskVersion != c.TaskVersion || expected.TaskTry != c.TaskTry ||
		expected.Slot == nil || c.Slot == nil || expected.GetSlot() != c.GetSlot() || expected.Requirement != c.Requirement ||
		expected.Obligation != c.Obligation || expected.Expectation != c.Expectation ||
		expected.Scope.GetChange() != c.Scope.GetChange() {
		return false
	}
	return s.matchesWitness(expected, c, red)
}

func (s ActivationSpec) matchesWitness(expected, c *v1.ProofRecord_Consumer, red bool) bool {
	if expected.Scope.GetCandidate() != s.ExecutionBase || s.EvidenceDigest != s.Claim.ItemDigest ||
		c.Scope.GetCandidate() != s.Candidate {
		return false
	}
	if red {
		return c.Phase == redPhase && s.Candidate == s.ExecutionBase
	}
	return c.Phase == greenPhase && s.TaskStage == "task-candidate" && s.Witness != ""
}

func (run *WitnessRun) checkOverlay(spec ActivationSpec, red bool) error {
	manifest := run.Manifest.GetManifest()
	if manifest == nil ||
		!slices.EqualFunc(
			spec.Overlay,
			manifest.ActualOverlays,
			func(a, b *v1.ProofRecord_Overlay) bool { return proto.Equal(a, b) },
		) {
		return ErrIntegrity
	}
	switch spec.ClaimBasis {
	case Defect, Preservation, AlreadySatisfied:
		if red && len(spec.Overlay) == 0 {
			return ErrUnavailable
		}
	case Direct, Absence:
		if len(spec.Overlay) > 0 {
			return ErrInvalid
		}
	default:
		return ErrUnavailable
	}
	return nil
}

func claimMember(run *WitnessRun) (*v1.ProofRecord_Member, string) {
	obs := run.Observation.GetObservation()
	if !run.Current || !run.Complete || obs == nil || obs.Truncated || obs.GetTimedOut() ||
		obs.ExitCode == nil || obs.Integrity != passed {
		return nil, "incomplete claim observation"
	}
	exp := run.Expectation.GetExpectation()
	var found *v1.ProofRecord_Member
	for _, m := range obs.Members {
		if m.GetName() == exp.Member {
			if found != nil {
				return nil, "ambiguous aggregate member"
			}
			found = m
		}
	}
	if found == nil || found.GetWitness() != exp.Witness || !run.linked(found) {
		return nil, "unlinked claim report"
	}
	return found, ""
}

// SolutionReport checks declared report facts before the dispatcher combines
// multiple command outputs. The assertion still requires a separate review.
func (c *ClaimExpectation) SolutionReport(report string) bool {
	if c.reportGap(report, false) != "" {
		return false
	}
	if c.Literal == "" {
		return true
	}
	value, gap := readLiteral(report, c.Literal)
	return gap == "" && value.text == c.Literal
}

func (slot *WitnessSlot) claimAuthority(path string, consumer *v1.ProofRecord_Consumer) bool {
	return consumer.Requirement != "" || path == taskWitnessPath && slot.Claim != nil
}

// ReadCommand binds the sole command and stdout to the authorized capture.
// Both proposed and filed applications use this decoder. The caller checks
// ownership and authenticates each artifact through its scoped reader.
func (run *WitnessRun) ReadCommand(capture []string, read func(*v1.ProofRecord_Output) ([]byte, error)) error {
	obs := run.Observation.GetObservation()
	if len(obs.GetMembers()) != 1 || len(capture) == 0 {
		return ErrIntegrity
	}
	var err error
	var command struct {
		Argv []string `json:"argv"`
		Exit *int32   `json:"exitCode"`
	}
	for _, out := range obs.Members[0].Outputs {
		switch {
		case strings.HasSuffix(out.Name, "-stdout"):
			if run.Output != nil {
				return ErrConflict
			}
			run.Output = out
			run.Report, err = read(out)
			if err != nil {
				return fmt.Errorf("read stdout: %w", err)
			}
		case strings.HasSuffix(out.Name, "-command"):
			data, readErr := read(out)
			if readErr != nil {
				return fmt.Errorf("read command: %w", readErr)
			}
			if command.Exit != nil || json.Unmarshal(data, &command) != nil || command.Exit == nil {
				return ErrIntegrity
			}
		}
	}
	if run.Output == nil || command.Exit == nil || !slices.Equal(command.Argv, capture) {
		return ErrIntegrity
	}
	run.Current, run.Complete = true, true
	run.CommandExit = command.Exit
	return nil
}

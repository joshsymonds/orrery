package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofModel binds read-only steps and inspection to the same authenticated session.
// Start supplies the approved agent, workspace, revision, host and caller.
type ProofModel struct {
	lookupOnly bool
	Steps      EvidenceSteps
	Start      StepStart
	Reader     proof.Reader
	Access     proof.Access
	// Reviewer identifies the installed definition of Start.Agent. Without it no release review is reused.
	Reviewer string
}

type indexedChoice struct {
	SeparateSample *bool    `json:"separateSample"`
	Index          int      `json:"index"`
	Also           []int    `json:"also,omitempty"`
	Action         string   `json:"action"`
	Reason         string   `json:"reason"`
	Basis          string   `json:"basis"`
	Observation    string   `json:"observation"`
	Uncertainties  []string `json:"uncertainties"`
}

type proofAnswer struct {
	step       string
	Identities []struct {
		Index int `json:"index"`
		proofAnswer
	} `json:"identities"`
	Claims []releaseClaimAnswer `json:"claims"`

	SeparateSample  *bool           `json:"separateSample"`
	Choices         []indexedChoice `json:"choices"`
	Tests           []string        `json:"tests"`
	Literal         string          `json:"literal"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason"`
	Action          string          `json:"action"`
	Basis           string          `json:"basis"`
	Observation     string          `json:"observation"`
	Execution       string          `json:"execution"`
	Assertion       string          `json:"assertion"`
	ExecutionReason string          `json:"executionReason"`
	AssertionReason string          `json:"assertionReason"`
	Uncertainties   []string        `json:"uncertainties"`

	// ReviewUncertainties are the verdict doubts of a joint assessment, kept apart from applicability.
	ReviewUncertainties []string `json:"reviewUncertainties"`
	Recovery            string   `json:"recovery"`
	Observed            string   `json:"observed"`
	Relevant            bool     `json:"relevant"`
	TestOnly            bool     `json:"testOnly"`
	Unweakened          bool     `json:"unweakened"`
	Resolved            bool     `json:"resolved"`
}

const sampleField = "separateSample"
const indexField = "index"
const basisField = "basis"
const statusField = "status"
const reasonKey = "reason"
const choicesField = "choices"
const selectionRun = "run"
const successOutcome = "SUCCEEDED"
const actionField = "action"
const missingOutcome = "MISSING"
const recoveryResume = "resume"
const recoveryReplace = "replace"

func recoveryOptions(j proof.Judgment) []string {
	actions := []string{recoveryResume, "lost", "cancel"}
	if !j.NoReplacement {
		actions = append(actions, recoveryReplace)
	}
	return actions
}

const assertionField = "assertion"
const claimsField = "claims"
const identitiesField = "identities"

func batchFields(fields string) bool {
	return fields == choicesField || fields == claimsField || fields == identitiesField
}

const uncertaintiesField = "uncertainties"

func proofFieldType(name string) string {
	switch name {
	case sampleField, "relevant", "testOnly", "unweakened", "resolved":
		return schemaBoolean
	default:
		return schemaString
	}
}

// Keep executable data and recipient identities out of the return schema.
func proofSchema(fields string, req *proof.Record) (string, error) {
	return judgmentSchema(fields, proof.Judgment{Request: req})
}

// Only a decision with its own explanation needs a reason. The batch rows
// and witness verdicts carry theirs individually. A joint command review also
// decides applicability, which reason explains. Use the offer, never the
// shape of the submitted answer, to decide which contract to enforce.
func needsProofReason(fields string) bool {
	names := strings.Fields(fields)
	return !batchFields(fields) &&
		(slices.Contains(names, actionField) || !slices.Contains(names, "relevant"))
}

func optionalProofField(name string) bool {
	return name == "recovery" || name == observationKey
}

func judgmentSchema(fields string, j proof.Judgment) (string, error) {
	req := j.Request
	const uncertaintyKey, additionalKey = uncertaintiesField, "additionalProperties"

	const itemsKey, propertiesKey, requiredKey = "items", "properties", "required"
	uncertainty := map[string]any{nodeType: schemaArray, itemsKey: map[string]string{nodeType: schemaString}}
	text := map[string]string{nodeType: schemaString}
	properties := map[string]any{statusField: map[string]any{nodeType: schemaString, enumKey: []string{verdictDone}}}
	names := strings.Fields(fields)
	required := []string{statusField}
	if needsProofReason(fields) {
		properties[reasonKey] = text
		required = append(required, reasonKey)
	}
	// Applicability has one verdict. A second free-form uncertainties field
	// allowed a completed step to contradict SUCCEEDED after schema validation.
	application := req.GetRequest().GetApplicability() != nil
	// A selection batch takes its doubts per row. A batch-level field would
	// spread one row's doubt to every selection.
	if !application && !batchFields(fields) {
		properties[uncertaintyKey] = uncertainty
		required = append(required, uncertaintyKey)
	}
	// Keep optional fields closed and typed. Native Codex restores omitted keys
	// before validation. Unpinned witnesses require observed below.
	if slices.Contains(names, "relevant") {
		properties["observed"] = text
	}
	for _, name := range names {
		if !optionalProofField(name) {
			required = append(required, name)
		}
		properties[name] = map[string]string{nodeType: proofFieldType(name)}
		switch name {
		case actionField:
			properties[name] = map[string]any{nodeType: schemaString, enumKey: proofActions(j)}
		case claimsField:
			properties[name] = assessmentRowsSchema()
		case identitiesField:
			row := map[string]any{
				indexField: map[string]string{nodeType: schemaInteger},
				reasonKey:  text, uncertaintyKey: uncertainty,
				assertionField: text, "tests": uncertainty, "literal": text,
			}
			proofVerdictFields(strings.Fields(claimFields), row, false, nil)
			properties[name] = map[string]any{nodeType: schemaArray, itemsKey: map[string]any{
				nodeType: schemaObject, additionalKey: false, propertiesKey: row,
				requiredKey: append([]string{indexField, reasonKey, uncertaintyKey}, strings.Fields(claimFields)...),
			}}
		case choicesField:
			properties[name] = map[string]any{nodeType: schemaArray, itemsKey: map[string]any{
				nodeType:      schemaObject,
				additionalKey: false,
				requiredKey: []string{
					indexField,
					actionField,
					reasonKey,
					basisField,
					uncertaintyKey,
					sampleField,
				},
				propertiesKey: map[string]any{
					sampleField: map[string]string{nodeType: schemaBoolean},
					indexField:  map[string]string{nodeType: schemaInteger},
					"also": map[string]any{
						nodeType: schemaArray,
						itemsKey: map[string]string{nodeType: schemaInteger},
					},
					actionField: map[string]any{
						nodeType: schemaString,
						enumKey:  []string{selectionRun, selectionReuse, string(proof.Inapplicable)},
					},
					reasonKey:      text,
					observationKey: text,
					basisField:     text,
					uncertaintyKey: uncertainty,
				},
			}}
		case "tests", reviewDoubtsField:
			properties[name] = uncertainty
		}
	}
	proofVerdictFields(names, properties, application && len(req.Uncertainties) != 0, j.CommandExit)
	data, err := json.Marshal(
		map[string]any{
			nodeType:      schemaObject,
			propertiesKey: properties,
			requiredKey:   required,
			additionalKey: false,
		},
	)
	if err != nil {
		return "", fmt.Errorf("proof schema: %w", err)
	}
	return string(data), nil
}

// A claim identifies a basis before any witness runs. A review decides two
// outcomes instead. The assertion in a claim and the basis in an applicability
// decision are prose and must stay open.
func proofVerdictFields(names []string, properties map[string]any, coverageGap bool, exit *int32) {
	switch {
	case slices.Contains(names, "tests"):
		properties[basisField] = map[string]any{
			nodeType: schemaString,
			enumKey: []proof.Basis{
				proof.Defect,
				proof.Preservation,
				proof.AlreadySatisfied,
				proof.Direct,
				proof.Absence,
			},
		}
	case slices.Contains(names, "execution"):
		outcomes := reviewOutcomes()
		if coverageGap {
			outcomes = []string{missingOutcome}
		}
		outcome := map[string]any{nodeType: schemaString, enumKey: outcomes}
		properties["execution"], properties[assertionField] = outcome, outcome
		if exit != nil && !coverageGap {
			properties["execution"] = map[string]any{
				nodeType: schemaString,
				enumKey:  []string{commandExecution(*exit), "CONTRADICTORY", missingOutcome},
			}
		}
	}
}

// A sibling finished between looking up a reusable answer and preparing
// the verifier's pinned context. No verifier has started for this question.
var errSelectionMoved = errors.New("proof selection history changed before launch")

func (m ProofModel) ask(
	ctx context.Context,
	judgment proof.Judgment,
	instruction, fields string,
	extra any,
	replay answerReplay,
) (proofAnswer, error) {
	var zero proofAnswer
	if !m.bound(judgment.Request) {
		return zero, proof.ErrForbidden
	}
	req := judgment.Request
	if req.GetRequest().GetRecovery() != nil {
		if diagnostics := m.recoveryDiagnostics(ctx, judgment); diagnostics != "" {
			extra = diagnostics
		}
	}
	detail, err := json.Marshal(extra)
	if err != nil {
		return zero, fmt.Errorf("judge evidence: %w", err)
	}
	return m.askBound(ctx, judgment, instruction, fields, detail, replay)
}

func (m ProofModel) askBound(
	ctx context.Context,
	judgment proof.Judgment,
	instruction, fields string,
	detail []byte,
	replay answerReplay,
) (proofAnswer, error) {
	var zero proofAnswer
	var stale string
	for {
		if err := ctx.Err(); err != nil {
			return zero, fmt.Errorf("prepare proof judge: %w", err)
		}
		question, existing, err := m.question(ctx, judgment, instruction, fields, detail, replay)
		if err != nil {
			return zero, fmt.Errorf("allocate proof judge: %w", err)
		}
		if existing {
			return m.await(ctx, question.step, fields)
		}
		if m.lookupOnly {
			return zero, proof.ErrMissingProgress
		}
		if stale != "" && question.step == stale {
			return zero, proof.ErrStale
		}
		start, err := m.prepare(ctx, judgment, instruction, question)
		if errors.Is(err, errSelectionMoved) {
			// Recompute the identity and check for an existing answer before
			// starting anything. Without changed facts, fail stale.
			stale = question.step
			continue
		}
		if err != nil {
			return zero, err
		}
		start.Prompt += fmt.Sprintf(
			"\nRequest %s\nCitations %q\nEvidence %s",
			judgeRequest(judgment.Request),
			citationIDs(judgment),
			detail,
		)
		id, err := m.startQuestion(ctx, start, question)
		if err != nil {
			return zero, err
		}
		return m.await(ctx, id, fields)
	}
}

func citationIDs(j proof.Judgment) []string {
	ids := make([]string, 0, len(j.Citations))
	for _, record := range j.Citations {
		ids = append(ids, record.GetId())
	}
	return ids
}

// prepare builds the shared question pinned to one proof snapshot and its return schema. The caller supplies the
// request and citations alongside it, in the step prompt or the Director's structured assessment entry.
// The read tokens in the prompt belong to q.step, the step that will read them. An empty step leaves them with
// the bound principal, who then answers the same question in its own session.
func (m ProofModel) prepare(
	ctx context.Context,
	j proof.Judgment,
	instruction string, q proofQuestion,
) (StepStart, error) {
	req := j.Request
	if !m.bound(req) {
		return StepStart{}, proof.ErrForbidden
	}
	var err error
	start := m.Start
	// The Director authorizes this request in bound. Only the engine awaits its result.
	start.Caller = store.EpicCaller{}
	start.ReadOnly = true
	// A verifier returns a judgment, including valid negative verdicts. The
	// step validates its schema and the proof caller checks the decision
	// against the bound evidence. Persist this distinction across readoption.
	start.Unjudged = true
	start.ID = q.step
	start.Prompt, err = m.proofJudgePrompt(ctx, j, instruction, q)
	if err != nil {
		return StepStart{}, err
	}
	start.Schema = q.schema
	if start.Schema == "" {
		start.Schema, err = judgmentSchema(q.fields, j)
		if err != nil {
			return StepStart{}, err
		}
	}
	return start, nil
}

func (m ProofModel) await(ctx context.Context, id, fields string) (proofAnswer, error) {
	result, err := m.awaitResult(ctx, id)
	if err != nil {
		return proofAnswer{}, err
	}
	answer, parsed := parseProofAnswer(result, fields)
	if !parsed {
		if m.Start.ID != "" {
			return proofAnswer{}, &WitnessStepError{Step: id, End: "done", Reason: "unusable verifier response"}
		}
		return proofAnswer{}, proof.ErrInvalid
	}
	answer.step = id
	return answer, nil
}

// awaitResult returns the structured result or the cause of a failed judgment.
func (m ProofModel) awaitResult(ctx context.Context, id string) (string, error) {
	sub, err := m.Steps.Subscribe(ctx, []string{id})
	if err != nil {
		return "", fmt.Errorf("subscribe proof judge: %w", err)
	}
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("wait proof judge: %w", ctx.Err())
		case <-sub.Ready():
			for _, row := range sub.Take() {
				if row.End == "" {
					continue
				}
				if row.End != stepLoopEndDone {
					return "", m.judgeFailure(row)
				}
				return row.Result, nil
			}
		}
	}
}

const reviewFields = "execution assertion executionReason assertionReason"

// reviewOutcomes are the outcomes a review verdict may take.
func reviewOutcomes() []string {
	return []string{successOutcome, "FAILED", "CONTRADICTORY", missingOutcome}
}

const verdictInstruction = "Judge execution separately from the exact assertion. Give each outcome as SUCCEEDED, FAILED, CONTRADICTORY or MISSING with its own reason citing evidence. " +
	"Each entry in uncertainties marks both verdicts unresolved and blocks release and reuse even on success."

const reviewInstruction = verdictInstruction + " Summarize the receiver decision and non-blocking caveats in reason. Explain recovery for gaps."

func proofOutcome(name string) v1.ProofRecord_Outcome {
	return v1.ProofRecord_Outcome(v1.ProofRecord_Outcome_value["OUTCOME_"+name])
}

func (answer proofAnswer) pair(req *v1.ProofRecord_Request, member string) *v1.ProofRecord_Verdicts {
	review := req.GetReview()
	verdict := func(state, reason string) *v1.ProofRecord_Verdict {
		return &v1.ProofRecord_Verdict{
			Outcome:        proofOutcome(state),
			Reason:         reason,
			ObservationIds: review.ObservationIds,
			ExpectationIds: review.ExpectationIds,
			Members:        []string{member},
			Uncertainties:  answer.Uncertainties,
		}
	}
	return &v1.ProofRecord_Verdicts{
		Receiver:  req.Receiver,
		Execution: verdict(answer.Execution, answer.ExecutionReason),
		Assertion: verdict(answer.Assertion, answer.AssertionReason),
	}
}

func commandExecution(exit int32) string {
	return strings.TrimPrefix(proof.CommandOutcome(exit).String(), "OUTCOME_")
}

func executionInstruction(in proof.ReviewInput, doubts string) string {
	if in.CommandExit == nil {
		return verdictInstruction
	}
	exit := *in.CommandExit
	text := fmt.Sprintf("Judge execution separately from the exact assertion. "+
		"The inner command exited %d (execution=%s). This does not settle the assertion. "+
		"Judge the assertion as SUCCEEDED or FAILED on decisive evidence. "+
		"Use MISSING for insufficient evidence or CONTRADICTORY for conflicting evidence. "+
		"Give each verdict its own reason citing evidence. Each entry in %s blocks credit for both verdicts.",
		exit, commandExecution(exit), doubts)
	if exit != 0 && in.Witness.Path == TaskWitness && in.Witness.Basis == proof.Defect {
		text += " An attributable failure of the required tests before the fix means execution=FAILED and assertion=SUCCEEDED."
	}
	return text
}

// Keep the fields and instructions together. A supplied quote for a pinned
// literal is still checked, and even a completed report can need follow-up.
// doubts names the return field that holds the verdict doubts.
func witnessOffer(in proof.ReviewInput, doubts string) (string, string) {
	text := executionInstruction(in, doubts) +
		" Explain relevance to the exact claim (relevant) and whether weakening is ruled out (unweakened) in assertionReason. " +
		"Reject unrelated failures, passing siblings, ambiguous reports and generic exit status. " +
		"Put non-blocking caveats in executionReason or assertionReason."
	fields := reviewFields + " relevant unweakened"
	w := in.Witness
	if w.Claim != nil && w.Claim.Literal != "" || w.Claim == nil && w.Expected != "" {
		text += " The engine checks the declared name=value against the whole linked report. Explain its significance in assertionReason. Omit observed unless citing one contiguous quote containing the complete measured field."
	} else {
		fields += " observed"
		text += " For assertion success, observed must be one contiguous quote copied verbatim from the linked report and attributable to this assertion. Use an empty string if no quote is available and explain the gap."
	}
	if in.CheckTestOnly {
		fields += " testOnly"
		text += " Set testOnly true if the pre-fix overlay introduces tests without solution code. Explain your finding in assertionReason."
	}
	if w.Previous.GetState() == v1.ProofRecord_OUTCOME_CONTRADICTORY {
		fields += " resolved"
		text += " Set resolved true if the prior contradiction is resolved. Explain why against the earlier evidence in assertionReason."
	}
	if w.Basis == proof.Direct {
		text += " Both commands can succeed. Judge this phase only. Red requires a discriminating baseline showing the specific gap. Green must demonstrate that the solution closes it."
	}
	if len(in.Assertions[0].Observations) == 1 {
		fields += " recovery"
		text += " Use recovery only to request further work. Describe the interruption and what would resolve it. A request blocks credit."
	}
	return text, fields
}

// Review receives the isolated report and prior finding from WitnessBatch.
func (m ProofModel) Review(ctx context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	if len(in.Assertions) != 1 || in.Witness == nil || in.Request.GetRequest().GetReview() == nil {
		return nil, proof.ErrInvalid
	}
	instruction, fields := witnessOffer(in, uncertaintiesField)
	if exp := in.Assertions[0].Expectation; exp != nil {
		instruction += fmt.Sprintf("\nAssigned expectation %s", judgeExpectation(exp))
	}
	answer, err := m.ask(
		ctx,
		proof.Judgment{Request: in.Request, CommandExit: in.CommandExit},
		instruction,
		fields,
		in.Witness,
		reviewReplay(ctx, in.Request),
	)
	if err != nil {
		return nil, err
	}
	if answer.Uncertainties == nil {
		return nil, proof.ErrInvalid
	}
	return answer.witnessReturn(in, answer.pair(in.Request.GetRequest(), in.Assertions[0].Expectation.GetMember()))
}

// witnessReturn joins the verdicts to the finding and any request for further work in the same answer.
func (answer proofAnswer) witnessReturn(
	in proof.ReviewInput, pair *v1.ProofRecord_Verdicts,
) (*proof.ReviewReturn, error) {
	reply := &proof.ReviewReturn{
		Verdicts: []*v1.ProofRecord_Verdicts{pair},
		Finding: &proof.Finding{
			Observed:   answer.Observed,
			Relevant:   answer.Relevant,
			TestOnly:   answer.TestOnly,
			Unweakened: answer.Unweakened,
			Resolved:   answer.Resolved,
		},
	}
	if strings.TrimSpace(answer.Recovery) != "" {
		assertion := in.Assertions[0]
		if len(assertion.Observations) != 1 {
			return nil, proof.ErrInvalid
		}
		run := assertion.Observations[0]
		reply.Recovery = []*v1.ProofRecord_Recovery{
			{
				AttemptId:      run.Attempt.GetId(),
				Generation:     run.Attempt.GetAttempt().GetGeneration(),
				Consumers:      []*v1.ProofRecord_Consumer{assertion.Receiver},
				ObservationIds: []string{run.Observation.GetId()},
				Interruption:   answer.Recovery,
			},
		}
	}
	return reply, nil
}

// Decide handles one receiving judgment. All references are bound by the host.
func (m ProofModel) Decide(ctx context.Context, judgment proof.Judgment) (*proof.Record, error) {
	req := judgment.Request.GetRequest()
	var instruction, fields string
	switch {
	case req.GetSelection() != nil:
		instruction = selectionInstruction + selectionRevisions([]proof.Judgment{judgment})
		if ids := selectionPriorIDs(judgment); len(ids) > 0 && judgment.Exclusion == "" {
			instruction += " " + reuseInstruction + fmt.Sprintf("Eligible observation IDs: %q.", ids)
		} else {
			if judgment.Exclusion != "" {
				instruction += exclusionInstruction
			}
			instruction += "There is no valid observation ID. Reuse is unavailable."
		}
		fields = "action observation basis " + sampleField
	case req.GetApplicability() != nil:
		instruction = "Compare both exact manifests, overlays, claims and witnesses at this stage. Judge only applicability to this receiver. Choose SUCCEEDED for demonstrated coverage, MISSING for any gap or unresolved uncertainty. Explain the ruling and non-blocking caveats in reason, cite evidence in basis. Review judges the assertion separately."
		instruction = revisionQuestion(judgment, instruction)
		fields = applicabilityFields
	case req.GetRecovery() != nil:
		instruction = "Choose one action. resume observes the same attempt again. lost records a lost attempt for later recovery. No prose changes tools, environment or placement. Warden owns placement. cancel retires this shared run for all consumers and sends the unresolved work to each affected planner for correction. Retained observations survive. Give actionable instructions in reason including the cause and what can change the outcome. List unresolved risks in uncertainties. When unchanged work cannot make progress, hand back with cancel and a concrete remedy. Never invent a successful result."
		if !judgment.NoReplacement {
			instruction += " replace reruns unresolved members with attached receivers against the same manifest."
		}
		fields = actionField
	case req.GetReview() != nil:
		instruction, fields = reviewInstruction, reviewFields
	default:
		return nil, proof.ErrInvalid
	}
	answer, err := m.ask(ctx, judgment, instruction, fields, nil, answerReplay{usable: func(a proofAnswer) bool {
		return a.recordable(judgment)
	}})
	if err != nil {
		return nil, err
	}
	if req.GetSelection() != nil && !answer.offeredSelection(judgment) {
		return nil, proof.ErrInvalid
	}
	return answer.decision(judgment)
}

func (answer proofAnswer) decision(judgment proof.Judgment) (*proof.Record, error) {
	record := proto.CloneOf(judgment.Request)
	req := record.GetRequest()
	decision := &v1.ProofRecord_Decision{RequestRecordId: record.Id}
	record.Id += "/decision"
	record.Reason, record.Uncertainties = answer.Reason, answer.Uncertainties
	record.Payload = &v1.ProofRecord_Decision_{Decision: decision}
	switch {
	case req.GetSelection() != nil:
		ids := req.GetSelection().ObligationIds
		if len(ids) != 1 {
			return nil, proof.ErrInvalid
		}
		// A request for a new run grants no reuse. Never turn a stale
		// observation echoed on that branch into coverage or another judgment.
		var members []string
		if answer.Action == selectionReuse {
			members = []string{answer.Observation}
		}
		choice := &v1.ProofRecord_Disposition{
			ObligationId: ids[0], SeparateSample: answer.SeparateSample,
			Action:        answer.Action,
			Reason:        answer.Reason,
			Uncertainties: answer.Uncertainties,
			Coverage: &v1.ProofRecord_Coverage{
				Kind:    observationKey,
				Basis:   answer.Basis,
				Members: members,
			},
		}
		decision.Operation = &v1.ProofRecord_Decision_Selection{
			Selection: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{choice}},
		}
	case req.GetApplicability() != nil:
		app := req.GetApplicability()
		record.State = proofOutcome(answer.Action)
		if record.State == proofMissing {
			record.Uncertainties = append(record.Uncertainties, answer.Reason)
		}
		decision.Operation = &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver:      req.Receiver,
				ObservationId: app.ObservationId,
				Applicable:    record.State,
				Coverage: &v1.ProofRecord_Coverage{
					Kind:    "member",
					Basis:   answer.Basis,
					Members: app.Required.GetMembers(),
				},
			},
		}
	case req.GetRecovery() != nil:
		rec := req.GetRecovery()
		decision.Operation = &v1.ProofRecord_Decision_Recovery{
			Recovery: &v1.ProofRecord_RecoveryDecision{
				Action:             answer.Action,
				PriorAttemptId:     rec.AttemptId,
				ExpectedGeneration: rec.Generation,
				Consumers:          rec.Consumers,
				Instructions:       answer.Reason,
			},
		}
	case req.GetReview() != nil:
		const reviewMinimum = 2
		if len(judgment.Citations) < reviewMinimum || judgment.Citations[1].GetExpectation() == nil {
			return nil, proof.ErrInvalid
		}
		pair := answer.pair(req, judgment.Citations[1].GetExpectation().GetMember())
		record.State = pair.Assertion.Outcome
		decision.Operation = &v1.ProofRecord_Decision_Review{Review: pair}
	}
	return record, nil
}

const reviewDoubtsField = "reviewUncertainties"
const applicabilityFields = "action basis"

// assessFields extend the applicability return with both verdicts. The applicability schema takes no top-level
// uncertainties, so verdict doubts have their own field and never reach coverage.
const assessFields = applicabilityFields + " " + reviewFields + " " + reviewDoubtsField

const coverageInstruction = "Compare both exact manifests, overlays, claims and witnesses for this stage. " +
	"Explain applicability to the receiver in reason and cite evidence in basis. " +
	"For any coverage gap or unresolved request uncertainty set action, execution and assertion to MISSING, " +
	"leave verdict reasons and reviewUncertainties empty. No verdict is recorded without applicability. " +
	"Only for demonstrated coverage set action SUCCEEDED. "

const assessInstruction = coverageInstruction + "Judge execution separately from the named assertion. " +
	"Give each its own outcome and reason citing evidence. An applicable run may fail, contradict or lack proof. " +
	"Reject unrelated failures, passing siblings, ambiguous reports and exit status alone. " +
	"Each reviewUncertainties entry blocks release and reuse for both verdicts without changing applicability. " +
	"Keep non-blocking caveats in the relevant explanation."

// AssessProof asks one read-only verifier whether an observation applies to the receiver and how execution and the
// cited expectation's assertion turned out. The host binds every identity. A MISSING applicability returns no verdict.
// A Task's witness or candidate is judged on its own command's report.
func (m ProofModel) AssessProof(
	ctx context.Context,
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if !assessBound(j, expectation) {
		return nil, nil, proof.ErrInvalid
	}
	if commandStage(j.Stage.Stage) && len(j.Request.Uncertainties) == 0 {
		return m.assessCommand(ctx, j, expectation)
	}
	if group := releaseGroupOf(ctx); group != nil && group.key == j.Stage && j.Stage.Stage != releaseStage {
		if !m.bound(j.Request) {
			return nil, nil, proof.ErrForbidden
		}
		v, joined := group.join(ctx, ReleaseClaim{Judgment: j, Expectation: expectation})
		if joined && !errors.Is(v.Err, errSeparateAssessment) {
			return v.Decision, v.Verdicts, v.Err
		}
	}
	question, fields := assessmentOffer(j, expectation)
	answer, err := m.ask(ctx, j, question, fields, nil, singleAssessment(j, expectation))
	if err != nil {
		return nil, nil, err
	}
	return answer.assessment(j, expectation)
}

// A matching selector is permission to compare two revisions. The producer's
// result still needs a source-level justification for every receiving witness.
func revisionQuestion(j proof.Judgment, question string) string {
	return comparisonQuestion([]ReleaseClaim{{Judgment: j}}, question)
}

func assessmentOffer(j proof.Judgment, expectation *proof.Record) (string, string) {
	if len(j.Request.Uncertainties) != 0 {
		instruction := "Compare both exact manifests, overlays, claims and witnesses. Unresolved inputs require " +
			"action MISSING. Explain the coverage gap and what would resolve it in reason. Cite the evidence in " +
			"basis. No verdict is recorded without applicability."
		return revisionQuestion(
			j,
			fmt.Sprintf("%s\nCoverage expectation %q", instruction, expectation.Id),
		), applicabilityFields
	}
	return revisionQuestion(
		j,
		fmt.Sprintf("%s\nReview expectation %q", assessInstruction, expectation.Id),
	), assessFields
}

// assessBound requires the exact cited receiver expectation for a required member, and the cited observation.
func assessBound(j proof.Judgment, expectation *proof.Record) bool {
	req := j.Request.GetRequest()
	app := req.GetApplicability()
	exp := expectation.GetExpectation()
	if app == nil || exp == nil || req.Receiver == nil || expectation.Id == "" || app.ObservationId == "" {
		return false
	}
	if exp.Member == "" || strings.TrimSpace(exp.Assertion) == "" || !proto.Equal(exp.Consumer, req.Receiver) ||
		!slices.Contains(app.GetRequired().GetMembers(), exp.Member) {
		return false
	}
	cited := slices.ContainsFunc(j.Citations, func(r *proof.Record) bool { return proto.Equal(r, expectation) })
	observed := slices.ContainsFunc(j.Citations, func(r *proof.Record) bool {
		return r.GetId() == app.ObservationId && r.GetObservation() != nil
	})
	return cited && observed
}

// Check the relationship between the two decisions after step schema validation.
// Without applicability both verdicts must be MISSING.
func (answer proofAnswer) assessed(resolved bool) bool {
	action := proofOutcome(answer.Action)
	applies := action == proofIntact && resolved
	if !applies && action != proofMissing || answer.Uncertainties != nil || answer.ReviewUncertainties == nil {
		return false
	}
	if !slices.Contains(reviewOutcomes(), answer.Execution) || !slices.Contains(reviewOutcomes(), answer.Assertion) {
		return false
	}
	if !applies {
		// Only the applicability reason survives. A coverage gap needs no verdict prose.
		return proofOutcome(answer.Execution) == proofMissing && proofOutcome(answer.Assertion) == proofMissing
	}
	texts := append(
		[]string{answer.Basis, answer.ExecutionReason, answer.AssertionReason},
		answer.ReviewUncertainties...,
	)
	return !slices.ContainsFunc(texts, func(s string) bool { return strings.TrimSpace(s) == "" })
}

func (m ProofModel) bound(req *proof.Record) bool {
	if m.Steps == nil || m.Reader == nil || req.GetRequest() == nil || m.Access.Principal.ID == "" {
		return false
	}
	return req.Actor == m.Access.Principal.ID && m.Start.Caller.Session == req.Actor &&
		req.Scope.GetChange() != "" && m.Start.Epic == req.Scope.Change
}

const claimFields = "assertion tests literal basis"

// ClaimIdentificationError reports a final verifier response
// requiring a planner decision. Transient transport errors stay resumable.
type ClaimIdentificationError struct {
	Step, Reason string
}

func (e *ClaimIdentificationError) Error() string {
	return "unresolved witness identification: " + strings.Join(strings.Fields(e.Reason), " ")
}

func (*ClaimIdentificationError) Unwrap() error { return proof.ErrUnavailable }

func (m ProofModel) claimQuestion(receiver *v1.ProofRecord_Consumer) string {
	intro := "Before running the capture"
	slot := fmt.Sprintf("slot %d", receiver.GetSlot())
	scope := "Identify only this item's contribution."
	if receiver.Slot == nil {
		slot = "across the listed items"
		scope = "Return identities with exactly one row per item, indexed from 1 in Evidence order. " +
			"Identify each contribution independently. Uncertainties block only their row."
	}
	if receiver.Slot == nil && receiver.Requirement == "" {
		intro = "Without seeing the results"
		scope += " Use the linked claims in review.assertion as context."
	}
	if receiver.Requirement != "" {
		scope += fmt.Sprintf(
			" The full Requirement %s in review.assertion gives context and may need other evidence.",
			receiver.Requirement,
		)
	}
	return fmt.Sprintf(
		`%s, identify the specific assertion for task %s version %d try %d %s.
Inspect the solution source at solution revision %s. The red receiver's scope.candidate is the task base %s. The agreement base is %s. Prior attempts and their candidate revisions are context only.
%s Derive the assertion and every required exact test and subtest name from the authorized evidence item and solution source. Give the declared output literal name=value or an empty string. Command arguments and environment settings are inputs, never output literals merely because they contain an equals sign.
Do not run the capture or infer expectations from results. No observed results are required. Execution and assertion verdicts come later.
Choose the expected basis. With test overlays, defect expects each required named test to report failure on the base and success on the solution. If compilation or an earlier command makes those named failures unreachable, explain that blocker in uncertainties. Already passing at base is "already satisfied". A "preservation" control requires separate proof of the change and cannot stand alone. Without overlays, "direct" needs a distinguishing baseline and "explicit absence" proves only the stated absence.
Explain your choice and put non-blocking caveats in reason. Leave uncertainties empty unless material unresolved ambiguity or a concrete incompatibility prevents identifying a usable witness. Each entry blocks capture. State exactly what remains unclear and what would resolve it.`,
		intro, receiver.Task,
		receiver.TaskVersion,
		receiver.TaskTry,
		slot,
		m.Start.Revision,
		receiver.Scope.GetCandidate(),
		receiver.Scope.GetBase(),
		scope,
	)
}

// The receiver stays exact for filing. The question and its replay key use
// the common scope for all items identified together.
func claimTarget(r *v1.ProofRecord_Consumer, count int) (*v1.ProofRecord_Consumer, error) {
	if count == 0 || r.GetTask() == "" || r.Slot == nil || r.TaskVersion <= 0 {
		return nil, proof.ErrInvalid
	}
	if count == 1 {
		return r, nil
	}
	if int64(r.GetSlot()) >= int64(count) || r.Requirement == "" {
		return nil, proof.ErrInvalid
	}
	group := proto.CloneOf(r)
	group.Slot = nil
	return group, nil
}

// IdentifyClaim derives expectations before discovery or execution. The caller
// supplies the authorized item and receiver, never a report or a test inventory.
func (m ProofModel) IdentifyClaim(
	ctx context.Context,
	receiver *v1.ProofRecord_Consumer,
	items []evidence.Item,
	claim string,
) (*proof.ClaimExpectation, proof.Basis, error) {
	target, err := claimTarget(receiver, len(items))
	if err != nil {
		return nil, "", err
	}
	item := items[0]
	fields, detail := claimFields, any(item)
	if len(items) > 1 {
		item = items[receiver.GetSlot()]
		fields, detail = identitiesField, items
	}
	if receiver.Requirement == "" && claim != item.Conclusion ||
		strings.TrimSpace(claim) == "" ||
		strings.TrimSpace(item.Conclusion) == "" {
		return nil, "", proof.ErrInvalid
	}
	rows, err := m.identify(ctx, target, claim, fields, detail, len(items))
	if err != nil {
		return nil, "", err
	}
	if len(rows) == 1 {
		return rows[0].expectation(receiver, item)
	}
	return rows[receiver.GetSlot()].expectation(receiver, item)
}

// ComparisonKey names a blind identification and the release attempts
// authorized to commission it.
type ComparisonKey struct {
	// Assignment identifies the question. It excludes the release attempt.
	Assignment string
	// Attempts lists the authorized release attempts from oldest to current.
	// Only an authorized retry adds one. A restart, another round or a moved
	// candidate keeps the current attempt.
	Attempts []string
}

// ReadComparisons only observes the authorized blind identification.
// Recipe discovery and launch cannot commission a missing model.
func (m ProofModel) ReadComparisons(
	ctx context.Context, key ComparisonKey, target *v1.ProofRecord_Consumer, items []evidence.Item, claim string,
) ([]proof.RecipeClaim, error) {
	m.lookupOnly = true
	return m.IdentifyComparisons(ctx, key, target, items, claim)
}

// IdentifyComparisons asks before the independent investigation sees any
// results. The first settled answer serves every later attempt. Each attempt
// commissions at most one decision and keeps reporting it if unsuccessful.
// Only a later authorized attempt asks again.
func (m ProofModel) IdentifyComparisons(
	ctx context.Context, key ComparisonKey, target *v1.ProofRecord_Consumer, items []evidence.Item, claim string,
) ([]proof.RecipeClaim, error) {
	if target.GetTask() == "" || target.Slot != nil || key.Assignment == "" || len(items) == 0 || blank(claim) ||
		len(key.Attempts) == 0 || slices.ContainsFunc(key.Attempts, blank) {
		return nil, proof.ErrInvalid
	}
	last := len(key.Attempts) - 1
	earlier := m
	earlier.lookupOnly = true
	for _, attempt := range key.Attempts[:last] {
		claims, err := earlier.attemptComparisons(ctx, key.Assignment, attempt, target, items, claim)
		if err == nil {
			return claims, nil
		}
		// A read failure or a cancelled wait says nothing about the answer.
		if !errors.Is(err, proof.ErrMissingProgress) && !unsuccessfulIdentification(err) {
			return nil, err
		}
	}
	return m.attemptComparisons(ctx, key.Assignment, key.Attempts[last], target, items, claim)
}

func unsuccessfulIdentification(err error) bool {
	if _, unresolved := errors.AsType[*ClaimIdentificationError](err); unresolved {
		return true
	}
	_, failed := errors.AsType[*WitnessStepError](err)
	return failed
}

// attemptComparisons observes or commissions the answer of one attempt. An
// unresolved answer names its step so recovery can inspect the cause.
func (m ProofModel) attemptComparisons(
	ctx context.Context, assignment, attempt string,
	target *v1.ProofRecord_Consumer, items []evidence.Item, claim string,
) ([]proof.RecipeClaim, error) {
	claims, err := m.askComparisons(ctx, assignment, attempt, target, items, claim)
	if unresolved, ok := errors.AsType[*ClaimIdentificationError](err); ok {
		return nil, fmt.Errorf("blind identification step %s in %s: %w", unresolved.Step, attempt, err)
	}
	return claims, err
}

func (m ProofModel) askComparisons(
	ctx context.Context, assignment, attempt string,
	target *v1.ProofRecord_Consumer, items []evidence.Item, claim string,
) ([]proof.RecipeClaim, error) {
	id, err := questionDigest("release comparison", assignment, attempt, m.Access.Principal, m.Start.Revision,
		m.Start.Agent, m.Start.Role, m.Start.Workspace, m.claimQuestion(target), target, items, claim)
	if err != nil {
		return nil, err
	}
	m.Start.ID = id
	rows, err := m.identify(ctx, target, claim, identitiesField, items, len(items))
	if err != nil {
		return nil, err
	}
	claims := make([]proof.RecipeClaim, len(rows))
	for i, row := range rows {
		receiver := proto.CloneOf(target)
		if int64(i) > math.MaxUint32 {
			return nil, proof.ErrInvalid
		}
		receiver.Slot = proto.Uint32(uint32(i))
		claims[i].Structured, claims[i].Basis, err = row.expectation(receiver, items[i])
		if err != nil {
			return nil, err
		}
	}
	return claims, nil
}

func (m ProofModel) identify(
	ctx context.Context, target *v1.ProofRecord_Consumer, claim, fields string, detail any, count int,
) ([]proofAnswer, error) {
	req := &proof.Record{
		Actor: m.Access.Principal.ID,
		Scope: target.Scope,
		Payload: &v1.ProofRecord_Request_{
			Request: &v1.ProofRecord_Request{
				Receiver:  target,
				Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{Assertion: claim}},
			},
		},
	}
	answer, err := m.ask(
		ctx,
		proof.Judgment{Request: req},
		m.claimQuestion(target),
		fields,
		detail,
		answerReplay{},
	)
	if err != nil {
		return nil, err
	}
	if fields != identitiesField {
		return []proofAnswer{answer}, nil
	}
	if len(answer.Identities) != count {
		return nil, &ClaimIdentificationError{Step: answer.step, Reason: "incomplete witness identities"}
	}
	rows := make([]proofAnswer, count)
	for _, row := range answer.Identities {
		if row.Index < 1 || row.Index > count || rows[row.Index-1].Reason != "" || blank(row.Reason) {
			return nil, &ClaimIdentificationError{
				Step: answer.step, Reason: "invalid or repeated witness index or missing reason",
			}
		}
		rows[row.Index-1] = row.proofAnswer
		rows[row.Index-1].step = answer.step
	}
	return rows, nil
}

func (answer proofAnswer) expectation(
	receiver *v1.ProofRecord_Consumer, item evidence.Item,
) (*proof.ClaimExpectation, proof.Basis, error) {
	data, err := json.Marshal(item)
	if err != nil {
		return nil, "", fmt.Errorf("encode authorized item: %w", err)
	}
	if gap := answer.claimGap(item); gap != "" {
		return nil, "", &ClaimIdentificationError{Step: answer.step, Reason: fmt.Sprintf(
			"task %s slot %d: %s. %s", receiver.Task, receiver.GetSlot(), gap, answer.Reason,
		)}
	}
	return &proof.ClaimExpectation{
		Receiver:   proto.CloneOf(receiver),
		ItemDigest: fmt.Sprintf("%x", sha256.Sum256(data)),
		Conclusion: item.Conclusion,
		Assertion:  answer.Assertion,
		Tests:      answer.Tests,
		Literal:    answer.Literal,
	}, proof.Basis(answer.Basis), nil
}

// The verifier judges identity. Report inconsistent declarations before
// capture. Only witness review can check the overlay and measured output.
func (answer proofAnswer) claimGap(item evidence.Item) string {
	if len(answer.Uncertainties) > 0 {
		return "uncertain witness identity: " + strings.Join(answer.Uncertainties, ", ")
	}
	if strings.TrimSpace(answer.Assertion) == "" {
		return "missing assertion"
	}
	if len(item.Tests) > 0 && len(answer.Tests) == 0 {
		return "missing exact test names for " + strings.Join(item.Tests, ", ")
	}
	for i, name := range answer.Tests {
		if strings.TrimSpace(name) == "" {
			return "empty test name"
		}
		if slices.Contains(answer.Tests[:i], name) {
			return fmt.Sprintf("duplicate test name %q", name)
		}
	}
	claim := proof.ClaimExpectation{Conclusion: item.Conclusion, Assertion: answer.Assertion, Literal: answer.Literal}
	return claim.LiteralGap()
}

func proofActions(j proof.Judgment) []string {
	req := j.Request.GetRequest()
	switch {
	case req.GetRecovery() != nil:
		return recoveryOptions(j)
	case req.GetApplicability() != nil:
		if len(j.Request.Uncertainties) != 0 {
			return []string{missingOutcome}
		}
		return []string{missingOutcome, successOutcome}
	default:
		return selectionActions(j)
	}
}

func selectionActions(j proof.Judgment) []string {
	actions := []string{selectionRun}
	if j.Exclusion != "" {
		return append(actions, string(proof.Inapplicable))
	}
	if len(selectionPriorIDs(j)) > 0 {
		actions = append(actions, selectionReuse)
	}
	return actions
}

// A shared choice must cite an eligible observation for each individual row.
func (answer proofAnswer) offeredSelection(j proof.Judgment) bool {
	if answer.Action == selectionRun {
		return true
	}
	if answer.Action == selectionReuse {
		return j.Exclusion == "" && !blank(answer.Basis) && slices.Contains(selectionPriorIDs(j), answer.Observation)
	}
	return answer.Observation == "" && slices.Contains(selectionActions(j), answer.Action)
}

const selectionInstruction = "Choose the least costly sufficient evidence for each obligation. Inspect history, failures, unique obligations, edits and resolutions. " +
	"Explain each choice in its own reason. Choose run for a new measurement. Set separateSample true for independent or uncertain measurement compatibility and explain why. " +
	"A cost or failure forecast alone does not require a separate sample. Use basis for evidence of coverage or compatibility, otherwise leave it empty. "

const reuseInstruction = "For reuse give the eligible observation ID verbatim in observation and demonstrate coverage in basis. Omit observation for other choices. "

const exclusionInstruction = "Choose inapplicable only for a measured exclusion supported by the manifest with no unresolved doubt. Explain the exclusion. For an unsettled exclusion choose run and explain the gap. "

// selectionRowDoubts tells a batch judge where doubts belong. Doubts are per row, so one row's doubt cannot reach the
// others, and every real doubt still lands on the rows it affects.
const selectionRowDoubts = " Uncertainties are per row. Put every substantive unresolved risk on each row it affects. " +
	"In particular, a risk shared by several rows goes on all of them. " +
	"Give a cost you cannot know and other non-blocking context in reason, not in uncertainties, unless material. " +
	"Any doubt rules out exclusion. Uncertain compatibility forces an independent run. " +
	"Where the evidence is compatible, you may share one observation and justify it in basis. " +
	"Fresh, independent and hidden readers and the hard floors of the request stay in force."

func selectionPriorIDs(j proof.Judgment) []string {
	ids := []string{}
	for _, record := range j.Citations {
		if record.GetObservation() != nil && record.GetId() != "" {
			ids = append(ids, record.Id)
		}
	}
	return ids
}

type selectionIndex struct {
	Index                                                    int
	Obligation, Expectation, Manifest, Recipe, Member, Phase string
	Exclusion, Fresh, Required, Always                       bool
	Risks, Prior                                             []string
}

const selectionCitations = 2 // The obligation and its expectation precede any prior observations.

// Only abbreviate IDs when every record can be recovered by the same prefix.
func selectionPrefix(js []proof.Judgment) string {
	prefix, _, found := strings.Cut(js[0].Request.GetId(), "/")
	if !found || prefix == "" {
		return ""
	}
	prefix += "/"
	for _, j := range js {
		sel := j.Request.GetRequest().GetSelection()
		if len(j.Citations) < selectionCitations {
			return ""
		}
		for _, id := range slices.Concat(sel.GetObligationIds(), sel.GetManifestIds(), []string{j.Citations[1].GetId()}) {
			if !strings.HasPrefix(id, prefix) || id == prefix {
				return ""
			}
		}
	}
	return prefix
}

// DecideSelections uses transient indexes only. The host binds each answer to
// its own immutable request, even if the model returns the rows out of order.
func (m ProofModel) DecideSelections(ctx context.Context, js []proof.Judgment) ([]*proof.Record, error) {
	if len(js) == 0 {
		return nil, proof.ErrInvalid
	}
	first := js[0].Request
	prefix := selectionPrefix(js)
	var facts strings.Builder
	rows := make([]selectionIndex, len(js))
	for i, j := range js {
		req := j.Request
		sel := req.GetRequest().GetSelection()
		if !m.bound(req) || !proto.Equal(req.Scope, first.Scope) || len(sel.GetObligationIds()) != 1 ||
			len(sel.ManifestIds) != 1 ||
			len(j.Citations) < selectionCitations {
			return nil, proof.ErrForbidden
		}
		ob := j.Citations[0].GetObligation()
		exp := j.Citations[1].GetExpectation()
		if ob == nil || exp == nil || sel.ObligationIds[0] != j.Citations[0].Id {
			return nil, proof.ErrInvalid
		}
		row := selectionIndex{
			Index:       i + 1,
			Obligation:  strings.TrimPrefix(sel.ObligationIds[0], prefix),
			Expectation: strings.TrimPrefix(j.Citations[1].Id, prefix),
			Manifest:    strings.TrimPrefix(sel.ManifestIds[0], prefix),
			Recipe:      ob.Recipe,
			Member:      exp.Member,
			Phase:       ob.Consumer.GetPhase(),
			Exclusion:   j.Exclusion != "",
			Fresh:       ob.Fresh,
			Required:    ob.Required,
			Always:      ob.Always,
			Risks:       slices.Concat(sel.Risks, req.Uncertainties),
			Prior:       selectionPriorIDs(j),
		}
		if row.Exclusion && !slices.Contains(row.Risks, j.Exclusion) {
			row.Risks = append(row.Risks, j.Exclusion)
		}
		rows[i] = row
		writeSelectionFacts(&facts, row.Index, j, ob, exp)
	}
	summary := proto.CloneOf(first)
	summary.Id, summary.RequestId, summary.Reason = "inventory", "inventory", "Select evidence per row"
	summary.Uncertainties = nil
	summary.GetRequest().Receiver = nil
	summary.GetRequest().Operation = &v1.ProofRecord_Request_Selection{Selection: &v1.ProofRecord_Selection{}}
	instruction := selectionInstruction + reuseInstruction + exclusionInstruction + selectionRevisions(js) +
		" Cover every index once. Group with index and also (e.g. 2 and [4,5]) only for identical evidence, choice, sampling, reasons and doubts. Reuse only IDs in that row's Prior. Empty Prior means no valid observation ID. Only Exclusion=true permits inapplicable."
	if prefix != "" {
		instruction += " For Obligation, Expectation and Manifest record IDs prepend " + prefix
	}
	answer, err := m.ask(
		ctx,
		proof.Judgment{Request: summary, Stage: js[0].Stage},
		instruction+selectionRowDoubts+facts.String(),
		choicesField,
		rows,
		selectionReplay(js),
	)
	if err != nil {
		return nil, err
	}
	return answer.selections(js), nil
}

// choiceRows expands a shared explanation before binding the immutable receiver.
// Missing or conflicting indices have no decision. An overlap never changes a sibling.
func (answer proofAnswer) choiceRows(count int) []*indexedChoice {
	rows := make([]*indexedChoice, count)
	seen := make([]bool, count)
	for i := range answer.Choices {
		c := &answer.Choices[i]
		for _, idx := range append([]int{c.Index}, c.Also...) {
			if idx < 1 || idx > count {
				continue
			}
			k := idx - 1
			if seen[k] {
				rows[k] = nil
				continue
			}
			seen[k] = true
			if c.Index >= 1 && c.Index <= count && strings.TrimSpace(c.Reason) != "" && c.Uncertainties != nil {
				rows[k] = c
			}
		}
	}
	return rows
}

const observationKey = "observation"

func (answer proofAnswer) selections(js []proof.Judgment) []*proof.Record {
	out := make([]*proof.Record, len(js))
	rows := answer.choiceRows(len(js))
	for i, judgment := range js {
		c := rows[i]
		if c == nil {
			continue
		}
		// The schema no longer asks for batch doubts. A legacy or malformed answer that still carries
		// them keeps the conservative path: every row it answers inherits them.
		a := proofAnswer{
			Action:        c.Action,
			Reason:        c.Reason,
			Basis:         c.Basis,
			Observation:   c.Observation,
			Uncertainties: slices.Concat(c.Uncertainties, answer.Uncertainties),
		}
		if len(answer.Uncertainties) == 0 && c.SeparateSample != nil {
			a.SeparateSample = new(*c.SeparateSample)
		}
		if !a.offeredSelection(judgment) {
			continue
		}
		if rec, err := a.decision(judgment); err == nil {
			out[i] = rec
		}
	}
	return out
}

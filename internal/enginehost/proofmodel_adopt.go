package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// answerReplay lets a finished or running verifier answer an identical question after a restart. The adopted answer
// takes the same path as a new one: the caller still checks live inputs, ownership and authority before it records
// anything. A nil usable always starts a new verifier.
type answerReplay struct {
	// judgments are the exact requests behind the question. A batch prompt shows only a summary of them.
	judgments []proof.Judgment
	// usable reports whether the caller could record this answer. Asking again after an answer it could not record
	// is a reassessment, which needs a new verifier.
	usable func(proofAnswer) bool
}

// stepReader reads stored steps. A reader without it cannot observe an earlier verifier, so each question starts one.
type stepReader interface {
	Step(ctx context.Context, id string) (store.StepRow, error)
}

func questionDigest(parts ...any) (string, error) {
	data, err := json.Marshal(parts)
	if err != nil {
		return "", fmt.Errorf("proof question: %w", err)
	}
	digest := sha256.Sum256(append([]byte("proof-question-v1\x00"), data...))
	return fmt.Sprintf("%x", digest[:16]), nil
}

// questionID names the substantive question: who asks which verifier, on which checkout, with what instructions,
// evidence, requests and citations. Snapshot and continuation tokens belong to one session and are left out.
func (m ProofModel) questionID(
	ctx context.Context, j proof.Judgment, replay answerReplay, instruction, schema string, detail []byte,
) (string, error) {
	start := m.Start
	parts := []any{
		m.Access.Principal.Kind, m.Access.Principal.ID, m.Access.Stage.Key(),
		start.Agent, start.Agents, start.Role, start.Workspace, start.Revision, start.Epic, start.Host,
		instruction, schema, detail,
	}
	encode := proto.MarshalOptions{Deterministic: true}
	for _, bound := range append([]proof.Judgment{j}, replay.judgments...) {
		parts = append(parts,
			bound.Stage.Stage, bound.Stage.Gate, bound.Stage.Key(), bound.Exclusion, bound.NoReplacement,
			bound.CommandExit, len(bound.Citations))
		for _, rec := range append([]*proof.Record{bound.Request}, bound.Citations...) {
			data, err := encode.Marshal(rec)
			if err != nil {
				return "", fmt.Errorf("proof question record: %w", err)
			}
			parts = append(parts, data)
		}
	}
	id, err := questionDigest(parts...)
	if err != nil || j.Request.GetRequest().GetSelection() == nil {
		return id, err
	}
	// A selection weighs the costs and failures known so far, so a later one makes it a new question.
	m.Access.PromptSession = id
	role, err := proof.BuildContext(ctx, m.Reader, m.Access, "proof judge", &v1.ProofsGetRequest{
		Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: j.Request.Scope.Change},
	})
	if err != nil {
		return "", fmt.Errorf("selection question: %w", err)
	}
	history, err := role.Page(ctx, "history", "", "")
	if err != nil {
		return "", fmt.Errorf("selection question costs: %w", err)
	}
	parts = []any{id}
	for _, entry := range history.GetContext().GetEntries() {
		data, encodeErr := encode.Marshal(entry)
		if encodeErr != nil {
			return "", fmt.Errorf("selection question cost: %w", encodeErr)
		}
		parts = append(parts, data)
	}
	return questionDigest(parts...)
}

// questionStep returns the verifier that already answers this question, or the id its next one starts under. An
// interrupted or failed verifier, an answer the caller could not record and a row outside this request's authority
// each stay as they are and lead to the next id. The rows themselves are the only state.
func (m ProofModel) questionStep(ctx context.Context, q proofQuestion) (string, bool, error) {
	id := q.step
	for {
		row, err := q.reader.Step(ctx, id)
		if errors.Is(err, store.ErrNoStep) {
			return id, false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("read proof judge %s: %w", id, err)
		}
		if m.matchesCommandStep(row, id) && q.answeredBy(row) {
			return id, true, nil
		}
		if id, err = questionDigest("after", id); err != nil {
			return "", false, err
		}
	}
}

// proofQuestion is the step a question is asked under. A nil reader has no earlier verifier to observe.
type proofQuestion struct {
	reader               stepReader
	usable               func(proofAnswer) bool
	step, fields, schema string
}

// answeredBy reports whether a matching row is still working on the question or holds an answer the caller can record.
func (q proofQuestion) answeredBy(row store.StepRow) bool {
	if row.End == "" {
		return true
	}
	if row.End != stepLoopEndDone || validateReturn(q.schema, json.RawMessage(row.Result)) != nil {
		return false
	}
	answer, parsed := parseProofAnswer(row.Result, q.fields)
	return parsed && q.usable(answer)
}

// question finds the verifier for a judgment and reports whether it already exists.
func (m ProofModel) question(
	ctx context.Context, j proof.Judgment, instruction, fields string, detail []byte, replay answerReplay,
) (proofQuestion, bool, error) {
	q := proofQuestion{fields: fields, usable: replay.usable}
	var existing bool
	var err error
	if m.Start.ID != "" && fields == claimFields {
		q.step, existing, err = m.witnessStep(ctx)
		return q, existing, err
	}
	reader, ok := m.Reader.(stepReader)
	if !ok || replay.usable == nil {
		q.step, err = newSessionID()
		return q, false, err
	}
	q.reader = reader
	if q.schema, err = judgmentSchema(fields, j); err != nil {
		return q, false, err
	}
	if q.step, err = m.questionID(ctx, j, replay, instruction, q.schema, detail); err != nil {
		return q, false, err
	}
	q.step, existing, err = m.questionStep(ctx, q)
	return q, existing, err
}

// startQuestion starts the verifier, or joins the one another request for this question started first.
func (m ProofModel) startQuestion(ctx context.Context, start StepStart, q proofQuestion) (string, error) {
	id, err := m.startJudge(ctx, start)
	if q.reader == nil || !errors.Is(err, ErrStepExists) {
		return id, err
	}
	joined, found, readErr := m.questionStep(ctx, q)
	if readErr != nil {
		return "", readErr
	}
	if !found {
		return "", err
	}
	return joined, nil
}

func parseProofAnswer(result, fields string) (proofAnswer, bool) {
	var answer proofAnswer
	if json.Unmarshal([]byte(result), &answer) != nil || answer.Status != verdictDone ||
		needsProofReason(fields) && blank(answer.Reason) {
		return proofAnswer{}, false
	}
	return answer, true
}

// recordable reports whether Decide's caller can file the answer to j.
func (answer proofAnswer) recordable(j proof.Judgment) bool {
	req := j.Request.GetRequest()
	switch {
	case req.GetSelection() != nil:
		if !answer.offeredSelection(j) {
			return false
		}
	case req.GetApplicability() != nil:
		covered := answer.Action == successOutcome && len(j.Request.Uncertainties) == 0 && !blank(answer.Basis)
		if !covered && answer.Action != missingOutcome {
			return false
		}
	case req.GetRecovery() != nil:
		if !slices.Contains(recoveryOptions(j), answer.Action) {
			return false
		}
	case req.GetReview() != nil:
		if !answer.reviewed() {
			return false
		}
	}
	decision, err := answer.decision(j)
	return err == nil && settledExclusion(j, decision)
}

// settledExclusion reports whether an excluded reader's answer establishes the exclusion. Any other answer is never
// filed and is due a reassessment.
func settledExclusion(j proof.Judgment, decision *proof.Record) bool {
	if j.Exclusion == "" {
		return true
	}
	choices := decision.GetDecision().GetSelection().GetDispositions()
	return len(choices) == 1 && choices[0].GetAction() == string(proof.Inapplicable) &&
		len(decision.GetUncertainties())+len(choices[0].GetUncertainties()) == 0
}

func (answer proofAnswer) reviewed() bool {
	return slices.Contains(reviewOutcomes(), answer.Execution) && slices.Contains(reviewOutcomes(), answer.Assertion) &&
		!blank(answer.ExecutionReason) && !blank(answer.AssertionReason) && answer.Uncertainties != nil
}

// reviewReplay never offers a stored proposal for an observation whose earlier proposal the engine rejected.
func reviewReplay(ctx context.Context, request *proof.Record) answerReplay {
	if issue, forced := ctx.Value(taskAssessmentKey{}).(*TaskAssessmentError); forced && issue != nil &&
		issue.Request == request.GetId() {
		return answerReplay{}
	}
	return answerReplay{usable: proofAnswer.reviewed}
}

func selectionReplay(js []proof.Judgment) answerReplay {
	return answerReplay{judgments: js, usable: func(answer proofAnswer) bool {
		for i, decision := range answer.selections(js) {
			if decision == nil || !settledExclusion(js[i], decision) {
				return false
			}
		}
		return true
	}}
}

func assessmentReplay(claims []ReleaseClaim) answerReplay {
	replay := answerReplay{judgments: make([]proof.Judgment, len(claims))}
	for i, claim := range claims {
		replay.judgments[i] = claim.Judgment
		replay.judgments[i].Citations = append(slices.Clone(claim.Judgment.Citations), claim.Expectation)
	}
	replay.usable = func(answer proofAnswer) bool {
		verdicts, err := answer.assessments(claims)
		return err == nil && !slices.ContainsFunc(verdicts, func(v ReleaseVerdict) bool { return v.Err != nil })
	}
	return replay
}

// Bind the full expectation, even when the prompt contains only a preview.
func singleAssessment(j proof.Judgment, expectation *proof.Record) answerReplay {
	return answerReplay{
		judgments: []proof.Judgment{{Request: expectation}},
		usable: func(a proofAnswer) bool {
			_, _, invalid := a.assessment(j, expectation)
			return invalid == nil
		},
	}
}

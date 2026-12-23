package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseEnding closes every release review prompt. The host's own guidance is all that can follow it.
const releaseEnding = "Evidence null"

// promptFramer reports what the host would add to a step's prompt now (see Steps.PromptFrame).
type promptFramer interface {
	PromptFrame(ctx context.Context, start StepStart) (before, after string, err error)
}

// The controller's steps and store must keep both, or releaseNames would quietly name nothing.
var (
	_ promptFramer = (*Steps)(nil)
	_ stepReader   = (*store.Store)(nil)
)

// releaseNames derives the step ids of a commissioned release review from its complete question, so a controller that
// restarts finds the decision its predecessor was given and had not yet acted on. A nil releaseNames names nothing:
// every review then takes a random id, and none is reused.
type releaseNames struct {
	reader        stepReader
	model         ProofModel
	before, after string
}

// releaseNames returns the names for this review, or nil when any part of its question cannot be identified.
func (m ProofModel) releaseNames(ctx context.Context, brief ReleaseBrief, claims []ReleaseClaim) *releaseNames {
	reader, stored := m.Reader.(stepReader)
	framer, framed := m.Steps.(promptFramer)
	if !stored || !framed || !brief.Commissioned || m.Reviewer == "" || m.Start.Revision != brief.Candidate ||
		slices.ContainsFunc(claims, func(c ReleaseClaim) bool { return c.Judgment.Stage.Key() == "" }) {
		return nil
	}
	start := m.Start
	start.Caller = store.EpicCaller{}
	before, after, err := framer.PromptFrame(ctx, start)
	if err != nil {
		return nil
	}
	return &releaseNames{reader: reader, model: m, before: before, after: after}
}

// first names the question: who asks which reviewer, on which checkout, with what instructions, agreement, authority,
// evidence, earlier findings and claims. Each claim carries its stage, whose activation pins the policy, the attempt
// and the selected candidate. The brief must already be indexed. The proof snapshot and its tokens belong to one step,
// so they are left out, and the claims' records are encoded whole, since their printed form differs between builds.
func (n *releaseNames) first(brief ReleaseBrief, claims []ReleaseClaim, schema string) (string, error) {
	m, start := n.model, n.model.Start
	parts := []any{
		"release-review", m.Access.Principal.Kind, m.Access.Principal.ID, m.Reviewer,
		start.Agent, start.Agents, start.Role, start.Workspace, start.Revision, start.Epic, start.Host, start.Task,
		n.before, n.after, releaseInstructions(brief), proofJudgeReads(brief.Change), schema, brief,
	}
	// The brief encodes only references to the captures its comparisons are checked against.
	for _, c := range brief.Comparisons {
		parts = append(parts, c.Claim, c.Before, c.After)
	}
	judgments := make([]proof.Judgment, 0, 2*len(claims))
	for _, c := range claims {
		judgments = append(judgments, c.Judgment, proof.Judgment{Request: c.Expectation})
	}
	bound, err := judgmentParts(judgments)
	if err != nil {
		return "", err
	}
	return questionDigest(append(parts, bound...)...)
}

// next is the id that follows one whose step gave no decision to act on.
func (*releaseNames) next(id string) (string, error) { return questionDigest("after", id) }

// free returns id, or the first id after it that no step holds.
func (n *releaseNames) free(ctx context.Context, id string) (string, error) {
	for {
		_, err := n.reader.Step(ctx, id)
		if errors.Is(err, store.ErrNoStep) {
			return id, nil
		}
		if err != nil {
			return "", fmt.Errorf("read release review %s: %w", id, err)
		}
		if id, err = n.next(id); err != nil {
			return "", err
		}
	}
}

// find returns the row of step when it is one of the steps the question starting at id was asked under.
func (n *releaseNames) find(ctx context.Context, id, step string) (store.StepRow, bool, error) {
	for {
		row, err := n.reader.Step(ctx, id)
		if errors.Is(err, store.ErrNoStep) {
			return store.StepRow{}, false, nil
		}
		if err != nil {
			return store.StepRow{}, false, fmt.Errorf("read release review %s: %w", id, err)
		}
		if id == step {
			return row, true, nil
		}
		if id, err = n.next(id); err != nil {
			return store.StepRow{}, false, err
		}
	}
}

// returned reports whether row is this reviewer's finished answer under schema. The stored prompt shows what the host
// really added, which can have moved between naming the question and starting its step.
func (n *releaseNames) returned(row store.StepRow, schema string) bool {
	start := n.model.Start
	return n.model.matchesCommandStep(row, row.ID) && row.Revision == start.Revision && row.Task == start.Task &&
		row.Agents == start.Agents && row.Schema == schema && row.End == stepLoopEndDone &&
		strings.HasPrefix(row.Prompt, n.before+proofPriority) && strings.HasSuffix(row.Prompt, releaseEnding+n.after) &&
		validateReturn(schema, json.RawMessage(row.Result)) == nil
}

// returnedReview answers claims from the newest release review when it asked exactly this question and returned the
// candidate to its Engineer, and nothing has recorded that return. Its own findings are among the brief's prior
// reviews by now, so the question is named without them. Every other review, including an approval, is asked again
// with those findings. The caller still rechecks live authority and evidence, as it does for a new answer.
func (m ProofModel) returnedReview(
	ctx context.Context, names *releaseNames, brief ReleaseBrief, claims []ReleaseClaim,
) ([]ReleaseVerdict, error) {
	last := len(brief.PriorReviews) - 1
	if names == nil || last < 0 {
		return nil, nil
	}
	own := brief.PriorReviews[last]
	if !own.Pending || own.Revision != brief.Candidate {
		return nil, nil
	}
	brief.PriorReviews = brief.PriorReviews[:last]
	prior := indexFindings(&brief)
	schema, err := releaseSchema(brief.Duties, len(brief.Comparisons) > 0, len(prior) > 0, brief.Commissioned)
	if err != nil {
		return nil, err
	}
	first, err := names.first(brief, claims, schema)
	if err != nil {
		return nil, err
	}
	row, found, err := names.find(ctx, first, own.Step)
	if err != nil {
		return nil, err
	}
	if !found || !names.returned(row, schema) {
		return nil, nil
	}
	return handedBack(row, brief, prior, claims), nil
}

// handedBack returns the verdicts of a stored review that returns the candidate, and nil for any other. A defective
// answer was refused when it was given, and leaves its findings to a fresh reviewer.
func handedBack(
	row store.StepRow, brief ReleaseBrief, prior []priorFinding, claims []ReleaseClaim,
) []ReleaseVerdict {
	verdicts, err := releaseVerdicts(row.ID, row.Result, brief, prior, claims)
	if err != nil || !slices.ContainsFunc(verdicts, func(v ReleaseVerdict) bool { return v.Correction != nil }) {
		return nil
	}
	return verdicts
}

// startRelease starts the review, under the names of its question when it has them. An id that a stored step or a start
// still in flight holds is passed over, so a review that is asked again is always a new one.
func (m ProofModel) startRelease(
	ctx context.Context, names *releaseNames, brief ReleaseBrief, claims []ReleaseClaim, schema string,
) (string, error) {
	id, err := newSessionID()
	if names != nil {
		id, err = names.first(brief, claims, schema)
	}
	if err != nil {
		return "", fmt.Errorf("allocate release review: %w", err)
	}
	start := m.Start
	// The Director authorizes this request in bindRelease. Only the engine awaits its result.
	start.Caller = store.EpicCaller{}
	start.ReadOnly = true
	start.Unjudged = true
	start.Schema = schema
	for {
		if names != nil {
			if id, err = names.free(ctx, id); err != nil {
				return "", err
			}
		}
		start.ID = id
		if start.Prompt, err = m.releasePrompt(ctx, id, brief, claims); err != nil {
			return "", err
		}
		started, startErr := m.Steps.Start(ctx, start)
		if startErr == nil {
			return started, nil
		}
		if names == nil || !errors.Is(startErr, ErrStepExists) {
			return "", fmt.Errorf("start release review: %w", startErr)
		}
		if id, err = names.next(id); err != nil {
			return "", err
		}
	}
}

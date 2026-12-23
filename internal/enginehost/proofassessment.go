package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// Only a joint verifier can opt in to judging several receivers together.
// The installed release reviewer and the working Director keep their own protocols.
// A Task's witness and candidate are each judged on one command's own report.
type batchAssessor interface {
	observationAssessor
	AssessProofs(context.Context, []ReleaseClaim) ([]ReleaseVerdict, error)
}

// deliverReports groups only the owners of this physical run. No other recipe
// has to finish first. As in release review, an owner that has already settled,
// detached or failed before judgment leaves the group in deliver. Each owner
// still resolves its own evidence and rechecks inputs and ownership on return.
func (driver *runDriver) deliverReports(ctx context.Context) error {
	if len(driver.work.Owners) <= 1 || len(driver.reports()) != 1 {
		return driver.deliver(ctx)
	}
	judge := driver.batchJudge(ctx)
	if judge == nil {
		return driver.deliver(ctx)
	}
	ids := ownerObligations(driver.work)
	group := newReleaseGroup(driver.auth.Access.Stage, ids, judge)
	defer group.wait()
	return driver.deliver(group.scope(ctx, ids))
}

func (driver *runDriver) batchJudge(ctx context.Context) func([]ReleaseClaim) ([]ReleaseVerdict, error) {
	key := driver.auth.Access.Stage
	model, ok := driver.host.Services.Model.(batchAssessor)
	app, installed := driver.host.Services.Application.(ProofApplicability)
	if !ok || !installed || driver.auth.Independent || driver.auth.Fresh || driver.auth.FreshnessID != "" ||
		key.Stage == releaseStage || key.Stage == fulfillmentStage || commandStage(key.Stage) ||
		!driver.canAssessTogether(app) {
		return nil
	}
	return func(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
		return model.AssessProofs(ctx, claims)
	}
}

// A selection can also cite a retained observation. Collect those comparisons
// within the receiving inventory only. Never borrow the producer's verdict.
type priorChoice struct {
	pendingSelection
	answer *proof.Record
}

func (o *offers) collectPrior(ctx context.Context, p pendingSelection, answer *proof.Record) bool {
	choices := answer.GetDecision().GetSelection().GetDispositions()
	if p.focused || p.excluded || len(choices) != 1 || !p.citesPrior(choices[0]) {
		return false
	}
	if !reuseAllowed(o.auth, o.in.Floor, p.member, choices[0], o.in.Binding.Scope.Fresh) ||
		p.driver.batchJudge(ctx) == nil {
		return false
	}
	o.addPrior(choices[0].Coverage.Members[0], priorChoice{p, answer})
	return true
}

func (o *offers) addPrior(id string, c priorChoice) {
	if o.priors == nil {
		o.priors = make(map[string][]priorChoice)
	}
	o.priors[id] = append(o.priors[id], c)
}

type priorResult struct {
	index int
	out   StageOutcome
	err   error
}

// A decision on one observation must not block a different recipe. Only
// Drive mutates the inventory of pending siblings and decides what can launch.
func (o *offers) assessPriors(ctx context.Context) {
	if len(o.priors) == 0 {
		return
	}
	done := make(chan priorResult)
	groups := make([]*releaseGroup, 0, len(o.priors))
	var count int
	for _, choices := range o.priors {
		ids := make([]string, len(choices))
		for i, c := range choices {
			ids[i] = c.member.Set.Inputs.Receiver.Obligation
		}
		group := newReleaseGroup(o.key, ids, choices[0].driver.batchJudge(ctx))
		groups = append(groups, group)
		for i, c := range choices {
			count++
			scoped := group.scope(ctx, ids[i:i+1])
			result := priorResult{index: c.index, out: o.out[c.index]}
			o.wg.Go(func() {
				if c.saved {
					result.err = o.resumeReuse(scoped, c.pendingSelection, &result.out)
				} else {
					result.err = o.d.applySelection(scoped, o.key, o.in, c.pendingSelection, c.answer, nil, &result.out)
				}
				group.leave(ids[i : i+1])
				done <- result
			})
		}
	}
	for range count {
		r := <-done
		o.out[r.index], o.errs[r.index] = r.out, r.err
		o.queue(r.index)
		o.flush(ctx, false)
	}
	for _, g := range groups {
		g.wait()
	}
}

type assessmentRow struct {
	Index                                               int
	Receiver, Source, SourceChange, Member, Expectation string
	SourceManifest, ReceiverManifest                    string
	Assertion, Witness, Artifact                        string
	Citations, Uncertainties                            []string
}

const batchQuestion = "Judge each row independently. Return exactly one claim for each index. " +
	"Read the shared observation once and inspect the exact citations for each member. " +
	"Never infer one assertion from a sibling's result. Each row's uncertainties apply to that row. " + assessInstruction

// AssessProofs binds a shared observation to separately cited expectations.
// Ambiguous indexes invalidate the batch. Once bound, a defective answer
// refuses only its own claim. Each receiver still commits independently.
func (m ProofModel) AssessProofs(ctx context.Context, claims []ReleaseClaim) ([]ReleaseVerdict, error) {
	if len(claims) == 0 {
		return nil, proof.ErrInvalid
	}
	first := claims[0].Judgment
	if len(claims) == 1 {
		d, v, err := m.AssessProof(ctx, first, claims[0].Expectation)
		if err != nil {
			return nil, err
		}
		return []ReleaseVerdict{{Decision: d, Verdicts: v}}, nil
	}
	rows, err := m.assessmentRows(claims)
	if err != nil {
		return nil, err
	}
	// The stage, scope, instructions and observation are common. Keep the
	// immutable request for each receiver in the host, as for selection.
	summary := proto.CloneOf(first.Request)
	summary.Id, summary.RequestId = "comparisons", "comparisons"
	summary.Reason += " Stage " + first.Stage.Stage + "."
	if first.Stage.Gate != "" {
		summary.Reason += " Gate " + first.Stage.Gate + "."
	}
	summary.Uncertainties = nil
	summary.GetRequest().Receiver = nil
	app := summary.GetRequest().GetApplicability()
	app.Source, app.Required, app.ReceiverManifestId = nil, nil, ""
	question := comparisonQuestion(claims, batchQuestion)
	answer, err := m.ask(
		ctx,
		proof.Judgment{Request: summary},
		question,
		claimsField,
		rows,
		assessmentReplay(claims),
	)
	if err != nil {
		return nil, err
	}
	return answer.assessments(claims)
}

// Only a mismatch found before asking can send the waiting receivers back
// to their own verifier calls. A bad answer must never trigger a second ask.
var errSeparateAssessment = errors.New("proof requests need separate assessments")

func (m ProofModel) assessmentRows(claims []ReleaseClaim) ([]assessmentRow, error) {
	first := claims[0].Judgment
	shared := first.Request.GetRequest().GetApplicability()
	rows := make([]assessmentRow, len(claims))
	seen := map[string]bool{}
	for i, c := range claims {
		j := c.Judgment
		req := j.Request
		if !m.bound(req) {
			return nil, proof.ErrForbidden
		}
		receiver := req.GetRequest().GetReceiver()
		app := req.GetRequest().GetApplicability()
		id := receiver.GetObligation()
		if !assessBound(j, c.Expectation) || id == "" || seen[id] || j.Stage.Key() == "" {
			return nil, proof.ErrInvalid
		}
		if j.Stage != first.Stage || !proto.Equal(req.Scope, first.Request.Scope) ||
			req.Reason != first.Request.Reason ||
			app.ObservationId != shared.GetObservationId() ||
			app.SourceManifestId != shared.GetSourceManifestId() ||
			!proto.Equal(app.Source.GetScope(), shared.GetSource().GetScope()) {
			return nil, errSeparateAssessment
		}
		seen[id] = true
		ids := citationIDs(j)
		slices.Sort(ids)
		rows[i] = assessmentRow{
			Index:            i + 1,
			Receiver:         receiver.ConsumerId,
			Member:           c.Expectation.GetExpectation().Member,
			Assertion:        c.Expectation.GetExpectation().Assertion,
			Witness:          c.Expectation.GetExpectation().Witness,
			Artifact:         c.Expectation.GetExpectation().Artifact,
			Expectation:      c.Expectation.Id,
			Source:           app.Source.GetConsumerId(),
			SourceChange:     app.Source.GetScope().GetChange(),
			SourceManifest:   app.SourceManifestId,
			ReceiverManifest: app.ReceiverManifestId,
			Citations:        slices.Compact(ids),
			Uncertainties:    req.Uncertainties,
		}
	}
	return rows, nil
}

func (answer proofAnswer) assessments(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
	if len(answer.Claims) != len(claims) || answer.Uncertainties != nil {
		return nil, fmt.Errorf("assessment step %s needs one answer per claim: %w", answer.step, proof.ErrInvalid)
	}
	out := make([]ReleaseVerdict, len(claims))
	seen := make([]bool, len(claims))
	for _, row := range answer.Claims {
		i := row.Index - 1
		if i < 0 || i >= len(out) || seen[i] {
			return nil, fmt.Errorf(
				"assessment step %s invalid or repeated claim %d: %w",
				answer.step,
				row.Index,
				proof.ErrInvalid,
			)
		}
		seen[i] = true
		if blank(row.Reason) {
			out[i].Err = fmt.Errorf(
				"assessment step %s claim %d lacks a reason: %w",
				answer.step,
				row.Index,
				proof.ErrInvalid,
			)
			continue
		}
		c := claims[i]
		decision, pair, err := row.answer().assessment(c.Judgment, c.Expectation)
		if err != nil {
			out[i].Err = fmt.Errorf("assessment step %s claim %d: %w", answer.step, row.Index, err)
			continue
		}
		decision.Reason += fmt.Sprintf(" Assessment step %s, claim %d.", answer.step, row.Index)
		out[i] = ReleaseVerdict{Decision: decision, Verdicts: pair}
	}
	return out, nil
}

package enginehost

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// Only a joint verifier can opt in to judging several receivers together.
// The installed release reviewer and the working Director keep their own protocols.
type batchAssessor interface {
	observationAssessor
	AssessProofs(context.Context, []ReleaseClaim) ([]ReleaseVerdict, error)
}

// deliverReports groups only the owners of this physical run. No other recipe
// has to finish first. As in release review, an owner that has already settled,
// detached or failed before judgment leaves the group in deliver. Each owner
// still resolves its own evidence and rechecks inputs and ownership on return.
func (driver *runDriver) deliverReports(ctx context.Context) error {
	key := driver.auth.Access.Stage
	model, ok := driver.host.Services.Model.(batchAssessor)
	app, installed := driver.host.Services.Application.(ProofApplicability)
	if !ok || !installed || len(driver.work.Owners) < 2 || driver.auth.Independent || driver.auth.Fresh ||
		key.Stage == releaseStage || key.Stage == fulfillmentStage || !driver.canAssessTogether(app) {
		return driver.deliver(ctx)
	}
	ids := ownerObligations(driver.work)
	group := newReleaseGroup(key, ids, func(claims []ReleaseClaim) ([]ReleaseVerdict, error) {
		return model.AssessProofs(ctx, claims)
	})
	defer group.wait()
	return driver.deliver(group.scope(ctx, ids))
}

type assessmentRow struct {
	Index                                      int
	Receiver, Member, Expectation, Observation string
	SourceManifest, ReceiverManifest           string
	Citations, Uncertainties                   []string
}

const batchQuestion = "Judge each row independently. Return exactly one claim for each index. " +
	"Read the shared observation once and inspect the exact citations for each member. " +
	"Never infer one assertion from a sibling's result. Each row's uncertainties apply to that row. " + assessInstruction

// AssessProofs binds a shared observation to separately cited expectations.
// A malformed batch grants no credit. The receiver's own ledger write remains
// the authority for a valid answer, including a refusal or failed assertion.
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
	summary.Uncertainties = nil
	summary.GetRequest().Receiver = nil
	app := summary.GetRequest().GetApplicability()
	app.Source, app.Required, app.ReceiverManifestId = nil, nil, ""
	answer, err := m.ask(ctx, proof.Judgment{Request: summary}, batchQuestion, "claims", rows)
	if err != nil {
		return nil, err
	}
	return answer.assessments(claims)
}

func (m ProofModel) assessmentRows(claims []ReleaseClaim) ([]assessmentRow, error) {
	first := claims[0].Judgment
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
		if !assessBound(j, c.Expectation) || id == "" || seen[id] || j.Stage != first.Stage || j.Stage.Key() == "" ||
			!proto.Equal(req.Scope, first.Request.Scope) || req.Reason != first.Request.Reason ||
			app.ObservationId != first.Request.GetRequest().GetApplicability().GetObservationId() {
			return nil, proof.ErrInvalid
		}
		seen[id] = true
		ids := citationIDs(j)
		slices.Sort(ids)
		rows[i] = assessmentRow{
			Index:            i + 1,
			Receiver:         receiver.ConsumerId,
			Member:           c.Expectation.GetExpectation().Member,
			Expectation:      c.Expectation.Id,
			Observation:      app.ObservationId,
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
	for _, row := range answer.Claims {
		i := row.Index - 1
		if i < 0 || i >= len(out) || out[i].Decision != nil || blank(row.Reason) {
			return nil, fmt.Errorf(
				"assessment step %s invalid or repeated claim %d: %w",
				answer.step,
				row.Index,
				proof.ErrInvalid,
			)
		}
		c := claims[i]
		decision, pair, err := row.answer().assessment(c.Judgment, c.Expectation)
		if err != nil {
			return nil, fmt.Errorf("assessment step %s claim %d: %w", answer.step, row.Index, err)
		}
		decision.Reason += fmt.Sprintf(" Assessment step %s, claim %d.", answer.step, row.Index)
		out[i] = ReleaseVerdict{Decision: decision, Verdicts: pair}
	}
	return out, nil
}

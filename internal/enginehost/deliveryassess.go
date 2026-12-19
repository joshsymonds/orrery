package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// AssessmentSection is the proof_get context through which the Design's working Director reads the fulfillment
// assessments addressed to it.
const AssessmentSection = "assessment"

// deliveryAssess is the Director's plan_decide action answering one outstanding assessment.
const deliveryAssess = "assess"

// DirectorAssessments hands the Design's working Director, in its own conversation, the joint fulfillment assessments
// a fresh verifier would otherwise answer, and returns each answer to the assessment waiting for it. Only the private
// ordinary controller installs one.
type DirectorAssessments interface {
	// Outstanding waits until something is addressed to director for contract, until collection of the delivered
	// combination current names has settled, until no collection is running for contract, or until current reports
	// the delivery no longer verifies a shipped combination, and returns what it found. It calls current again at each
	// change it waits through, and returns current's error.
	Outstanding(ctx context.Context, director, contract string, current Combination) (AssessmentPage, error)
	// Answer files director's answer to one outstanding request. A malformed answer wraps proof.ErrInvalid and leaves
	// the request outstanding. A request not addressed to director wraps proof.ErrNotFound.
	Answer(ctx context.Context, director, contract, request string, answer json.RawMessage) error
	// Refresh tells every waiting read and every question waiting on a Director that a delivery may have moved, so
	// each checks again. A committed decision calls it, since one that ends verification wakes no collection.
	Refresh()
}

// OutstandingAssessment carries the verifier's question and return schema alongside the immutable applicability
// request and its citations.
type OutstandingAssessment struct {
	Request   *proof.Record
	Citations []string
	Prompt    string
	Schema    string
}

// Combination reads, for a waiting read, the delivered combination it waits on: the delivery's current snapshot, and
// whether the delivery still verifies a shipped combination. It checks the reader's authority each time it is called.
type Combination func(ctx context.Context) (snapshot string, verifying bool, err error)

// AssessmentPage is what a read returns: questions to answer, a settled collection, or why there is none. Gap says why
// a settled collection left proof outstanding. Idle says no collection of the delivery is running or recorded since
// the controller started. Closed says the delivery stopped verifying a shipped combination while the read waited. A
// page with none of these means the combination was collected.
type AssessmentPage struct {
	Assessments []OutstandingAssessment
	Gap         string
	Idle        bool
	Closed      bool
}

const assessmentProtocol = "Each entry is a fulfillment assessment addressed to you, the Design's working Director. " +
	"Its record is the request. Its reason opens with the return schema, then the question. " +
	"Inspect the records cited in relatedKeys with proof_get at the " +
	"snapshot the question names before ruling. Answer it with plan_decide action=assess, copying contract, version, " +
	"plan and pendingSeq from plan_get, with a reason and body {\"request\": <entry key>, \"answer\": <object matching " +
	"the return schema>}. Then read this context again until it reports the collection settled."

// assessmentPage serves the assessment context. Only the working conversation of the delivery's Design reads it, in
// its own session, and only while the delivery verifies a shipped combination.
func (s *proofService) assessmentPage(
	ctx context.Context,
	access proof.Access,
	msg *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if s.assessments == nil {
		return nil, proof.ErrUnavailable
	}
	key := &v1.DeliveryGetRequest{Design: msg.GetDesign(), Change: msg.GetChange()}
	if root := msg.GetContract(); root != nil {
		key.Contract, key.Version, key.Plan = root.GetContract(), root.GetVersion(), root.GetPlan()
	}
	delivery, err := s.store.Delivery(ctx, key)
	if errors.Is(err, store.ErrNoContract) || errors.Is(err, store.ErrNoDesign) || errors.Is(err, store.ErrNoEpic) {
		return nil, proof.ErrNotFound
	}
	if err != nil {
		return nil, proof.ErrUnavailable
	}
	if authErr := s.workingDirector(ctx, access.Principal, delivery.GetDesign()); authErr != nil {
		return nil, authErr
	}
	page := &v1.ProofsGetResponse{Version: proof.Version, Context: &v1.ProofsGetResponse_ContextPage{}}
	if delivery.GetState() != store.PhaseVerifying {
		page.Context.Availability = v1.ProofRecord_OUTCOME_NOT_APPLICABLE
		page.Context.Reason = fmt.Sprintf("Delivery %s is %s, not verifying a shipped combination. Nothing is "+
			"addressed to you.", delivery.GetContract(), delivery.GetState())
		return page, nil
	}
	outstanding, err := s.assessments.Outstanding(ctx, access.Principal.ID, delivery.GetContract(),
		s.liveCombination(access.Principal, delivery))
	if errors.Is(err, proof.ErrForbidden) {
		return nil, proof.ErrForbidden
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s", proof.ErrUnavailable, err.Error())
	}
	return assessmentResponse(page, delivery, outstanding), nil
}

func assessmentResponse(
	page *v1.ProofsGetResponse,
	delivery *v1.DeliveryRecord,
	outstanding AssessmentPage,
) *v1.ProofsGetResponse {
	switch {
	case outstanding.Closed:
		page.Context.Availability = v1.ProofRecord_OUTCOME_NOT_APPLICABLE
		page.Context.Reason = fmt.Sprintf("Delivery %s stopped verifying the shipped combination while you waited. "+
			"Nothing is addressed to you. Read plan_get by contract for its state.", delivery.GetContract())
	case outstanding.Idle:
		page.Context.Availability = v1.ProofRecord_OUTCOME_UNAVAILABLE
		page.Context.Reason = fmt.Sprintf("No collection of delivery %s is running, and nothing is addressed to you. "+
			"Read the delivered proof with plan_get by contract. You are woken when an assessment is addressed to you.",
			delivery.GetContract())
	case len(outstanding.Assessments) > 0:
		page.Context.Availability = v1.ProofRecord_OUTCOME_PENDING
		page.Context.Reason = assessmentProtocol
		for _, a := range outstanding.Assessments {
			page.Context.Entries = append(page.Context.Entries, &v1.ProofsGetResponse_Entry{
				Key:          a.Request.GetId(),
				Consumer:     proto.CloneOf(a.Request.GetRequest().GetReceiver()),
				Availability: v1.ProofRecord_OUTCOME_PENDING,
				Reason:       "Return schema " + a.Schema + "\n" + a.Prompt,
				RelatedKeys:  a.Citations,
				Fact:         &v1.ProofsGetResponse_Entry_Record{Record: proto.CloneOf(a.Request)},
			})
		}
	case outstanding.Gap != "":
		page.Context.Availability = v1.ProofRecord_OUTCOME_UNAVAILABLE
		page.Context.Reason = "Collection settled with proof outstanding: " + outstanding.Gap +
			". Read the delivered proof with plan_get and decide whether to judge, repair evidence or plan work."
	default:
		page.Context.Availability = v1.ProofRecord_OUTCOME_SUCCEEDED
		page.Context.Reason = "Collection settled with nothing outstanding. Read the delivered proof with plan_get " +
			"part requirement and judge the combined result."
	}
	return page
}

// liveCombination is the combination a read by principal waits on. Its first look is the delivery the read was admitted
// with. Each later look, after a wait, checks again that principal is the Design's working Director and reads the
// delivery afresh, so a read follows a combination that moved and ends when its reader loses authority.
func (s *proofService) liveCombination(principal proof.Principal, admitted *v1.DeliveryRecord) Combination {
	first := true
	return func(ctx context.Context) (string, bool, error) {
		if first {
			first = false
			return admitted.GetSnapshot(), admitted.GetState() == store.PhaseVerifying, nil
		}
		if err := s.workingDirector(ctx, principal, admitted.GetDesign()); err != nil {
			return "", false, err
		}
		current, err := s.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: admitted.GetContract()})
		if err != nil {
			return "", false, fmt.Errorf("read delivery %s: %w", admitted.GetContract(), err)
		}
		return current.GetSnapshot(), current.GetState() == store.PhaseVerifying, nil
	}
}

// workingDirector admits only the Design's working conversation, reading in its own session.
func (s *proofService) workingDirector(ctx context.Context, principal proof.Principal, design string) error {
	if principal.Kind != contractBySession || principal.ID == "" || design == "" {
		return proof.ErrForbidden
	}
	director, err := s.store.DesignConversation(ctx, design)
	if err != nil {
		return proof.ErrUnavailable
	}
	if director != principal.ID {
		return proof.ErrForbidden
	}
	maker, err := s.store.CallerMaker(ctx, store.EpicCaller{Session: principal.ID})
	if err != nil {
		return proof.ErrUnavailable
	}
	if maker.By != store.MakerConversation {
		return proof.ErrForbidden
	}
	return nil
}

type assessBody struct {
	Request string          `json:"request"`
	Answer  json.RawMessage `json:"answer"`
}

// assess hands the working Director's answer to the waiting assessment. The answer is filed in the proof ledger with
// the joint judgment it completes, never as a decision on the agreement.
func (s *deliveryService) assess(
	ctx context.Context,
	msg *v1.DeliveryDecideRequest,
	director string,
	current *v1.DeliveryRecord,
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	if s.assessments == nil {
		return nil, refuseEpic(connect.CodeUnavailable, "this controller addresses no fulfillment assessments to the "+
			"Director; judge the delivered proof with action judge")
	}
	var body assessBody
	decoder := json.NewDecoder(strings.NewReader(msg.GetBody()))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&body)
	if err == nil && decoder.More() {
		err = errors.New("one object only")
	}
	object := bytes.HasPrefix(bytes.TrimSpace(body.Answer), []byte("{"))
	if err == nil && (strings.TrimSpace(body.Request) == "" || !object) {
		err = errors.New("give the entry key as request and the answer object")
	}
	if err != nil {
		return nil, refuseEpic(connect.CodeInvalidArgument, "body: "+err.Error()+
			`; send {"request": <entry key>, "answer": <object matching the return schema>}`)
	}
	if err = s.assessments.Answer(ctx, director, current.GetContract(), body.Request, body.Answer); err != nil {
		return nil, assessError(err)
	}
	record, err := s.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: current.GetContract()})
	if err != nil {
		return nil, deliveryError(err)
	}
	return connect.NewResponse(&v1.DeliveryDecideResponse{Record: record}), nil
}

func assessError(err error) error {
	switch {
	case errors.Is(err, proof.ErrNotFound):
		return refuseEpic(connect.CodeNotFound, err.Error()+"; read proof_get context=assessment again")
	case errors.Is(err, proof.ErrInvalid):
		return refuseEpic(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, proof.ErrForbidden):
		return refuseEpic(connect.CodePermissionDenied, err.Error())
	case errors.Is(err, proof.ErrConflict):
		return refuseEpic(connect.CodeAlreadyExists, err.Error())
	default:
		return refuseEpic(connect.CodeUnavailable, err.Error())
	}
}

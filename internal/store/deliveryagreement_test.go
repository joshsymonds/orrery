package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	agreementID   = "example-project/ledger"
	agreementBody = `{"id":"example-project/ledger","title":"Ledger","repository":"/work/ledger","care":"serious",
		"requirements":[{"id":"R1","text":"Show every transaction."}]}`
	agreementCorrection = `{"id":"example-project/ledger","title":"Ledger report","repository":"/work/ledger","care":"serious",
		"requirements":[{"id":"R1","text":"Show each transaction exactly once."}]}`
)

func agreementProposal() ContractVersion {
	return ContractVersion{
		Repository: "/work/ledger", Title: "Ledger", Body: agreementBody, Care: "serious", Writer: "author", At: 1,
		Decisions: []ContractDecision{{ID: "D1", Question: "Which account?", Answer: "Joint", Row: "R1"}},
	}
}

func readAgreement(t *testing.T, s *Store) ContractRecord {
	t.Helper()
	record, err := s.Contract(t.Context(), agreementID)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// Exercise the agreement half of the delivery transaction independently of the Change runner.
func writeAgreement(t *testing.T, s *Store, req *v1.DeliveryDecideRequest, actor, session string) error {
	t.Helper()
	ctx := t.Context()
	current := &v1.DeliveryRecord{Contract: agreementID, Version: req.GetVersion()}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		return applyDeliveryAgreement(
			ctx,
			db,
			req,
			current,
			actor,
			session,
			time.Unix(10+req.GetVersion(), 0),
			emptyDeliveryStage,
		)
	})
}

func TestDeliveryAgreementFreezesOwnerTextAndDecisionsAcrossRevisions(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	if err := s.ProposeContract(t.Context(), agreementID, agreementProposal()); err != nil {
		t.Fatal(err)
	}
	begin := &v1.DeliveryDecideRequest{Contract: agreementID, Version: 1, Action: "begin", Reason: "Build this report."}
	if err := writeAgreement(t, s, begin, "owner", ""); err != nil {
		t.Fatal(err)
	}
	owner := readAgreement(t, s)
	if owner.State != ContractAccepted || len(owner.States) != 2 ||
		owner.States[1].Maker.Kind != StageMakerOwnerServe ||
		owner.States[1].Words != begin.GetReason() ||
		owner.States[1].Version != 1 {
		t.Fatalf("initial acceptance = %+v", owner.States)
	}
	correction := &v1.DeliveryDecideRequest{
		Contract: agreementID, Version: 1, Action: "revise", Reason: "Clarify the existing uniqueness guarantee.",
		Body: agreementCorrection,
	}
	if err := writeAgreement(t, s, correction, "orchestrator", "orchestrator-step"); err != nil {
		t.Fatal(err)
	}
	changed := readAgreement(t, s)
	if changed.State != ContractAccepted || changed.Version != 2 || len(changed.States) != 3 ||
		!reflect.DeepEqual(
			owner.States,
			changed.States[:2],
		) || !reflect.DeepEqual(owner.Versions, changed.Versions[:1]) {
		t.Fatalf("owner history changed: %+v", changed)
	}
	revision, state := changed.Versions[1], changed.States[2]
	if !reflect.DeepEqual(revision.Decisions, owner.Versions[0].Decisions) || revision.Body != agreementCorrection ||
		revision.Title != "Ledger report" || revision.Writer != "orchestrator-step" || revision.Words != correction.GetReason() ||
		!slices.Equal(
			revision.ChangedRows,
			[]string{"R1"},
		) || !slices.Equal(revision.ChangedSections, []string{"title", "requirements"}) {
		t.Fatalf("revision = %+v", revision)
	}
	if state.Maker.Kind != StageMakerConversation || state.Maker.Reason != correction.GetReason() ||
		state.Maker.Quote != "" ||
		state.Session != revision.Writer ||
		state.At != revision.At ||
		state.Version != revision.Version {
		t.Fatalf("autonomous acceptance = %+v", state)
	}
	settlement := &v1.DeliveryDecideRequest{Contract: agreementID, Version: 2, Action: "accept", Body: agreementBody,
		Reason: "Go back to the first wording."}
	if err := writeAgreement(t, s, settlement, "owner", ""); err != nil {
		t.Fatal(err)
	}
	settled := readAgreement(t, s)
	if settled.Version != 3 || len(settled.States) != 4 ||
		settled.States[3].Maker.Kind != StageMakerOwnerServe || settled.States[3].Session != "" ||
		settled.States[3].Maker.Quote != "" || settled.States[3].Words != settlement.GetReason() ||
		settled.Versions[2].Body != agreementBody ||
		!reflect.DeepEqual(settled.Versions[:2], changed.Versions) ||
		!reflect.DeepEqual(settled.States[:3], changed.States) {
		t.Fatalf("owner settlement = %+v", settled)
	}
}

func TestDeliveryAgreementRefusesUnansweredOrUnpublishedWork(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	proposal := agreementProposal()
	proposal.Decisions[0].Answer = ""
	if err := s.ProposeContract(t.Context(), agreementID, proposal); err != nil {
		t.Fatal(err)
	}
	begin := &v1.DeliveryDecideRequest{Contract: agreementID, Version: 1, Action: "begin", Reason: "Build this report."}
	if err := writeAgreement(t, s, begin, "owner", ""); !errors.Is(err, ErrOpenDecisions) {
		t.Fatalf("begin with D1 open = %v", err)
	}
	if _, err := s.AnswerContractDecision(t.Context(), ContractAnswer{
		Contract: agreementID, Decision: "D1", Answer: "Joint", At: 2,
	}); err != nil {
		t.Fatal(err)
	}
	begin.Version = 2
	write, design, err := s.WriteContractRow(t.Context(), ContractRowChange{
		Contract: agreementID, Row: "R1", Session: "author", At: 3, Action: RowActionWrite,
	}, func(current ContractBody) (ContractBody, error) {
		current.Body = agreementCorrection
		return current, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if design != agreementID || write.Contract != agreementID || write.Version != begin.Version || write.Row != "R1" {
		t.Fatalf("unpublished edit targeted the wrong agreement: %s, %+v", design, write)
	}
	if beginErr := writeAgreement(t, s, begin, "owner", ""); beginErr == nil {
		t.Fatal("accepted over a working copy")
	}
	if got := readAgreement(t, s); got.State != ContractProposed || len(got.States) != 1 || got.Version != 2 {
		t.Fatalf("refusal changed agreement: %+v", got)
	}
}

// seedAgreementAcceptance stores an acceptance in a pre-Plan fixture, before the binding table exists.
func seedAgreementAcceptance(t *testing.T, s *Store, id string, change ContractChange) {
	t.Helper()
	ctx := t.Context()
	err := s.write(ctx, func(q *sqlcgen.Queries) error {
		listing, err := readContractListing(ctx, q, id)
		if err != nil {
			return err
		}
		return acceptContract(ctx, q, listing, change)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryAgreementDoesNotReplacePartiallyAcceptedDesign(t *testing.T) {
	t.Parallel()
	s, provider := storeAtVersion(t, 235)
	ctx := t.Context()
	if err := s.CreateDesign(
		ctx,
		Design{ID: graphDesignID, Title: "Joined result", Conversation: "writer", Created: time.Unix(100, 0)},
	); err != nil {
		t.Fatal(err)
	}
	if err := s.ProposeContractInDesign(ctx, graphDesignID, graphContractID, ContractVersion{
		Title: "Joined result", Writer: "writer", Body: graphAgreement, At: 101,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptContract(ctx, graphContractID, ContractChange{
		Maker: StageMaker{Kind: StageMakerOwnerServe}, At: 109, Words: "Only the shared interface.",
	}); err != nil {
		t.Fatal(err)
	}
	sibling := agreementProposal()
	sibling.Writer = "writer"
	if err := s.ProposeContractInDesign(ctx, graphDesignID, agreementID, sibling); err != nil {
		t.Fatal(err)
	}
	before, err := s.Design(ctx, graphDesignID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Delivery(ctx, &v1.DeliveryGetRequest{Design: graphDesignID}); err == nil {
		t.Fatal("silently promoted one historical member over the others")
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	err = s.ProposeContractInDesign(ctx, graphDesignID, "example-project/combined", sibling)
	if !errors.Is(err, ErrDesignAgreement) {
		t.Fatalf("proposed another agreement into a partly accepted design: %v", err)
	}
	if _, err = s.DecideDelivery(
		ctx,
		graphProposal(),
		"director",
		"writer",
		time.Unix(110, 0),
		nil,
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("bound a Plan to one member of a partially accepted design")
	}
	if got, readErr := s.Design(ctx, graphDesignID); readErr != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("replaced historical members: %+v, %v", got, readErr)
	}
	for id, expected := range map[string]int64{graphContractID: 1, agreementID: 0} {
		if got := getGraph(
			t,
			s,
			&v1.DeliveryGetRequest{Contract: id},
		); got.OwnerVersion != expected ||
			got.Plan != nil {
			t.Fatalf("invented history for %s: %v", id, got)
		}
	}
}

func TestDeliveryAgreementDraftReservesDesignAcrossWritePaths(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	if err := s.CreateDesign(ctx, Design{
		ID: graphDesignID, Title: "Joined result", Conversation: "writer", Created: time.Unix(100, 0), Delivery: true,
	}); err != nil {
		t.Fatal(err)
	}
	draft := ContractDraft{ID: graphContractID, Design: graphDesignID, Writer: "writer", Body: graphAgreement,
		Created: time.Unix(101, 0), Updated: time.Unix(101, 0)}
	if err := s.DraftContract(ctx, draft); err != nil {
		t.Fatal(err)
	}
	other := agreementProposal()
	other.Writer = "writer"
	err := s.ProposeContractInDesign(ctx, graphDesignID, agreementID, other)
	if !errors.Is(err, ErrDesignAgreement) {
		t.Fatalf("proposed beside another draft: %v", err)
	}
	_, _, err = s.WriteContractRow(ctx, ContractRowChange{
		Contract: agreementID, Design: graphDesignID, Session: "writer", Action: RowActionWrite, Row: "R1", At: 103,
	}, func(_ ContractBody) (ContractBody, error) { return ContractBody{Body: agreementBody}, nil })
	if !errors.Is(err, ErrDesignAgreement) {
		t.Fatalf("row started a sibling draft: %v", err)
	}
	if err = s.ProposeContractInDesign(ctx, graphDesignID, graphContractID, ContractVersion{
		Writer: "writer", Title: "Joined result", Body: graphAgreement, At: 104,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ContractDraft(ctx, graphContractID); !errors.Is(err, ErrNoDraft) {
		t.Fatalf("draft not promoted: %v", err)
	}
}

func emptyDeliveryStage(context.Context, string, []string) (AcceptedOpen, error) {
	return AcceptedOpen{}, nil
}

func TestDeliveryBeginChecksStageUnderWriterLock(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: plan.Revision,
		Action: deliveryBegin, Reason: "Build as drawn."}
	blocked := errors.New("new open question")
	check := func(ctx context.Context, id string, accepting []string) (AcceptedOpen, error) {
		if s.db.Stats().InUse != 1 || id != graphContractID || len(accepting) != 0 {
			t.Errorf("stage checked outside the write or against a different proposal: %s, %v", id, accepting)
		}
		if _, err := s.DesignQuestions(ctx, graphDesignID); err != nil {
			return AcceptedOpen{}, err
		}
		return AcceptedOpen{}, blocked
	}
	_, err := s.DecideDelivery(
		t.Context(),
		begin,
		MakerOwner,
		"",
		steerTellAt(),
		executionRows(t, plan.Changes...),
		check,
	)
	if !errors.Is(err, blocked) {
		t.Fatalf("Begin bypassed the pending question: %v", err)
	}
	if got := getGraph(
		t,
		s,
		&v1.DeliveryGetRequest{Contract: graphContractID},
	); got.State != ContractProposed ||
		got.AcceptedPlan != 0 {
		t.Fatalf("failed stage check activated delivery: %v", got)
	}
}

func TestDeliveryAgreementBeginRecordsAcceptedOpenAtomically(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	ctx := t.Context()
	question, err := s.AskDesignQuestion(ctx, DesignQuestion{
		Design: graphDesignID, Contract: graphContractID, Text: "Known issue?", Asked: time.Unix(101, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: plan.Revision, Action: "begin",
		Reason: "Proceed with this issue open.", Accepting: []string{"Q1", "discovery"}}
	if _, err = s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		time.Unix(103, 0),
		executionRows(t, plan.Changes...),
		emptyDeliveryStage,
	); err == nil {
		t.Fatal("accepted unchecked exception ids")
	}
	open := func(context.Context, string, []string) (AcceptedOpen, error) {
		return AcceptedOpen{Design: graphDesignID, Questions: []int64{question.Seq}, Discovery: true}, nil
	}
	if _, err = s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		time.Unix(103, 0),
		executionRows(t, plan.Changes[0]),
		open,
	); err == nil {
		t.Fatal("began with missing executions")
	}
	if got, readErr := s.DesignQuestions(ctx, graphDesignID); readErr != nil || len(got) != 1 || got[0].ClosedBy != "" {
		t.Fatalf("failed start closed the question: %+v, %v", got, readErr)
	}
	if _, err = s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		time.Unix(104, 0),
		executionRows(t, plan.Changes...),
		open,
	); err != nil {
		t.Fatal(err)
	}
	if got, readErr := s.DesignQuestions(ctx, graphDesignID); readErr != nil || len(got) != 1 ||
		got[0].ClosedBy != QuestionClosedByAccept || got[0].Answer != begin.Reason {
		t.Fatalf("accepted-open question: %+v, %v", got, readErr)
	}
	got, err := s.Contract(ctx, graphContractID)
	if err != nil || len(got.States) != 2 || !got.States[1].Open.Discovery ||
		!slices.Equal(got.States[1].Open.Questions, []int64{question.Seq}) {
		t.Fatalf("accepted-open agreement: %+v, %v", got, err)
	}
}

func TestDeliveryAgreementBindingRefusesSiblingProposal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	decideGraph(t, s, graphProposal())
	if err := s.AcceptContract(
		ctx,
		graphContractID,
		ContractChange{Words: "Skip the Plan", At: 102},
	); !errors.Is(
		err,
		ErrDeliveryBeginRequired,
	) {
		t.Fatalf("direct accept bypassed a proposed Plan: %v", err)
	}
	sibling := agreementProposal()
	sibling.Writer = "writer"
	err := s.ProposeContractInDesign(ctx, graphDesignID, agreementID, sibling)
	if !errors.Is(err, ErrDesignAgreement) {
		t.Fatalf("second agreement: %v, want ErrDesignAgreement", err)
	}
	if _, err = s.Contract(ctx, agreementID); !errors.Is(err, ErrNoContract) {
		t.Fatalf("refusal stored contract: %v", err)
	}
	if got := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID}); got.GetContract() != graphContractID {
		t.Fatalf("delivery lost its agreement: %v", got)
	}
}

func TestDeliveryAgreementCannotBeSetAsideUnderRunningChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := graphStore(t)
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: plan.Revision, Action: "begin", Reason: "Build both as shown.",
	}
	if _, err := s.DecideDelivery(
		ctx,
		begin,
		"owner",
		"",
		time.Unix(110, 0),
		executionRows(t, plan.Changes...),
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAsideContract(ctx, graphContractID, ContractChange{At: 111}); !errors.Is(err, ErrContractDelivery) {
		t.Fatalf("SetAsideContract with work running: %v, want ErrContractDelivery", err)
	}
	if got, err := s.Contract(
		ctx,
		graphContractID,
	); err != nil || got.State != ContractAccepted ||
		len(got.States) != 2 {
		t.Fatalf("execution lost its agreement: %+v, %v", got, err)
	}
}

func TestDeliveryAgreementOwnerQuoteCannotAuthorizeAWorkingSession(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	plan := decideGraph(t, s, graphProposal()).GetPlan()
	begin := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: plan.Revision,
		Action: "begin", Reason: "Start both.", Quote: "I approve."}
	_, err := s.DecideDelivery(t.Context(), begin, "owner", "writer", time.Unix(110, 0),
		executionRows(t, plan.Changes...), emptyDeliveryStage)
	if !errors.Is(err, ErrDeliveryAuthority) {
		t.Fatalf("acceptance by quoted session: %v, want ErrDeliveryAuthority", err)
	}
	if got, readErr := s.Contract(
		t.Context(),
		graphContractID,
	); readErr != nil || got.State != ContractProposed ||
		len(got.States) != 1 {
		t.Fatalf("refused quotation changed the agreement: %+v, %v", got, readErr)
	}
}

func TestDeliveryAgreementHistoricalOwnerQuoteSurvivesBegin(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	if err := s.ProposeContract(t.Context(), agreementID, agreementProposal()); err != nil {
		t.Fatal(err)
	}
	maker := StageMaker{Kind: StageMakerOwnerConversation, Quote: "Build the original report."}
	seedAgreementAcceptance(
		t,
		s,
		agreementID,
		ContractChange{Session: "author", At: 3, Base: "original", Words: "Report approved.", Maker: maker},
	)
	before := readAgreement(t, s)
	begin := &v1.DeliveryDecideRequest{Contract: agreementID, Version: 1, Action: "begin", Reason: "Begin work."}
	if err := writeAgreement(t, s, begin, "owner", ""); err != nil {
		t.Fatal(err)
	}
	if got := readAgreement(
		t,
		s,
	); len(got.States) != 2 || got.States[1].Maker != maker ||
		!reflect.DeepEqual(got, before) {
		t.Fatalf("begin lost a historical owner quotation: %+v", got)
	}
}

func TestDeliveryAgreementExistingAcceptanceIsUnchangedByBegin(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	if err := s.ProposeContract(t.Context(), agreementID, agreementProposal()); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptContract(t.Context(), agreementID, ContractChange{
		At: 3, Base: "main-tip", Words: "Build it.", Maker: StageMaker{Kind: StageMakerOwnerServe},
	}); err != nil {
		t.Fatal(err)
	}
	owner := readAgreement(t, s)
	begin := &v1.DeliveryDecideRequest{Contract: agreementID, Version: 1, Action: "begin", Reason: "Begin work."}
	if err := writeAgreement(t, s, begin, "owner", ""); err != nil {
		t.Fatal(err)
	}
	if got := readAgreement(t, s); !reflect.DeepEqual(got, owner) {
		t.Fatalf("begin replaced the actual acceptance: %+v", got)
	}
}

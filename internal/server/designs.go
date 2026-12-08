package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/store"
)

// designNotFound is the fixed message for a Get of an id no design holds.
const designNotFound = "design not found"

// designStoreUnavailable is the fixed message for a design read the store cannot answer.
const designStoreUnavailable = "design store unavailable"

// designStageUnavailable is the fixed message for a design answer when serve has no stage command client.
const designStageUnavailable = "design stage service unavailable"

// designsServer answers orrery.v1.Designs. List and Get read the store reader. A nil reader answers them unavailable.
// Answer forwards to stage with no caller headers, so orreryd records the owner as the maker, and answers the answer
// orreryd stored. Dispose forwards the owner's disposition of a ledger item to stage, as the owner through serve, with
// no caller headers, and answers the item orreryd stored. Say forwards to stage with no caller headers, and answers the
// thread line orreryd stored. Continue forwards to stage with no caller headers, and answers the design read from the
// reader with the session orreryd names. A nil stage answers Answer, Dispose, Say and Continue unavailable. Each
// forwarded call runs under timeout and is retried only while rpcretry.NeverConnected accepts its error, as the
// contract commands are.
type designsServer struct {
	orreryv1connect.UnimplementedDesignsHandler
	reader  *store.Reader
	stage   enginev1connect.StageClient
	timeout time.Duration
	clock   rpcretry.Clock
}

// Answer forwards the owner's answer to a question of a design to orreryd, as the owner through serve, with the place
// the answer was given at, and answers the answer orreryd stored.
func (d designsServer) Answer(
	ctx context.Context,
	req *connect.Request[orreryv1.DesignsAnswerRequest],
) (*connect.Response[orreryv1.DesignsAnswerResponse], error) {
	design, question, answer, accept := req.Msg.GetDesign(), req.Msg.GetQuestion(), req.Msg.GetAnswer(),
		req.Msg.GetAccept()
	var reply *connect.Response[enginev1.StageAnswerResponse]
	err := d.forwardStage(ctx, func(ctx context.Context, stage enginev1connect.StageClient) error {
		var err error
		reply, err = stage.Answer(ctx, connect.NewRequest(&enginev1.StageAnswerRequest{
			Design: design, Question: question, Answer: answer, Accept: accept, Place: req.Msg.GetPlace(),
			Maker: &enginev1.StageMaker{Kind: store.StageMakerOwnerServe},
		}))
		return wrapEngine("answer", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.DesignsAnswerResponse{
		Answer: reply.Msg.GetQuestion().GetAnswer(),
	}), nil
}

// Dispose forwards the owner's disposition of a ledger item of a design to orreryd, as the owner through serve, with
// the design, item, disposition, reason and boundary the request gives, and answers the item orreryd stored.
func (d designsServer) Dispose(
	ctx context.Context,
	req *connect.Request[orreryv1.DesignsDisposeRequest],
) (*connect.Response[orreryv1.DesignsDisposeResponse], error) {
	var reply *connect.Response[enginev1.DisposeResponse]
	err := d.forwardStage(ctx, func(ctx context.Context, stage enginev1connect.StageClient) error {
		var err error
		reply, err = stage.Dispose(ctx, connect.NewRequest(&enginev1.DisposeRequest{
			Design: req.Msg.GetDesign(), Item: req.Msg.GetItem(), Disposition: req.Msg.GetDisposition(),
			Reason: req.Msg.GetReason(), Boundary: req.Msg.GetBoundary(),
			Maker: &enginev1.StageMaker{Kind: store.StageMakerOwnerServe},
		}))
		return wrapEngine("dispose", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.DesignsDisposeResponse{
		Item: designLedgerMessages([]*enginev1.StageLedgerItem{reply.Msg.GetItem()})[0],
	}), nil
}

// Say forwards the owner's words in an open question's thread to orreryd, as the owner through serve, and answers the
// thread line orreryd stored. The question stays open.
func (d designsServer) Say(
	ctx context.Context,
	req *connect.Request[orreryv1.DesignsSayRequest],
) (*connect.Response[orreryv1.DesignsSayResponse], error) {
	var reply *connect.Response[enginev1.StageSayResponse]
	err := d.forwardStage(ctx, func(ctx context.Context, stage enginev1connect.StageClient) error {
		var err error
		reply, err = stage.Say(ctx, connect.NewRequest(&enginev1.StageSayRequest{
			Design: req.Msg.GetDesign(), Question: req.Msg.GetQuestion(), Words: req.Msg.GetWords(),
			Place: req.Msg.GetPlace(),
		}))
		return wrapEngine("say", err)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&orreryv1.DesignsSayResponse{
		Line: designThreadLineMessage(reply.Msg.GetLine()),
	}), nil
}

// Begin answers unimplemented until magnum-contract-stage fills it in.
func (d designsServer) Begin(
	_ context.Context,
	_ *connect.Request[orreryv1.DesignsBeginRequest],
) (*connect.Response[orreryv1.DesignsBeginResponse], error) {
	return nil, magnumUnfilled("Designs.Begin", magnumContractStageEpic)
}

// designThreadLineMessage converts a line of a question's thread that orreryd logged to its DesignLogLine, with its
// maker, session, words and place.
func designThreadLineMessage(line *enginev1.StageLogLine) *orreryv1.DesignLogLine {
	return &orreryv1.DesignLogLine{
		Seq:     line.GetSeq(),
		Time:    line.GetAt(),
		Maker:   designRecordMaker(line.GetMaker()),
		Session: line.GetSession(),
		What:    line.GetWhat(),
		Ids:     line.GetIds(),
		Words:   line.GetWords(),
		Place:   line.GetPlace(),
	}
}

// Continue forwards the continuation of a design's stage to orreryd, and answers the design read from the reader with
// the session orreryd names as continuing the stage.
func (d designsServer) Continue(
	ctx context.Context,
	req *connect.Request[orreryv1.DesignsContinueRequest],
) (*connect.Response[orreryv1.DesignsContinueResponse], error) {
	id := req.Msg.GetId()
	var reply *connect.Response[enginev1.ContinueDesignResponse]
	err := d.forwardStage(ctx, func(ctx context.Context, stage enginev1connect.StageClient) error {
		var err error
		reply, err = stage.ContinueDesign(ctx, connect.NewRequest(&enginev1.ContinueDesignRequest{Design: id}))
		return wrapEngine("continue", err)
	})
	if err != nil {
		return nil, err
	}
	if d.reader == nil {
		return nil, listError(connect.CodeUnavailable, designStoreUnavailable)
	}
	record, err := d.reader.Design(ctx, id)
	if errors.Is(err, store.ErrNoDesign) {
		return nil, listError(connect.CodeNotFound, designNotFound)
	}
	if err != nil {
		return nil, designReadError(err, "read design")
	}
	return connect.NewResponse(&orreryv1.DesignsContinueResponse{
		Design:  designMessage(record),
		Session: reply.Msg.GetSession(),
	}), nil
}

// forwardStage calls the stage client under the server's timeout and retry rules. A nil stage client answers
// unavailable, and an engine error answers as the control forwards do.
func (d designsServer) forwardStage(
	ctx context.Context,
	call func(context.Context, enginev1connect.StageClient) error,
) error {
	if d.stage == nil {
		return listError(connect.CodeUnavailable, designStageUnavailable)
	}
	err := retryUnder(ctx, d.clock, d.timeout, rpcretry.NeverConnected, func(ctx context.Context) error {
		return call(ctx, d.stage)
	})
	if err != nil {
		return translateError(err)
	}
	return nil
}

// List answers every design the store reader gives, in the order it gives them.
func (d designsServer) List(
	ctx context.Context,
	_ *connect.Request[orreryv1.DesignsListRequest],
) (*connect.Response[orreryv1.DesignsListResponse], error) {
	if d.reader == nil {
		return nil, listError(connect.CodeUnavailable, designStoreUnavailable)
	}
	records, err := d.reader.Designs(ctx)
	if err != nil {
		return nil, designReadError(err, "read designs")
	}
	designs := make([]*orreryv1.Design, 0, len(records))
	for _, record := range records {
		designs = append(designs, designMessage(record))
	}
	return connect.NewResponse(&orreryv1.DesignsListResponse{Designs: designs}), nil
}

// Get answers the design of the id List gave it, with the approaches the design's stage weighs, the choice of one
// unset until one is stored, the design's log, and its delegations with the decisions made under each, each oldest
// first. When serve has a stage client, it also answers the design's stage, read from the stage client. An id no design
// holds answers not_found.
func (d designsServer) Get(
	ctx context.Context,
	req *connect.Request[orreryv1.DesignsGetRequest],
) (*connect.Response[orreryv1.DesignsGetResponse], error) {
	if d.reader == nil {
		return nil, listError(connect.CodeUnavailable, designStoreUnavailable)
	}
	record, err := d.reader.Design(ctx, req.Msg.GetId())
	if errors.Is(err, store.ErrNoDesign) {
		return nil, listError(connect.CodeNotFound, designNotFound)
	}
	if err != nil {
		return nil, designReadError(err, "read design")
	}
	approaches, err := d.reader.DesignApproaches(ctx, req.Msg.GetId())
	if err != nil {
		return nil, designReadError(err, "read design approaches")
	}
	var choice *orreryv1.DesignChoice
	stored, err := d.reader.DesignApproachChoice(ctx, req.Msg.GetId())
	switch {
	case err == nil:
		choice = designChoiceMessage(stored)
	case !errors.Is(err, store.ErrNoApproachChoice):
		return nil, designReadError(err, "read design choice")
	}
	lines, err := d.reader.DesignLog(ctx, req.Msg.GetId())
	if err != nil {
		return nil, designReadError(err, "read design log")
	}
	delegations, err := d.reader.DesignDelegations(ctx, req.Msg.GetId())
	if err != nil {
		return nil, designReadError(err, "read design delegations")
	}
	var stage *orreryv1.DesignStage
	if d.stage != nil {
		stage, err = d.designStage(ctx, req.Msg.GetId())
		if err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&orreryv1.DesignsGetResponse{
		Design:      designMessage(record),
		Approaches:  designApproachMessages(approaches),
		Choice:      choice,
		Log:         designLogMessages(lines),
		Delegations: designDelegationMessages(delegations),
		Stage:       stage,
	}), nil
}

// designStage returns the stage of the design id as the Stage service gives it. A failed call answers as forwardStage
// answers its errors.
func (d designsServer) designStage(ctx context.Context, id string) (*orreryv1.DesignStage, error) {
	var reply *connect.Response[enginev1.GetStageResponse]
	err := d.forwardStage(ctx, func(ctx context.Context, stage enginev1connect.StageClient) error {
		var err error
		reply, err = stage.GetStage(ctx, connect.NewRequest(&enginev1.GetStageRequest{Design: id}))
		return wrapEngine("get stage", err)
	})
	if err != nil {
		return nil, err
	}
	return designStageMessage(reply.Msg.GetStage()), nil
}

// designStageMessage converts the stage of a design to its DesignStage: its steps, questions and ledger in the order
// given, and its flags as they are.
func designStageMessage(stage *enginev1.DesignStage) *orreryv1.DesignStage {
	return &orreryv1.DesignStage{
		Steps:            designStepMessages(stage.GetSteps()),
		Questions:        designQuestionMessages(stage.GetQuestions()),
		Ledger:           designLedgerMessages(stage.GetLedger()),
		Frozen:           stage.GetFrozen(),
		DiscoveryCounted: stage.GetDiscoveryCounted(),
		ClosureCounted:   stage.GetClosureCounted(),
	}
}

// designStepMessages converts each step of a design's stage to its DesignStep, in the order given, with when it ended,
// why, the records it read, a steelman step's typed return, and the contract rows it became.
func designStepMessages(steps []*enginev1.StageStep) []*orreryv1.DesignStep {
	messages := make([]*orreryv1.DesignStep, 0, len(steps))
	for _, step := range steps {
		messages = append(messages, &orreryv1.DesignStep{
			Step:     step.GetStep(),
			Kind:     step.GetKind(),
			Subject:  step.GetSubject(),
			Status:   step.GetStatus(),
			Report:   step.GetReport(),
			Verdict:  step.GetVerdict(),
			Counted:  step.GetCounted(),
			Created:  step.GetCreated(),
			Ended:    step.GetEnded(),
			Reason:   step.GetReason(),
			Doing:    step.GetDoing(),
			Reads:    designStepReadMessages(step.GetReads()),
			Steelman: designSteelmanMessage(step.GetSteelman()),
			Became:   designStepBecameMessages(step.GetBecame()),
		})
	}
	return messages
}

// designStepBecameMessages converts the contract rows a research or reproduce step became to DesignStepBecame messages,
// in the order given.
func designStepBecameMessages(rows []*enginev1.StageStepBecame) []*orreryv1.DesignStepBecame {
	messages := make([]*orreryv1.DesignStepBecame, 0, len(rows))
	for _, row := range rows {
		messages = append(messages, &orreryv1.DesignStepBecame{
			Contract: row.GetContract(), Row: row.GetRow(), Text: row.GetText(),
		})
	}
	return messages
}

// designSteelmanMessage converts a steelman step's typed return to its DesignSteelmanReturn, every field as it is, or
// nil for a step that keeps no return.
func designSteelmanMessage(ret *enginev1.StageSteelmanReturn) *orreryv1.DesignSteelmanReturn {
	if ret == nil {
		return nil
	}
	return &orreryv1.DesignSteelmanReturn{
		Status:               ret.GetStatus(),
		Pass:                 ret.GetPass(),
		Verdict:              ret.GetVerdict(),
		StrongestCase:        ret.GetStrongestCase(),
		StrongestAlternative: ret.GetStrongestAlternative(),
		EvidenceAndCoverage:  ret.GetEvidenceAndCoverage(),
		NotInspected:         ret.GetNotInspected(),
		AsksFor:              ret.GetAsksFor(),
		BlockedOn:            ret.GetBlockedOn(),
		Findings:             designSteelmanFindingMessages(ret.GetFindings()),
		Ledger:               designSteelmanWordMessages(ret.GetLedger()),
		Concerns:             designSteelmanConcernMessages(ret.GetConcerns()),
	}
}

// designSteelmanFindingMessages converts each finding of a steelman return to its DesignSteelmanFinding, in the order
// given.
func designSteelmanFindingMessages(findings []*enginev1.StageSteelmanFinding) []*orreryv1.DesignSteelmanFinding {
	messages := make([]*orreryv1.DesignSteelmanFinding, 0, len(findings))
	for _, finding := range findings {
		messages = append(messages, &orreryv1.DesignSteelmanFinding{
			Id:       finding.GetId(),
			Contract: finding.GetContract(),
			Impact:   finding.GetImpact(),
			Evidence: finding.GetEvidence(),
			Change:   finding.GetChange(),
			Affects:  designRowRefMessages(finding.GetAffects()),
		})
	}
	return messages
}

// designSteelmanWordMessages converts each ledger word of a steelman return to its DesignSteelmanWord, in the order
// given.
func designSteelmanWordMessages(words []*enginev1.StageSteelmanWord) []*orreryv1.DesignSteelmanWord {
	messages := make([]*orreryv1.DesignSteelmanWord, 0, len(words))
	for _, word := range words {
		messages = append(messages, &orreryv1.DesignSteelmanWord{
			Id:   word.GetId(),
			Word: word.GetWord(),
			Note: word.GetNote(),
		})
	}
	return messages
}

// designSteelmanConcernMessages converts each concern of a steelman return to its DesignSteelmanConcern, in the order
// given.
func designSteelmanConcernMessages(concerns []*enginev1.StageSteelmanConcern) []*orreryv1.DesignSteelmanConcern {
	messages := make([]*orreryv1.DesignSteelmanConcern, 0, len(concerns))
	for _, concern := range concerns {
		messages = append(messages, &orreryv1.DesignSteelmanConcern{
			Id:       concern.GetId(),
			Contract: concern.GetContract(),
			Text:     concern.GetText(),
			Evidence: concern.GetEvidence(),
			Change:   concern.GetChange(),
			Affects:  designRowRefMessages(concern.GetAffects()),
		})
	}
	return messages
}

// designStepReadMessages converts each record a design step read to its DesignStepRead, in the order given.
func designStepReadMessages(reads []*enginev1.StageStepRead) []*orreryv1.DesignStepRead {
	messages := make([]*orreryv1.DesignStepRead, 0, len(reads))
	for _, read := range reads {
		messages = append(messages, &orreryv1.DesignStepRead{
			Contract: read.GetContract(),
			Version:  read.GetVersion(),
		})
	}
	return messages
}

// designQuestionMessages converts each question of a design's stage to its DesignQuestion, in the order given.
func designQuestionMessages(questions []*enginev1.StageQuestion) []*orreryv1.DesignQuestion {
	messages := make([]*orreryv1.DesignQuestion, 0, len(questions))
	for _, question := range questions {
		messages = append(messages, &orreryv1.DesignQuestion{
			Id:             question.GetId(),
			Contract:       question.GetContract(),
			Text:           question.GetText(),
			Options:        question.GetOptions(),
			Choices:        designOptionMessages(question.GetChoices()),
			Reason:         question.GetReason(),
			Concerns:       designRowRefMessages(question.GetConcerns()),
			Recommendation: question.GetRecommendation(),
			Asked:          question.GetAsked(),
			Answer:         question.GetAnswer(),
			Accepted:       question.GetAccepted(),
			Maker:          designRecordMaker(question.GetMaker()),
			Place:          question.GetPlace(),
			Answered:       question.GetAnswered(),
		})
	}
	return messages
}

// designOptionMessages converts each choice of a question to its DesignOption, in the order given.
func designOptionMessages(choices []*enginev1.StageOption) []*orreryv1.DesignOption {
	messages := make([]*orreryv1.DesignOption, 0, len(choices))
	for _, choice := range choices {
		messages = append(messages, &orreryv1.DesignOption{
			Label:       choice.GetLabel(),
			Description: choice.GetDescription(),
		})
	}
	return messages
}

// designRowRefMessages converts each contract row a question concerns to its DesignRowRef, in the order given.
func designRowRefMessages(refs []*enginev1.StageRowRef) []*orreryv1.DesignRowRef {
	messages := make([]*orreryv1.DesignRowRef, 0, len(refs))
	for _, ref := range refs {
		messages = append(messages, &orreryv1.DesignRowRef{
			Contract: ref.GetContract(),
			Row:      ref.GetRow(),
		})
	}
	return messages
}

// designLedgerMessages converts each item of a design's ledger to its DesignLedgerItem, in the order given, with the
// contract rows it affects, the question raised for it, every disposition it was given with its maker and time, and the
// newest disposition's revision note and time.
func designLedgerMessages(items []*enginev1.StageLedgerItem) []*orreryv1.DesignLedgerItem {
	messages := make([]*orreryv1.DesignLedgerItem, 0, len(items))
	for _, item := range items {
		messages = append(messages, &orreryv1.DesignLedgerItem{
			Id:           item.GetId(),
			Contract:     item.GetContract(),
			Origin:       item.GetOrigin(),
			Impact:       item.GetImpact(),
			Evidence:     item.GetEvidence(),
			Change:       item.GetChange(),
			Disposition:  item.GetDisposition(),
			Reason:       item.GetReason(),
			Boundary:     item.GetBoundary(),
			Maker:        designRecordMaker(item.GetMaker()),
			ClosureWord:  item.GetClosureWord(),
			ClosureNote:  item.GetClosureNote(),
			Affects:      designRowRefMessages(item.GetAffects()),
			Question:     item.GetQuestion(),
			Dispositions: designDispositionMessages(item.GetDispositions()),
			Revised:      item.GetRevised(),
			Disposed:     item.GetDisposed(),
		})
	}
	return messages
}

// designDispositionMessages converts each disposition a ledger item was given to its DesignDisposition, in the order
// given, with its maker as a RecordMaker and its time.
func designDispositionMessages(dispositions []*enginev1.StageDisposition) []*orreryv1.DesignDisposition {
	messages := make([]*orreryv1.DesignDisposition, 0, len(dispositions))
	for _, disposition := range dispositions {
		messages = append(messages, &orreryv1.DesignDisposition{
			Disposition: disposition.GetDisposition(),
			Reason:      disposition.GetReason(),
			Boundary:    disposition.GetBoundary(),
			Revised:     disposition.GetRevised(),
			Maker:       designRecordMaker(disposition.GetMaker()),
			Time:        disposition.GetAt(),
		})
	}
	return messages
}

// designRecordMaker converts the maker of a stage record to its RecordMaker, with its kind, quote, reason and
// delegation. A record with no maker has none.
func designRecordMaker(maker *enginev1.StageMaker) *orreryv1.RecordMaker {
	if maker == nil {
		return nil
	}
	return &orreryv1.RecordMaker{
		Kind:       maker.GetKind(),
		Quote:      maker.GetQuote(),
		Reason:     maker.GetReason(),
		Delegation: maker.GetDelegation(),
	}
}

// designApproachMessages converts each approach a design's stage weighs to its DesignApproach, in the order given.
func designApproachMessages(approaches []store.DesignApproach) []*orreryv1.DesignApproach {
	messages := make([]*orreryv1.DesignApproach, 0, len(approaches))
	for _, approach := range approaches {
		messages = append(messages, &orreryv1.DesignApproach{
			Seq:         approach.Seq,
			Name:        approach.Name,
			Shape:       approach.Shape,
			Cost:        approach.Cost,
			Wins:        approach.Wins,
			Loses:       approach.Loses,
			Reconsider:  approach.Reconsider,
			Research:    approach.Research,
			Recommended: approach.Recommended,
			Reason:      approach.Reason,
			Time:        approach.At,
		})
	}
	return messages
}

// designChoiceMessage converts the choice of an approach a design holds to its DesignChoice, with its maker as a
// RecordMaker.
func designChoiceMessage(choice store.ApproachChoice) *orreryv1.DesignChoice {
	return &orreryv1.DesignChoice{
		Approach: choice.Approach,
		Words:    choice.Words,
		Maker: &orreryv1.RecordMaker{
			Kind:       choice.Maker,
			Quote:      choice.Quote,
			Reason:     choice.MakerReason,
			Delegation: choice.Delegation,
			Session:    choice.Session,
		},
		Time: choice.At,
	}
}

// designLogMessages converts each line of a design's log to its DesignLogLine, in the order given.
func designLogMessages(lines []store.DesignLogLine) []*orreryv1.DesignLogLine {
	messages := make([]*orreryv1.DesignLogLine, 0, len(lines))
	for _, line := range lines {
		messages = append(messages, &orreryv1.DesignLogLine{
			Seq:     line.Seq,
			Time:    line.At,
			Maker:   &orreryv1.RecordMaker{Kind: line.Maker},
			Session: line.Session,
			What:    line.What,
			Ids:     line.IDs,
			Words:   line.Words,
			Place:   line.Place,
		})
	}
	return messages
}

// designDelegationMessages converts each delegation of a design to its DesignDelegation, with the decisions made under
// it, in the order given.
func designDelegationMessages(delegations []store.DelegationWithDecisions) []*orreryv1.DesignDelegation {
	messages := make([]*orreryv1.DesignDelegation, 0, len(delegations))
	for _, delegation := range delegations {
		decisions := make([]*orreryv1.DesignDecision, 0, len(delegation.Decisions))
		for _, decision := range delegation.Decisions {
			decisions = append(decisions, &orreryv1.DesignDecision{
				Kind:     decision.Kind,
				Ref:      decision.Ref,
				Text:     decision.Text,
				Reason:   decision.Reason,
				Time:     decision.At,
				Contract: decision.Contract,
			})
		}
		messages = append(messages, &orreryv1.DesignDelegation{
			Seq:       delegation.Seq,
			Kinds:     delegation.Kinds,
			Message:   delegation.Message,
			Session:   delegation.Session,
			Time:      delegation.At,
			Decisions: decisions,
		})
	}
	return messages
}

// designReadError returns the error a design read answers with for err: unavailable when the store is, and internal
// with message otherwise.
func designReadError(err error, message string) error {
	if errors.Is(err, store.ErrUnavailable) {
		return listError(connect.CodeUnavailable, designStoreUnavailable)
	}
	return listError(connect.CodeInternal, message)
}

// designMessage converts a design record to its Design, copying every field, with its contracts in position order and
// its drafts in the order given, apart from the contracts, and its idea, the messages' unix seconds and the time as unix
// seconds, 0 for a design with no idea.
func designMessage(record store.DesignRecord) *orreryv1.Design {
	contracts := make([]*orreryv1.DesignContract, 0, len(record.Contracts))
	for _, contract := range record.Contracts {
		contracts = append(contracts, designContractMessage(contract))
	}
	return &orreryv1.Design{
		Id:           record.ID,
		Title:        record.Title,
		Conversation: record.Conversation,
		Created:      record.Created.Unix(),
		OfOne:        record.OfOne,
		State:        record.State,
		Contracts:    contracts,
		Idea:         record.Idea.Text,
		IdeaMessages: ideaMessageSeconds(record.Idea.Messages),
		IdeaWriter:   record.Idea.Writer,
		IdeaTime:     ideaTimeSeconds(record.Idea.At),
		Drafts:       designDraftMessages(record.Drafts),
	}
}

// ideaMessageSeconds returns the unix seconds of the times an idea's messages were sent at, in order, or none for no
// messages.
func ideaMessageSeconds(messages []time.Time) []int64 {
	seconds := make([]int64, 0, len(messages))
	for _, message := range messages {
		seconds = append(seconds, message.Unix())
	}
	return seconds
}

// ideaTimeSeconds returns at in unix seconds, or 0 when at is the zero time, which a design with no idea holds.
func ideaTimeSeconds(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

// designDraftMessages converts each draft of a design to its DesignDraft, in the order given. Its care is the care of
// its body, which is decoded as the EpicContract it holds; a body that does not decode serves care "" and its body as
// stored.
func designDraftMessages(drafts []store.ContractDraft) []*orreryv1.DesignDraft {
	messages := make([]*orreryv1.DesignDraft, 0, len(drafts))
	for _, draft := range drafts {
		messages = append(messages, &orreryv1.DesignDraft{
			Id:         draft.ID,
			Title:      draft.Title,
			Repository: draft.Repository,
			Care:       draftCare(draft.Body),
			Body:       draft.Body,
			Words:      draft.Words,
			Writer:     draft.Writer,
			Created:    draft.Created.Unix(),
			Updated:    draft.Updated.Unix(),
		})
	}
	return messages
}

// draftCare returns the level of care of body, a draft's EpicContract in protobuf JSON, or "" when body does not
// decode.
func draftCare(body string) string {
	var contract enginev1.EpicContract
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(body), &contract); err != nil {
		return ""
	}
	return contract.GetCare()
}

// readListDesigns returns every design the store reader gives, in the order it gives them, for a list to carry. A nil
// reader gives none. It fails as the list's other store reads fail: unavailable when the store is, and internal
// otherwise.
func readListDesigns(ctx context.Context, reader *store.Reader) ([]store.DesignRecord, error) {
	if reader == nil {
		return []store.DesignRecord{}, nil
	}
	records, err := reader.Designs(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return nil, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read designs")
	}
	return records, nil
}

// designMessages converts each design record to its Design, in the order given.
func designMessages(records []store.DesignRecord) []*orreryv1.Design {
	designs := make([]*orreryv1.Design, 0, len(records))
	for _, record := range records {
		designs = append(designs, designMessage(record))
	}
	return designs
}

// conversationDesigns returns the designs whose conversation is conversation, in the order of designs.
func conversationDesigns(designs []*orreryv1.Design, conversation string) []*orreryv1.Design {
	var own []*orreryv1.Design
	for _, design := range designs {
		if design.GetConversation() == conversation {
			own = append(own, design)
		}
	}
	return own
}

// designContractMessage converts a contract of a design to its DesignContract, copying every field.
func designContractMessage(contract store.DesignContract) *orreryv1.DesignContract {
	return &orreryv1.DesignContract{
		Id:          contract.ID,
		Title:       contract.Title,
		Repository:  contract.Repository,
		State:       contract.State,
		Position:    contract.Position,
		After:       contract.After,
		Epic:        contract.Epic,
		EpicPhase:   contract.EpicPhase,
		StartsAfter: designStartsAfterMessages(contract.StartsAfter),
	}
}

// designStartsAfterMessages converts each edge a contract starts after to its DesignStartAfter, in the order given.
func designStartsAfterMessages(edges []store.DesignEdgeReason) []*orreryv1.DesignStartAfter {
	messages := make([]*orreryv1.DesignStartAfter, 0, len(edges))
	for _, edge := range edges {
		messages = append(messages, &orreryv1.DesignStartAfter{After: edge.After, Reason: edge.Reason})
	}
	return messages
}

// newDesignsHandler returns the path and handler of the Designs service, reading designs from reader and forwarding
// answers to stage, both as designsServer does. A zero timeout is defaultControlTimeout.
func newDesignsHandler(
	reader *store.Reader,
	stage enginev1connect.StageClient,
	timeout time.Duration,
	clock rpcretry.Clock,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if timeout == 0 {
		timeout = defaultControlTimeout
	}
	return orreryv1connect.NewDesignsHandler(
		designsServer{reader: reader, stage: stage, timeout: timeout, clock: clock},
		opts...,
	)
}

package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Ask stores a question on a design, about the contract the request names or about none, with its options and the
// option the planner recommends, and returns the question as stored. The options are either bare labels or choices,
// each a label with its description, and not both; a choice's label is required, and the labels are the options either
// way. The recommendation must be one of the options, and the reason and the concerned contract rows are stored as
// given. The design must be a stored design or a contract that reads as a design of one. The text is required. A
// contract that is empty names none; any other must be a contract of the design, and each concerned row must name one
// too. A finding that is empty names none; any other must be an item of the design's ledger, as ledgerOf reads it, and
// is refused otherwise. The question is unanswered until Answer answers it.
func (s *Service) Ask(
	ctx context.Context,
	req *connect.Request[v1.AskRequest],
) (*connect.Response[v1.AskResponse], error) {
	design, contract, text, recommendation := req.Msg.GetDesign(), req.Msg.GetContract(), req.Msg.GetText(),
		req.Msg.GetRecommendation()
	if err := requireField("text", text); err != nil {
		return nil, err
	}
	options, choices, err := askOptions(req.Msg.GetOptions(), req.Msg.GetChoices())
	if err != nil {
		return nil, err
	}
	if !slices.Contains(options, recommendation) {
		return nil, refuse(connect.CodeInvalidArgument, "recommendation: is not one of the options")
	}
	record, err := s.readDesign(ctx, design)
	if err != nil {
		return nil, err
	}
	if contract != "" && !designHolds(record, contract) {
		return nil, refuse(connect.CodeInvalidArgument,
			fmt.Sprintf("contract: %s is not a contract of design %s", contract, design))
	}
	concerns, err := askConcerns(record, req.Msg.GetConcerns())
	if err != nil {
		return nil, err
	}
	finding := req.Msg.GetFinding()
	if findingErr := s.checkFinding(ctx, design, finding); findingErr != nil {
		return nil, findingErr
	}
	asker, _, err := s.cfg.Store.CallerSession(ctx, callerOf(req.Header()))
	if err != nil {
		return nil, internalError(fmt.Errorf("resolve caller: %w", err))
	}
	stored, err := s.cfg.Store.AskDesignQuestion(ctx, store.DesignQuestion{
		Design: design, Contract: contract, Text: text, Options: options, Choices: choices,
		Recommendation: recommendation, Reason: req.Msg.GetReason(), Concerns: concerns, Asker: asker,
		Asked: s.cfg.Now(), Finding: finding,
	})
	if err != nil {
		return nil, internalError(fmt.Errorf("store question of design %s: %w", design, err))
	}
	err = s.logCall(ctx, design, loggedCall{
		Session: asker, What: "asked", IDs: []string{questionID(stored.Seq)}, Words: text,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AskResponse{Question: stageQuestionOf(stored)}), nil
}

// askOptions returns the labels a question offers and the choices it stores, as the request gives them. A request
// gives either bare options, which store no choices, or choices, whose labels are the options; giving both or neither
// is refused. A bare option and a choice's label are required.
func askOptions(options []string, choices []*v1.StageOption) ([]string, []store.QuestionChoice, error) {
	switch {
	case len(options) > 0 && len(choices) > 0:
		return nil, nil, refuse(connect.CodeInvalidArgument, "options: give either options or choices, not both")
	case len(options) == 0 && len(choices) == 0:
		return nil, nil, refuse(connect.CodeInvalidArgument, "options: at least one option or choice is required")
	case len(choices) == 0:
		for _, option := range options {
			if err := requireField("option", option); err != nil {
				return nil, nil, err
			}
		}
		return options, nil, nil
	}
	labels := make([]string, 0, len(choices))
	stored := make([]store.QuestionChoice, 0, len(choices))
	for _, choice := range choices {
		if err := requireField("choice label", choice.GetLabel()); err != nil {
			return nil, nil, err
		}
		labels = append(labels, choice.GetLabel())
		stored = append(stored, store.QuestionChoice{Label: choice.GetLabel(), Description: choice.GetDescription()})
	}
	return labels, stored, nil
}

// askConcerns returns the contract rows a question concerns, as the request names them. Each row needs a row id, and a
// contract that is a contract of the design, as a question's own contract must be.
func askConcerns(record store.DesignRecord, concerns []*v1.StageRowRef) ([]store.QuestionRow, error) {
	rows := make([]store.QuestionRow, 0, len(concerns))
	for _, concern := range concerns {
		if err := requireField("concern row", concern.GetRow()); err != nil {
			return nil, err
		}
		if !designHolds(record, concern.GetContract()) {
			return nil, refuse(connect.CodeInvalidArgument,
				fmt.Sprintf("concerns: %s is not a contract of design %s", concern.GetContract(), record.ID))
		}
		rows = append(rows, store.QuestionRow{Contract: concern.GetContract(), Row: concern.GetRow()})
	}
	return rows, nil
}

// checkFinding returns the refusal of a question's finding on design. An empty finding names none. Any other must be an
// item of the design's ledger, as ledgerOf reads it, and a failed read of the ledger is an internal error.
func (s *Service) checkFinding(ctx context.Context, design, finding string) error {
	if finding == "" {
		return nil
	}
	ledger, _, err := s.ledgerOf(ctx, design)
	if err != nil {
		return internalError(err)
	}
	if _, found := findLedgerItem(ledger, finding); !found {
		return refuse(connect.CodeInvalidArgument,
			fmt.Sprintf("finding: %s is not an item of design %s", finding, design))
	}
	return nil
}

// Answer stores an answer to a question of a design, with the maker the request names, and returns the question as
// stored. The place is checked first: it must be empty or one of the Place constants. The maker is checked next, as
// checkMaker checks it. With accept the answer is the question's recommendation, and the request's answer must then be
// empty; otherwise the answer's words are required. A line the request names must be a said line of the question's
// thread, as checkSaidLine checks it, and the answer then keeps that line's place in place of the request's. The answer
// is stored beside its maker with its place. A question no design holds is not found, and a question already answered
// is a failed precondition.
func (s *Service) Answer(
	ctx context.Context,
	req *connect.Request[v1.StageAnswerRequest],
) (*connect.Response[v1.StageAnswerResponse], error) {
	design, seq, answer, accept := req.Msg.GetDesign(), req.Msg.GetQuestion(), req.Msg.GetAnswer(), req.Msg.GetAccept()
	line, place := req.Msg.GetLine(), req.Msg.GetPlace()
	if err := checkPlace(place); err != nil {
		return nil, err
	}
	maker, answerer, err := s.checkMaker(ctx, req.Header(), req.Msg.GetMaker())
	if err != nil {
		return nil, err
	}
	question, err := s.cfg.Store.DesignQuestion(ctx, design, seq)
	if errors.Is(err, store.ErrNoQuestion) {
		return nil, errors.Join(connect.NewError(connect.CodeNotFound, err))
	}
	if err != nil {
		return nil, internalError(fmt.Errorf("read question %d of design %s: %w", seq, design, err))
	}
	if accept {
		if answer != "" {
			return nil, refuse(connect.CodeInvalidArgument, "answer: must be empty when accept is set")
		}
		answer = question.Recommendation
	} else if strings.TrimSpace(answer) == "" {
		return nil, refuse(connect.CodeInvalidArgument, "answer: is required")
	}
	if line != 0 {
		err = s.checkSaidLine(ctx, design, seq, line)
		if err != nil {
			return nil, err
		}
		place, err = s.saidLinePlace(ctx, design, line)
		if err != nil {
			return nil, err
		}
	}
	stored, err := s.cfg.Store.AnswerDesignQuestion(ctx, store.DesignQuestion{
		Design: design, Seq: seq, Answer: answer, Accepted: accept, Maker: maker, Answerer: answerer,
		Answered: s.cfg.Now(), Place: place,
	})
	switch {
	case errors.Is(err, store.ErrQuestionAnswered):
		return nil, refuse(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, store.ErrNoQuestion):
		return nil, errors.Join(connect.NewError(connect.CodeNotFound, err))
	case err != nil:
		return nil, internalError(fmt.Errorf("store answer to question %d of design %s: %w", seq, design, err))
	}
	err = s.logCall(ctx, design, loggedCall{
		Maker: maker, Session: answerer, What: "answered", IDs: []string{questionID(seq)}, Words: stored.Answer,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.StageAnswerResponse{Question: stageQuestionOf(stored)}), nil
}

// saidLinePlace returns the place the owner gave the said line numbered line of design's log, which is "" when the
// line's words were given at no place. checkSaidLine has checked the line, and the log keeps every line it appends, so
// a line the log does not hold is an internal error, as is a failed read.
func (s *Service) saidLinePlace(ctx context.Context, design string, line int64) (string, error) {
	lines, err := s.cfg.Store.DesignLog(ctx, design)
	if err != nil {
		return "", internalError(fmt.Errorf("read log of design %s: %w", design, err))
	}
	for _, logged := range lines {
		if logged.Seq == line {
			return logged.Place, nil
		}
	}
	return "", internalError(fmt.Errorf("find said line %d of design %s", line, design))
}

// readDesign returns the record of the design the id names, which is a stored design or a contract that reads as a
// design of one. An id no design holds is not found.
func (s *Service) readDesign(ctx context.Context, design string) (store.DesignRecord, error) {
	record, err := s.cfg.Store.Design(ctx, design)
	if errors.Is(err, store.ErrNoDesign) {
		return store.DesignRecord{}, errors.Join(connect.NewError(connect.CodeNotFound, err))
	}
	if err != nil {
		return store.DesignRecord{}, internalError(err)
	}
	return record, nil
}

// designHolds reports whether record has a contract with the id.
func designHolds(record store.DesignRecord, contract string) bool {
	for _, held := range record.Contracts {
		if held.ID == contract {
			return true
		}
	}
	return false
}

// stageQuestionOf returns the StageQuestion of question as the store holds it. Its answer, accepted flag, maker, place
// and answered time are set once it is answered, and empty or zero while it is open. ClosedByAccept is set when the
// owner accepted the question open, closing it without an answer.
func stageQuestionOf(question store.DesignQuestion) *v1.StageQuestion {
	message := &v1.StageQuestion{
		Id: question.Seq, Contract: question.Contract, Text: question.Text, Options: question.Options,
		Choices: stageOptionsOf(question.Choices), Reason: question.Reason, Concerns: stageRowRefsOf(question.Concerns),
		Recommendation: question.Recommendation, Asked: question.Asked.Unix(), Finding: question.Finding,
		ClosedByAccept: question.ClosedBy == store.QuestionClosedByAccept,
	}
	if question.Answered.IsZero() {
		return message
	}
	message.Answer = question.Answer
	message.Accepted = question.Accepted
	message.Maker = &v1.StageMaker{
		Kind: question.Maker.Kind, Quote: question.Maker.Quote, Reason: question.Maker.Reason,
		Delegation: question.Maker.Delegation,
	}
	message.Place = question.Place
	message.Answered = question.Answered.Unix()
	return message
}

// stageOptionsOf returns the StageOption of each choice, in the order given, or none for no choices.
func stageOptionsOf(choices []store.QuestionChoice) []*v1.StageOption {
	options := make([]*v1.StageOption, 0, len(choices))
	for _, choice := range choices {
		options = append(options, &v1.StageOption{Label: choice.Label, Description: choice.Description})
	}
	return options
}

// stageRowRefsOf returns the StageRowRef of each concerned row, in the order given, or none for no rows.
func stageRowRefsOf(concerns []store.QuestionRow) []*v1.StageRowRef {
	refs := make([]*v1.StageRowRef, 0, len(concerns))
	for _, concern := range concerns {
		refs = append(refs, &v1.StageRowRef{Contract: concern.Contract, Row: concern.Row})
	}
	return refs
}

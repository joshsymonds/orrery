package stage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// AnswerDecision stores the answer to a decision of a contract, with the maker the request names, as the contract's
// next version, and returns the version it is stored on and the answer as stored. The maker and the caller are checked
// as Keep checks them. With accept the answer is the decision's recommendation, and the request's answer must then be
// empty; otherwise the answer's words are required. A contract or decision no record holds is not found, a decision
// already answered is a failed precondition, and a decision with no recommendation is refused when accept is set. The
// answer is logged in the design's log as answered, with the contract and the decision as its ids.
func (s *Service) AnswerDecision(
	ctx context.Context,
	req *connect.Request[v1.AnswerDecisionRequest],
) (*connect.Response[v1.AnswerDecisionResponse], error) {
	contract, decision, answer, accept := req.Msg.GetContract(), req.Msg.GetDecision(), req.Msg.GetAnswer(),
		req.Msg.GetAccept()
	if err := requireField("contract", contract); err != nil {
		return nil, err
	}
	if err := requireField("decision", decision); err != nil {
		return nil, err
	}
	if accept {
		if answer != "" {
			return nil, refuse(connect.CodeInvalidArgument, "answer: must be empty when accept is set")
		}
	} else if strings.TrimSpace(answer) == "" {
		return nil, refuse(connect.CodeInvalidArgument, "answer: is required")
	}
	maker, session, err := s.checkMaker(ctx, req.Header(), req.Msg.GetMaker())
	if err != nil {
		return nil, err
	}
	if guardErr := s.requireContractConversation(ctx, session, contract, ""); guardErr != nil {
		return nil, guardErr
	}
	stored, err := s.cfg.Store.AnswerContractDecision(ctx, store.ContractAnswer{
		Contract: contract, Decision: decision, Answer: answer, Accept: accept, At: s.cfg.Now().Unix(),
	})
	if err != nil {
		return nil, answerDecisionError(err, contract, decision)
	}
	err = s.logCall(ctx, stored.Design, loggedCall{
		Maker: maker, Session: session, What: answeredWhat, IDs: []string{contract, decision}, Words: stored.Answer,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.AnswerDecisionResponse{Version: stored.Version, Answer: stored.Answer}), nil
}

// answerDecisionError returns the error AnswerDecision answers with for err, which the store returned for decision of
// contract. A contract or decision no record holds is not found, a contract that is not proposed is a failed
// precondition named state: not proposed, a decision already answered is a failed precondition, a decision with no
// recommendation is an invalid argument, and any other error is internal.
func answerDecisionError(err error, contract, decision string) error {
	switch {
	case errors.Is(err, store.ErrNoContract), errors.Is(err, store.ErrNoDecision):
		return errors.Join(connect.NewError(connect.CodeNotFound, err))
	case errors.Is(err, store.ErrContractState):
		return refuse(connect.CodeFailedPrecondition, "state: not proposed")
	case errors.Is(err, store.ErrDecisionAnswered):
		return refuse(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, store.ErrNoRecommendation):
		return refuse(connect.CodeInvalidArgument, err.Error())
	default:
		return internalError(fmt.Errorf("answer decision %s of contract %s: %w", decision, contract, err))
	}
}

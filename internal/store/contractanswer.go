package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoDecision reports that the newest version of a contract holds no decision with the id asked for.
var ErrNoDecision = errors.New("no decision in the contract's newest version")

// ErrDecisionAnswered reports that a decision already has an answer, and an answer does not replace it.
var ErrDecisionAnswered = errors.New("decision already answered")

// ErrNoRecommendation reports that a decision has no recommendation, so accepting it answers nothing.
var ErrNoRecommendation = errors.New("decision has no recommendation")

// ContractAnswer is the owner's answer to a decision of a contract. Answer is the answer's words. With Accept the
// answer is the decision's recommendation instead, and Answer is not read. At is unix seconds.
type ContractAnswer struct {
	Contract, Decision, Answer string
	Accept                     bool
	At                         int64
}

// ContractAnswerResult is what an answer stores. Version is the contract version the answer is stored on, Answer is
// the answer's words as stored, and Design is the design the contract is in, or the contract's own id for a design of
// one.
type ContractAnswerResult struct {
	Version int64
	Answer  string
	Design  string
}

// AnswerContractDecision stores the owner's answer to the decision answer.Decision of the contract answer.Contract, and
// returns the answer as stored. The answer is written as the contract's next version: the newest version's repository,
// title, care and body, with its decisions and the decision answered, the owner as its writer, the answer as its
// words, and the decision as its one changed row. A working copy of the contract keeps its version and row writes, and
// its decision with the same id takes the same answer.
//
// It returns an error that matches ErrNoContract when no contract has the id, ErrContractState unless the contract is
// proposed, ErrNoDecision unless the newest version holds the decision, ErrDecisionAnswered when the decision already
// has an answer, and ErrNoRecommendation when answer.Accept is set and the decision has no recommendation. Each refusal
// stores nothing.
func (s *Store) AnswerContractDecision(ctx context.Context, answer ContractAnswer) (ContractAnswerResult, error) {
	var result ContractAnswerResult
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var writeErr error
		result, writeErr = answerContractDecision(ctx, queries, answer)
		return writeErr
	})
	if err != nil {
		return ContractAnswerResult{}, err
	}
	return result, nil
}

// answerContractDecision stores the answer answer names, with queries, as AnswerContractDecision does.
func answerContractDecision(
	ctx context.Context,
	queries *sqlcgen.Queries,
	answer ContractAnswer,
) (ContractAnswerResult, error) {
	listing, err := readContractListing(ctx, queries, answer.Contract)
	if err != nil {
		return ContractAnswerResult{}, err
	}
	if listing.State != ContractProposed {
		return ContractAnswerResult{}, fmt.Errorf(
			"contract %s is %s: %w",
			answer.Contract,
			listing.State,
			ErrContractState,
		)
	}
	row, err := queries.GetContractVersion(ctx, sqlcgen.GetContractVersionParams{
		Contract: answer.Contract, Version: listing.Version,
	})
	if err != nil {
		return ContractAnswerResult{}, fmt.Errorf(
			"read version %d of contract %s: %w", listing.Version, answer.Contract, err,
		)
	}
	newest, err := contractVersionOf(row)
	if err != nil {
		return ContractAnswerResult{}, fmt.Errorf(
			"read version %d of contract %s: %w", listing.Version, answer.Contract, err,
		)
	}
	index := slices.IndexFunc(newest.Decisions, func(decision ContractDecision) bool {
		return decision.ID == answer.Decision
	})
	if index < 0 {
		return ContractAnswerResult{}, fmt.Errorf(
			"decision %s of contract %s: %w", answer.Decision, answer.Contract, ErrNoDecision,
		)
	}
	decision := newest.Decisions[index]
	if decision.Answer != "" {
		return ContractAnswerResult{}, fmt.Errorf(
			"decision %s of contract %s: %w", answer.Decision, answer.Contract, ErrDecisionAnswered,
		)
	}
	words := answer.Answer
	if answer.Accept {
		if decision.Recommendation == "" {
			return ContractAnswerResult{}, fmt.Errorf(
				"decision %s of contract %s: %w", answer.Decision, answer.Contract, ErrNoRecommendation,
			)
		}
		words = decision.Recommendation
	}
	decisions := slices.Clone(newest.Decisions)
	decisions[index].Answer = words
	revision := ContractVersion{
		Version:     listing.Version + 1,
		Repository:  newest.Repository,
		Title:       newest.Title,
		Care:        newest.Care,
		Body:        newest.Body,
		Decisions:   decisions,
		Words:       words,
		At:          answer.At,
		ChangedRows: []string{answer.Decision},
	}
	err = insertContractVersion(ctx, queries, answer.Contract, revision)
	if err != nil {
		return ContractAnswerResult{}, err
	}
	err = answerWorkingDecision(ctx, queries, answer.Contract, answer.Decision, words, answer.At)
	if err != nil {
		return ContractAnswerResult{}, err
	}
	design, err := contractDesignOf(ctx, queries, answer.Contract)
	if err != nil {
		return ContractAnswerResult{}, err
	}
	return ContractAnswerResult{
		Version: revision.Version, Answer: words, Design: designOrID(design, answer.Contract),
	}, nil
}

// answerWorkingDecision gives the decision id of the working copy of the contract, when the contract has one, the answer
// words. The copy keeps its version, writer and row writes, and only its decisions and updated time change. A contract
// with no working copy, or a copy with no decision id, is left as it is.
func answerWorkingDecision(
	ctx context.Context,
	queries *sqlcgen.Queries,
	contract, decision, words string,
	at int64,
) error {
	working, err := readContractWorking(ctx, queries, contract)
	if errors.Is(err, ErrNoWorking) {
		return nil
	}
	if err != nil {
		return err
	}
	index := slices.IndexFunc(working.Decisions, func(held ContractDecision) bool {
		return held.ID == decision
	})
	if index < 0 {
		return nil
	}
	decisions := slices.Clone(working.Decisions)
	decisions[index].Answer = words
	encoded, err := encodeList(decisions)
	if err != nil {
		return fmt.Errorf("encode decisions of working copy of %s: %w", contract, err)
	}
	if err = queries.UpsertContractWorking(ctx, sqlcgen.UpsertContractWorkingParams{
		Contract: contract, Version: working.Version, Body: working.Body, Decisions: encoded, Writer: working.Writer,
		Created: working.Created, Updated: at,
	}); err != nil {
		return fmt.Errorf("store working copy of %s: %w", contract, err)
	}
	return nil
}

package stage

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
)

// AcceptCheck returns the refusal of accepting the contract, or nil when the accept may go on, and the AcceptedOpen the
// accept is made for. A contract the contract stage did not propose reads staged 0, as every contract the migration
// found does, and is checked by no rule here, so its AcceptedOpen is the zero value. Any other contract's design must
// have a counted discovery, and nothing that names the contract may be open: no ledger item that names the contract may
// have disposition open, an item with typed affected rows naming the contracts of those rows and any other item naming
// the contract its contract string gives, and no question whose contract is the contract or empty may be unanswered.
// Findings and questions naming another contract of the design do not refuse it. A passing check of a staged contract
// returns the design it checked for, with nothing accepted open. A refusal is a failed precondition that names its
// reason and the tool that settles it (design_steelman, design_dispose or design_answer), a contract no one holds is not
// found, and a failed read is internal; a refusal returns the zero AcceptedOpen. Accepting any ids open is not yet
// taken: a non-empty accepting is refused.
func (s *Service) AcceptCheck(ctx context.Context, contract string, accepting []string) (store.AcceptedOpen, error) {
	if len(accepting) > 0 {
		return store.AcceptedOpen{}, refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
			"accept: accepting is not yet taken for contract %s; design_dispose settles an open item, design_answer "+
				"answers a question, and design_steelman runs the discovery pass a design with no counted discovery needs",
			contract,
		))
	}
	design, err := s.checkAccept(ctx, contract)
	if err != nil {
		return store.AcceptedOpen{}, err
	}
	return store.AcceptedOpen{Design: design}, nil
}

// checkAccept returns the design the accept of the contract is checked for, and a refusal as AcceptCheck describes. It
// returns "" for a contract read as staged 0, which no rule checks.
func (s *Service) checkAccept(ctx context.Context, contract string) (string, error) {
	staged, err := s.cfg.Store.ContractStaged(ctx, contract)
	switch {
	case errors.Is(err, store.ErrNoContract):
		return "", errors.Join(connect.NewError(connect.CodeNotFound, err))
	case err != nil:
		return "", internalError(err)
	case !staged:
		return "", nil
	}
	design, err := s.designOf(ctx, contract)
	if err != nil {
		return "", err
	}
	state, err := s.passesOf(ctx, design)
	if err != nil {
		return "", internalError(err)
	}
	if !state.discoveryCounted {
		return "", refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
			"accept: design %s has no counted discovery; its steelman discovery has not returned, or returned BLOCKED; "+
				"design_steelman runs the discovery pass, again after a BLOCKED one, and design_stage shows a pass "+
				"still running",
			design,
		))
	}
	ledger, _, err := s.ledgerOf(ctx, design)
	if err != nil {
		return "", internalError(err)
	}
	for _, item := range ledger {
		if item.Disposition == store.DispositionOpen && itemNamesContract(item, contract) {
			return "", refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
				"accept: item %s is open and names %s; design_dispose stores its disposition", item.ID,
				contractNameOf(namedContractOf(item, contract))))
		}
	}
	questions, err := s.cfg.Store.DesignQuestions(ctx, design)
	if err != nil {
		return "", internalError(fmt.Errorf("list questions of design %s: %w", design, err))
	}
	for _, question := range questions {
		if question.Answered.IsZero() && namesContract(question.Contract, contract) {
			return "", refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
				"accept: question %d is unanswered and names %s; design_answer answers it", question.Seq,
				contractNameOf(question.Contract)))
		}
	}
	return design, nil
}

// designOf returns the id of the design that holds contract: the design the contract is in, or the contract itself when
// it is in none, since a contract in no design reads as a design of one. The store's listing holds both kinds of design,
// and a contract is in at most one of them.
func (s *Service) designOf(ctx context.Context, contract string) (string, error) {
	designs, err := s.cfg.Store.Designs(ctx)
	if err != nil {
		return "", internalError(fmt.Errorf("list designs: %w", err))
	}
	for _, record := range designs {
		if designHolds(record, contract) {
			return record.ID, nil
		}
	}
	return "", internalError(fmt.Errorf("contract %s: %w", contract, store.ErrNoDesign))
}

// namesContract reports whether an item or question whose contract is named names the contract: it names it when named
// is the contract or empty, since an empty contract names none, which every contract is checked against.
func namesContract(named, contract string) bool {
	return named == "" || named == contract
}

// itemNamesContract reports whether an item names the contract. An item with typed affected rows names exactly the
// contracts of those rows, each judged as namesContract judges a contract; an item with none is judged by its contract
// string, as before.
func itemNamesContract(item ledgerItem, contract string) bool {
	if len(item.Affects) == 0 {
		return namesContract(item.Contract, contract)
	}
	for _, ref := range item.Affects {
		if namesContract(ref.Contract, contract) {
			return true
		}
	}
	return false
}

// namedContractOf returns the contract a refusal of contract names for item. An item with affected rows names contract
// through them, so the refusal names contract; any other item is named by its contract string.
func namedContractOf(item ledgerItem, contract string) string {
	if len(item.Affects) > 0 {
		return contract
	}
	return item.Contract
}

// contractNameOf returns how a refusal names the contract an item or question names: the contract, or none when it
// names none.
func contractNameOf(named string) string {
	if named == "" {
		return "no contract"
	}
	return "contract " + named
}

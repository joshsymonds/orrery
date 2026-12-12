package stage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
)

// discoveryName is the id the owner names a design's missing counted discovery by in accepting.
const discoveryName = "discovery"

// AcceptOpenItems lists the exact exceptions an owner would have to name to begin the agreement as it stands.
// AcceptCheck repeats this read when the decision arrives; a stale list cannot accept a newly opened finding.
func (s *Service) AcceptOpenItems(ctx context.Context, contract string) ([]store.ContractLeft, error) {
	open, err := s.openOfAccept(ctx, contract)
	if err != nil {
		return nil, err
	}
	things := open.things()
	items := make([]store.ContractLeft, len(things))
	for i, thing := range things {
		items[i] = thing.item
	}
	return items, nil
}

// AcceptCheck returns what the accept of the contract leaves open, or a refusal of it, and the AcceptedOpen the accept
// is made for. A contract the contract stage did not propose reads staged 0, as every contract the migration found
// does, and is checked by no rule here, so no id is open for it and its AcceptedOpen is the zero value. Any other
// contract stays open while no counted discovery reads it, and while any of these names the contract: an open
// ledger item (an item with typed affected rows names the contracts of those rows, and any other item the contract its
// contract string gives), or an unanswered question whose contract is the contract or empty, not one closed by the
// owner's accept. Items and questions naming another contract of the design do not count. The open things are named by
// their ids: an item by its id, a question as Q<n>, and the discovery as discovery.
//
// accepting names the open things the owner accepts open. Each id must be open for the contract, or the check refuses
// it as a failed precondition naming it; repeated ids count once. The check refuses a contract that still has an open
// thing the accepting leaves out, and the refusal lists each one with the tool that settles it: design_steelman with
// the contract for the discovery, design_dispose for an item and design_answer for a question. Naming them in
// accepting accepts the contract with them open. When accepting names exactly what is open, the check returns the
// AcceptedOpen of it, and
// with nothing open and no accepting, the design the check was made for, with nothing accepted open. A refusal returns
// the zero AcceptedOpen, and a contract no one holds is not found, and a failed read is internal.
func (s *Service) AcceptCheck(ctx context.Context, contract string, accepting []string) (store.AcceptedOpen, error) {
	open, err := s.openOfAccept(ctx, contract)
	if err != nil {
		return store.AcceptedOpen{}, err
	}
	things := open.things()
	given := make(map[string]bool, len(accepting))
	var notOpen []string
	for _, id := range accepting {
		if given[id] {
			continue
		}
		given[id] = true
		if !slices.ContainsFunc(things, func(thing openThing) bool { return thing.item.Ref == id }) {
			notOpen = append(notOpen, id)
		}
	}
	if len(notOpen) > 0 {
		return store.AcceptedOpen{}, refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
			"accept: not open for contract %s: %s; accepting names an open item by its id, an unanswered question as "+
				"Q<n>, or the missing discovery as %s",
			contract, strings.Join(notOpen, ", "), discoveryName,
		))
	}
	var left []string
	for _, thing := range things {
		if !given[thing.item.Ref] {
			left = append(left, thing.line)
		}
	}
	if len(left) > 0 {
		return store.AcceptedOpen{}, refuse(connect.CodeFailedPrecondition, fmt.Sprintf(
			"accept: contract %s has these open, each with the tool that settles it:\n- %s\nthe owner naming them in "+
				"accepting accepts the contract with them open",
			contract, strings.Join(left, "\n- "),
		))
	}
	return open.accepted(), nil
}

// acceptOpen is what stays open for an accept of a contract. Design is the design the accept is checked for, and ""
// for a contract read as staged 0, which holds nothing open. Discovery is true while no counted discovery reads the
// contract, as contractPassesOf counts them. Items are the open ledger items that name the contract, and Questions the
// unanswered questions that name it and are not closed by accept, each in the order the store and the ledger give.
type acceptOpen struct {
	contract, design string
	discovery        bool
	items            []ledgerItem
	questions        []store.DesignQuestion
}

// openThing pairs the owner's acceptance item with the refusal line naming the tool that settles it.
type openThing struct {
	item store.ContractLeft
	line string
}

// things returns each open thing in order: the discovery, the items, then the questions.
func (open acceptOpen) things() []openThing {
	var things []openThing
	if open.discovery {
		things = append(things, openThing{
			item: store.ContractLeft{
				Kind: discoveryName,
				Ref:  discoveryName,
				Text: "No completed steelman discovery has checked this agreement.",
			},
			line: fmt.Sprintf(
				"contract %s has no counted discovery; its steelman discovery has not returned, or returned BLOCKED; "+
					"design_steelman with contract %s runs its discovery pass, again after a BLOCKED one, and "+
					"design_stage shows a pass still running",
				open.contract, open.contract,
			),
		})
	}
	for _, item := range open.items {
		things = append(things, openThing{
			item: store.ContractLeft{Kind: "item", Ref: item.ID, Text: item.Impact},
			line: fmt.Sprintf("item %s is open and names %s; design_dispose stores its disposition", item.ID,
				contractNameOf(namedContractOf(item, open.contract))),
		})
	}
	for _, question := range open.questions {
		ref := questionName(question.Seq)
		things = append(things, openThing{
			item: store.ContractLeft{Kind: store.LeftQuestion, Ref: ref, Text: question.Text},
			line: fmt.Sprintf("%s is unanswered and names %s; design_answer answers it", ref,
				contractNameOf(question.Contract)),
		})
	}
	return things
}

// accepted returns the AcceptedOpen of every open thing of open: what an accept naming all of them accepts open.
func (open acceptOpen) accepted() store.AcceptedOpen {
	accepted := store.AcceptedOpen{Design: open.design, Discovery: open.discovery}
	for _, item := range open.items {
		accepted.Items = append(accepted.Items, item.ID)
	}
	for _, question := range open.questions {
		accepted.Questions = append(accepted.Questions, question.Seq)
	}
	return accepted
}

// questionName returns the id a question is named by in accepting and in a refusal, Q followed by its seq.
func questionName(seq int64) string {
	return fmt.Sprintf("Q%d", seq)
}

// openOfAccept returns what stays open for an accept of the contract, as AcceptCheck describes. It returns the zero
// acceptOpen for a contract read as staged 0, which no rule checks, and a contract no one holds is not found.
func (s *Service) openOfAccept(ctx context.Context, contract string) (acceptOpen, error) {
	staged, err := s.cfg.Store.ContractStaged(ctx, contract)
	switch {
	case errors.Is(err, store.ErrNoContract):
		return acceptOpen{}, errors.Join(connect.NewError(connect.CodeNotFound, err))
	case err != nil:
		return acceptOpen{}, internalError(err)
	case !staged:
		return acceptOpen{}, nil
	}
	design, err := s.designOf(ctx, contract)
	if err != nil {
		return acceptOpen{}, err
	}
	discovery, err := s.discoveryOpen(ctx, design, contract)
	if err != nil {
		return acceptOpen{}, internalError(err)
	}
	ledger, err := s.ledgerOf(ctx, design)
	if err != nil {
		return acceptOpen{}, internalError(err)
	}
	open := acceptOpen{contract: contract, design: design, discovery: discovery}
	for _, item := range ledger {
		if item.Disposition == store.DispositionOpen && itemNamesContract(item, contract) {
			open.items = append(open.items, item)
		}
	}
	questions, err := s.cfg.Store.DesignQuestions(ctx, design)
	if err != nil {
		return acceptOpen{}, internalError(fmt.Errorf("list questions of design %s: %w", design, err))
	}
	for _, question := range questions {
		// A question the owner accepted open is closed, so it is no longer open, though it has no answer.
		if question.Answered.IsZero() && question.ClosedBy == "" && namesContract(question.Contract, contract) {
			open.questions = append(open.questions, question)
		}
	}
	return open, nil
}

// discoveryOpen reports whether the discovery of contract in design is open: true while no counted discovery reads
// contract, as contractPassesOf counts them.
func (s *Service) discoveryOpen(ctx context.Context, design, contract string) (bool, error) {
	steps, err := s.cfg.Store.DesignSteps(ctx, design)
	if err != nil {
		return false, fmt.Errorf("list steps of design %s: %w", design, err)
	}
	passes, err := contractPassesOf(ctx, s.cfg.Store, steps, contract)
	if err != nil {
		return false, err
	}
	return len(passes.discovery) == 0, nil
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

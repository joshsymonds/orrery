package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrContractState reports that a contract is in a state the change does not apply to.
var ErrContractState = errors.New("contract is in another state")

// ContractDraftState is the State a ContractStateError names for an id that a draft holds, which is no contract yet.
const ContractDraftState = "draft"

// ContractStateError reports that Contract is in State, a state the change does not apply to, or a draft when State is
// ContractDraftState. It matches ErrContractState.
type ContractStateError struct{ Contract, State string }

func (e *ContractStateError) Error() string {
	return fmt.Sprintf("contract %s is %s: %v", e.Contract, e.State, ErrContractState)
}

// Unwrap returns ErrContractState.
func (e *ContractStateError) Unwrap() error { return ErrContractState }

// WorkingConversationError reports that the session writing a version of Contract is Session, not Working, the working
// conversation of Design, the design the contract is in (the contract itself when it is in no design).
type WorkingConversationError struct{ Contract, Design, Session, Working string }

func (e *WorkingConversationError) Error() string {
	return fmt.Sprintf("contract %s: session %s is not the working conversation %s of design %s",
		e.Contract, e.Session, e.Working, e.Design)
}

// ErrContractVersion reports that the version a revision names is not the one after the contract's newest version.
var ErrContractVersion = errors.New("contract version moved")

// ErrOpenDecisions reports that a contract has decisions with no answer. Its message ends with the open ids.
var ErrOpenDecisions = errors.New("contract has unanswered decisions")

// ErrContractEpic reports that an epic already holds the id of the contract.
var ErrContractEpic = errors.New("an epic holds the contract's id")

// ContractAccepted is the state of a contract whose decisions are all answered and whose version is frozen.
const ContractAccepted = "accepted"

// ContractSetAside is the state of a contract its conversation or its owner has set aside.
const ContractSetAside = "set_aside"

// AcceptedOpen is what the owner accepted a contract with open. Design is the design the accept was made for. Items are
// the ledger item ids, Questions the seqs of the design questions, and Discovery is true when the owner accepted a
// design with no counted discovery. The zero AcceptedOpen accepts nothing open.
type AcceptedOpen struct {
	Design    string
	Items     []string
	Questions []int64
	Discovery bool
}

// IsZero reports whether a is the zero AcceptedOpen, which accepts nothing open.
func (a AcceptedOpen) IsZero() bool {
	return a.Design == "" && len(a.Items) == 0 && len(a.Questions) == 0 && !a.Discovery
}

// acceptedOpenStored is the JSON object an accepted_open column holds. The design is not stored: the state's contract
// names it.
type acceptedOpenStored struct {
	Items     []string `json:"items"`
	Questions []int64  `json:"questions"`
	Discovery bool     `json:"discovery"`
}

// decodeAcceptedOpen returns the AcceptedOpen that stored, an accepted_open column's value, holds. An empty column
// decodes to the zero AcceptedOpen. Its Design is left empty.
func decodeAcceptedOpen(stored string) (AcceptedOpen, error) {
	if stored == "" {
		return AcceptedOpen{}, nil
	}
	var wire acceptedOpenStored
	if err := json.Unmarshal([]byte(stored), &wire); err != nil {
		return AcceptedOpen{}, fmt.Errorf("decode accepted open: %w", err)
	}
	return AcceptedOpen{Items: wire.Items, Questions: wire.Questions, Discovery: wire.Discovery}, nil
}

// encodeAcceptedOpen returns the accepted_open column's value for open: the empty string when open accepts nothing
// open, and otherwise the JSON object decodeAcceptedOpen reads back. Its Design is not stored.
func encodeAcceptedOpen(open AcceptedOpen) (string, error) {
	if len(open.Items) == 0 && len(open.Questions) == 0 && !open.Discovery {
		return "", nil
	}
	stored := acceptedOpenStored{Items: open.Items, Questions: open.Questions, Discovery: open.Discovery}
	raw, err := json.Marshal(stored)
	if err != nil {
		return "", fmt.Errorf("encode accepted open: %w", err)
	}
	return string(raw), nil
}

// ContractChange is a change of a contract's state. Session is the sessions row id of the session that makes it, and
// "" for the owner. Words are what the session said. Base is the commit an accept stores as the contract's base, and
// Maker is who the change is made for, stored with the state; the changes that store no base leave it "", and the
// changes that store no maker leave it the zero StageMaker. Open is what an accept accepts open, the zero AcceptedOpen
// for none.
type ContractChange struct {
	Session, Words, Base string
	Maker                StageMaker
	Open                 AcceptedOpen
	At                   int64
}

// ReviseContract appends revision as the next version of the contract id, and deletes the contract's working copy in the
// same write. It returns an error that matches ErrNoContract when no contract has id, ErrContractState unless the
// contract is proposed, a *WorkingConversationError unless revision.Writer is the working conversation of the design the
// contract is in, and ErrContractVersion unless revision.Version is one after the newest version. It appends no state.
func (s *Store) ReviseContract(ctx context.Context, id string, revision ContractVersion) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		listing, err := readContractListing(ctx, queries, id)
		if err != nil {
			return err
		}
		if listing.State != ContractProposed {
			return &ContractStateError{Contract: id, State: listing.State}
		}
		if writerErr := requireWorkingWriter(ctx, queries, id, revision.Writer); writerErr != nil {
			return writerErr
		}
		if revision.Version != listing.Version+1 {
			return fmt.Errorf(
				"contract %s has version %d, not %d: %w",
				id,
				listing.Version,
				revision.Version,
				ErrContractVersion,
			)
		}
		err = insertContractVersion(ctx, queries, id, revision)
		if err != nil {
			return err
		}
		err = queries.DeleteContractWorking(ctx, id)
		if err != nil {
			return fmt.Errorf("delete working copy of contract %s: %w", id, err)
		}
		return nil
	})
}

// requireWorkingWriter returns a *WorkingConversationError unless writer is the working conversation of the design the
// contract id is in, which is the contract itself when it is in no design, since a contract in no design reads as a
// design of one (requireDesignWriter). Read with queries.
func requireWorkingWriter(ctx context.Context, queries *sqlcgen.Queries, id, writer string) error {
	design, err := contractDesignOf(ctx, queries, id)
	if err != nil {
		return err
	}
	if design == "" {
		design = id
	}
	return requireDesignWriter(ctx, queries, design, id, writer)
}

// requireDesignWriter returns a *WorkingConversationError naming contract unless writer is the working conversation of
// design. The working conversation is the design's newest conversation (readDesignConversation), so a session the
// owner's Continue started writes the design and its contracts, and the session it replaced no longer does. Read with
// queries.
func requireDesignWriter(ctx context.Context, queries *sqlcgen.Queries, design, contract, writer string) error {
	working, err := readDesignConversation(ctx, queries, design)
	if err != nil {
		return fmt.Errorf("read working conversation of design %s: %w", design, err)
	}
	if writer != working {
		return &WorkingConversationError{Contract: contract, Design: design, Session: writer, Working: working}
	}
	return nil
}

// AcceptContract accepts the contract id at its newest version. If it has a Plan, ErrDeliveryBeginRequired directs
// acceptance through DecideDelivery instead. It returns an error that matches ErrNoContract when no
// contract has id, ErrContractState unless the contract is proposed, and an error that matches ErrOpenDecisions, ending
// with the open ids joined by ", ", while a decision of the newest version has no answer. In the same write it stores
// what change.Open names: the accepted state keeps the open set, each of its items gets a disposition accepted_as_risk
// of its design with change's words as the reason, and each of its questions is closed by the accept, answered with
// change's words, unless a question is already answered, which refuses the whole accept and stores nothing.
func (s *Store) AcceptContract(ctx context.Context, id string, change ContractChange) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		var bound bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM delivery_agreements WHERE contract = $1)`, id).
			Scan(&bound)
		if err != nil {
			return fmt.Errorf("read agreement binding for %s: %w", id, err)
		}
		if bound {
			return fmt.Errorf("contract %s: %w", id, ErrDeliveryBeginRequired)
		}
		queries := sqlcgen.New(db)
		listing, err := readContractListing(ctx, queries, id)
		if err != nil {
			return err
		}
		return acceptContract(ctx, queries, listing, change)
	})
}

// acceptContract freezes the proposal and records anything accepted open inside the caller's write.
func acceptContract(
	ctx context.Context,
	queries *sqlcgen.Queries,
	listing ContractListing,
	change ContractChange,
) error {
	id := listing.ID
	if listing.State != ContractProposed {
		return &ContractStateError{Contract: id, State: listing.State}
	}
	newest, err := queries.GetContractVersion(ctx, sqlcgen.GetContractVersionParams{
		Contract: id, Version: listing.Version,
	})
	if err != nil {
		return fmt.Errorf("read version %d of contract %s: %w", listing.Version, id, err)
	}
	decisions, err := decodeList[ContractDecision](newest.Decisions)
	if err != nil {
		return fmt.Errorf("decode decisions of version %d of contract %s: %w", listing.Version, id, err)
	}
	var open []string
	for _, decision := range decisions {
		if decision.Answer == "" {
			open = append(open, decision.ID)
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("contract %s: %w: %s", id, ErrOpenDecisions, strings.Join(open, ", "))
	}
	return recordContractAcceptance(ctx, queries, listing, change)
}

func recordContractAcceptance(
	ctx context.Context,
	queries *sqlcgen.Queries,
	listing ContractListing,
	change ContractChange,
) error {
	err := appendContractState(withEpicEvent(ctx), queries, listing.ID, ContractAccepted, listing.Version, change)
	if err != nil {
		return err
	}
	return recordAcceptedOpen(ctx, queries, change)
}

// recordAcceptedOpen stores what change accepts open, with queries: a disposition accepted_as_risk for each item
// change.Open names, numbered as AddDesignDisposition numbers it, and each question change.Open names closed by the
// accept. The dispositions and questions are of change.Open.Design, the design the accept was made for. It returns the
// first error of the writes.
func recordAcceptedOpen(ctx context.Context, queries *sqlcgen.Queries, change ContractChange) error {
	design := change.Open.Design
	for _, item := range change.Open.Items {
		if err := addDesignDisposition(ctx, queries, DesignDisposition{
			Design: design, Item: item, Disposition: DispositionAcceptedAsRisk, Reason: change.Words,
			Maker: change.Maker, Session: change.Session, At: time.Unix(change.At, 0),
		}); err != nil {
			return fmt.Errorf("accept item %s of design %s: %w", item, design, err)
		}
	}
	for _, seq := range change.Open.Questions {
		if err := closeQuestionByAccept(ctx, queries, design, seq, change); err != nil {
			return err
		}
	}
	return nil
}

// SetAsideContract sets the contract id aside at its newest version. It returns an error that matches ErrNoContract
// when no contract has id, ErrContractEpic when an epic holds an accepted contract's id, ErrContractDelivery
// when its Plan has begun, and ErrContractState for any state other than proposed or accepted.
func (s *Store) SetAsideContract(ctx context.Context, id string, change ContractChange) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		listing, err := readContractListing(ctx, queries, id)
		if err != nil {
			return err
		}
		if listing.State != ContractProposed && listing.State != ContractAccepted {
			return &ContractStateError{Contract: id, State: listing.State}
		}
		if listing.State == ContractAccepted {
			epics, countErr := queries.CountEpic(ctx, id)
			if countErr != nil {
				return fmt.Errorf("count epic %s: %w", id, countErr)
			}
			if epics > 0 {
				return fmt.Errorf("contract %s: %w", id, ErrContractEpic)
			}
			var begun bool
			err = db.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM delivery_decisions WHERE contract = $1 AND action = $2
			)`, id, deliveryBegin).Scan(&begun)
			if err != nil {
				return fmt.Errorf("read delivery of contract %s: %w", id, err)
			}
			if begun {
				return fmt.Errorf("contract %s: %w", id, ErrContractDelivery)
			}
		}
		return appendContractState(withEpicEvent(ctx), queries, id, ContractSetAside, listing.Version, change)
	})
}

// ReopenContract reopens the contract id, set aside, as proposed at its newest version. It returns an error that matches
// ErrNoContract when no contract has id and ErrContractState unless the contract is set aside.
func (s *Store) ReopenContract(ctx context.Context, id string, change ContractChange) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		listing, err := readContractListing(ctx, queries, id)
		if err != nil {
			return err
		}
		if listing.State != ContractSetAside {
			return &ContractStateError{Contract: id, State: listing.State}
		}
		return appendContractState(withEpicEvent(ctx), queries, id, ContractProposed, listing.Version, change)
	})
}

// readContractListing returns the listing of the contract id, read with queries. It returns an error that matches
// ErrNoContract when no contract has id.
func readContractListing(ctx context.Context, queries *sqlcgen.Queries, id string) (ContractListing, error) {
	row, err := queries.GetContractListing(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ContractListing{}, fmt.Errorf("contract %s: %w", id, ErrNoContract)
	}
	if err != nil {
		return ContractListing{}, fmt.Errorf("read contract %s: %w", id, err)
	}
	return contractListingOf(row), nil
}

// insertContractVersion appends revision to the contract id as version revision.Version, with its open decision count.
func insertContractVersion(ctx context.Context, queries *sqlcgen.Queries, id string, revision ContractVersion) error {
	decisions, err := encodeList(revision.Decisions)
	if err != nil {
		return fmt.Errorf("encode decisions of contract %s: %w", id, err)
	}
	changedRows, err := encodeList(revision.ChangedRows)
	if err != nil {
		return fmt.Errorf("encode changed rows of contract %s: %w", id, err)
	}
	changedSections, err := encodeList(revision.ChangedSections)
	if err != nil {
		return fmt.Errorf("encode changed sections of contract %s: %w", id, err)
	}
	var open int64
	for _, decision := range revision.Decisions {
		if decision.Answer == "" {
			open++
		}
	}
	if err = queries.InsertContractVersion(ctx, sqlcgen.InsertContractVersionParams{
		Contract:        id,
		Version:         revision.Version,
		Repository:      revision.Repository,
		Title:           revision.Title,
		Care:            revision.Care,
		Body:            revision.Body,
		Decisions:       decisions,
		OpenDecisions:   open,
		Words:           revision.Words,
		Writer:          revision.Writer,
		At:              revision.At,
		ChangedRows:     changedRows,
		ChangedSections: changedSections,
	}); err != nil {
		return fmt.Errorf("insert version %d of contract %s: %w", revision.Version, id, err)
	}
	return nil
}

// appendContractState records state as the next state of the contract id, entered at version by the session of change
// with its words, base and what it accepted open at its time. A change that names a maker stores the maker's columns
// with the state, in the same write.
func appendContractState(
	ctx context.Context, queries *sqlcgen.Queries, id, state string, version int64, change ContractChange,
) error {
	count, err := queries.CountContractStates(ctx, id)
	if err != nil {
		return fmt.Errorf("count states of contract %s: %w", id, err)
	}
	seq := count + 1
	acceptedOpen, err := encodeAcceptedOpen(change.Open)
	if err != nil {
		return fmt.Errorf("encode accepted open of state %s of contract %s: %w", state, id, err)
	}
	if err = queries.InsertContractState(ctx, sqlcgen.InsertContractStateParams{
		Contract:     id,
		Seq:          seq,
		State:        state,
		Version:      version,
		Session:      change.Session,
		Words:        change.Words,
		At:           change.At,
		Base:         change.Base,
		AcceptedOpen: acceptedOpen,
	}); err != nil {
		return fmt.Errorf("insert state %s of contract %s: %w", state, id, err)
	}
	if change.Maker.Kind == "" {
		return nil
	}
	if err = queries.SetContractStateMaker(ctx, sqlcgen.SetContractStateMakerParams{
		Maker:       change.Maker.Kind,
		Quote:       change.Maker.Quote,
		MakerReason: change.Maker.Reason,
		Delegation:  change.Maker.Delegation,
		Contract:    id,
		Seq:         seq,
	}); err != nil {
		return fmt.Errorf("set maker of state %s of contract %s: %w", state, id, err)
	}
	return nil
}

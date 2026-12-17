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

// PhaseHeld is the phase of an epic that holds. A held epic waits for the contracts it starts after to end, and it
// starts only when StartHeldEpic starts it. An epic created with no predecessor never holds.
const PhaseHeld = "held"

// HeldLabel is the label of the question AskHeldEpic opens on a held epic, as GapsLabel labels the gaps question.
const HeldLabel = "held"

// ChoiceStart is the choice a held epic's question offers to start the epic, beside ChoiceClose to close it.
const ChoiceStart = "start"

// ErrNoDesign reports that no design has the id asked for.
var ErrNoDesign = errors.New("no design")

// ErrDesignExists reports that a design already has the id CreateDesign was given.
var ErrDesignExists = errors.New("design id already held")

// ErrDesignMember reports that a contract a design call names is not a member of that design: neither a contract of it
// nor a draft that joins it.
var ErrDesignMember = errors.New("contract not in design")

// ErrDesignAcross reports that a starts-after edge names a contract or draft of another design. No edge crosses
// designs.
var ErrDesignAcross = errors.New("starts-after edge across designs")

// ErrDesignCycle reports that a starts-after edge would close a cycle of starts-after edges.
var ErrDesignCycle = errors.New("starts-after edges form a cycle")

// ErrNoDesignEdge reports that a starts-after edge RemoveDesignEdge was asked to remove is not stored.
var ErrNoDesignEdge = errors.New("no such starts-after edge")

// ErrNotHeld reports that an epic a held-epic call names is not held.
var ErrNotHeld = errors.New("epic not held")

// DesignIdea is what was asked for a design, as the Director wrote it: Text, the owner's messages it came from as
// Messages, the sessions row id of the session that wrote it as Writer, and when it was written as At. A design with no
// idea holds the zero DesignIdea: Text "", Messages nil and At the zero time.
type DesignIdea struct {
	Text     string
	Messages []time.Time
	Writer   string
	At       time.Time
}

// Design is one design as its record holds it: its id, its title, its working conversation, the orrery name of the host
// its steps run on, when it was made and its idea. The working conversation is the session of the design's newest
// design_conversations row, or else the sessions row that wrote the design, as DesignConversation names it. Host is ""
// only for a design stored with no host, until NameUnhostedDesigns names it.
type Design struct {
	ID, Title, Conversation, Host string
	Created                       time.Time
	Idea                          DesignIdea
	// Delivery reserves one agreement slot when the controller creates the Design.
	Delivery bool
}

// DesignEdgeReason is one contract a contract starts after, with the reason it starts after it, "" when none is given.
type DesignEdgeReason struct {
	After, Reason string
}

// DesignContract is one contract of a design as the design's record shows it. Position is its place in the design's
// order, and After names the contracts and drafts it starts after, with StartsAfter giving the same edges each with its
// reason, in the same order. Epic and EpicPhase name the epic the contract has, and are "" when it has none.
type DesignContract struct {
	ID, Title, Repository, State string
	Position                     int64
	After                        []string
	StartsAfter                  []DesignEdgeReason
	Epic, EpicPhase              string
}

// DesignDraft is one draft of a design as the design's record shows it: the draft, with After naming the contracts and
// drafts it starts after and StartsAfter giving the same edges each with its reason, in the same order.
type DesignDraft struct {
	ContractDraft
	After       []string
	StartsAfter []DesignEdgeReason
}

// DesignRecord is a design with its contracts in position order. OfOne reports whether the design has exactly one
// contract, and State is the design's state as DesignState derives it from the record. Drafts are the design's
// drafts, ordered by created and then id, apart from its contracts. A starts-after edge joins any two of the design's
// contracts and drafts, so the After of a contract and of a draft may each name either.
type DesignRecord struct {
	Design
	DeliveryState string
	OfOne         bool
	State         string
	Contracts     []DesignContract
	Drafts        []DesignDraft
}

// HeldPredecessor is a contract that a held epic starts after: its id, its newest state and when that state was
// written, and the phase of the epic it has and when the epic entered that phase. EpicPhase is "" and PhaseAt the zero
// time when the contract has no epic. A predecessor that is still a draft has ContractState ContractDraftState, and
// StateAt when the draft was first written.
type HeldPredecessor struct {
	Contract, ContractState, EpicPhase string
	StateAt, PhaseAt                   time.Time
}

// HeldQuestion is the newest held question of a held epic: its seq, its text, its state (QuestionOpen,
// QuestionAnswered or QuestionOvertaken) and the choice it was answered with, "" unless it was answered. It is the zero
// HeldQuestion when the epic has no held question.
type HeldQuestion struct {
	Seq                 int64
	Text, State, Choice string
}

// HeldEpic is a held epic as the held list shows it: its id, its repository and host, the contracts it starts after,
// and its newest held question.
type HeldEpic struct {
	ID, Repository, Host string
	Predecessors         []HeldPredecessor
	Question             HeldQuestion
	// Plan is the revision that owns this hold, zero for a contract-order hold.
	Plan   int64
	Paused bool
	Told   string
}

// CreateDesign stores the design as a new design. It stores the design's ID, Title, Conversation, Host, Created and
// Idea, and returns an error that matches ErrDesignExists, and stores nothing, when a design or a contract already has
// the design's ID.
func (s *Store) CreateDesign(ctx context.Context, design Design) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		held, err := designIDHeld(ctx, queries, design.ID)
		if err != nil {
			return err
		}
		if held {
			return fmt.Errorf("design %s: %w", design.ID, ErrDesignExists)
		}
		messages, err := encodeIdeaMessages(design.Idea.Messages)
		if err != nil {
			return fmt.Errorf("encode idea of design %s: %w", design.ID, err)
		}
		if err = queries.InsertDesign(ctx, sqlcgen.InsertDesignParams{
			ID: design.ID, Title: design.Title, Conversation: design.Conversation, Created: design.Created.Unix(),
			Host: design.Host, Idea: design.Idea.Text, IdeaMessages: messages, IdeaWriter: design.Idea.Writer,
			IdeaAt: ideaUnix(design.Idea.At),
		}); err != nil {
			return fmt.Errorf("insert design %s: %w", design.ID, err)
		}
		if design.Delivery {
			if _, err = db.ExecContext(
				ctx,
				`INSERT INTO delivery_designs (design) VALUES ($1)`,
				design.ID,
			); err != nil {
				return fmt.Errorf("register delivery design %s: %w", design.ID, err)
			}
		}
		return nil
	})
}

// encodeIdeaMessages returns messages as the JSON array of unix seconds the design's idea columns hold. It is "[]" for
// no messages.
func encodeIdeaMessages(messages []time.Time) (string, error) {
	seconds := make([]int64, 0, len(messages))
	for _, message := range messages {
		seconds = append(seconds, message.Unix())
	}
	encoded, err := json.Marshal(seconds)
	if err != nil {
		return "", fmt.Errorf("marshal idea messages: %w", err)
	}
	return string(encoded), nil
}

// ideaUnix returns at in unix seconds, or 0 when at is the zero time, which the idea columns hold for no idea.
func ideaUnix(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

// SetDesignIdea replaces the idea of the design with the given id: its text, its messages, the sessions row that wrote
// it and when it was written. It returns an error that matches ErrNoDesign when no design has the id, and stores
// nothing then.
func (s *Store) SetDesignIdea(ctx context.Context, id string, idea DesignIdea) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireDesign(ctx, queries, id); err != nil {
			return err
		}
		messages, err := encodeIdeaMessages(idea.Messages)
		if err != nil {
			return fmt.Errorf("encode idea of design %s: %w", id, err)
		}
		if err = queries.UpdateDesignIdea(ctx, sqlcgen.UpdateDesignIdeaParams{
			Idea: idea.Text, IdeaMessages: messages, IdeaWriter: idea.Writer, IdeaAt: ideaUnix(idea.At), ID: id,
		}); err != nil {
			return fmt.Errorf("update idea of design %s: %w", id, err)
		}
		return nil
	})
}

// NameUnhostedDesigns writes name into the host of each design whose host is "" and returns how many designs it named.
// It refuses an empty name with an error and writes nothing.
func (s *Store) NameUnhostedDesigns(ctx context.Context, name string) (int64, error) {
	if name == "" {
		return 0, errors.New("name unhosted designs: host name is empty")
	}
	var named int64
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.NameUnhostedDesigns(ctx, name)
		if err != nil {
			return fmt.Errorf("name unhosted designs %s: %w", name, err)
		}
		named = rows
		return nil
	})
	if err != nil {
		return 0, err
	}
	return named, nil
}

// Design returns the design with the given id, with its contracts in position order and its State as DesignState
// derives it from them. A contract in no design reads as a design of one. It returns an error that matches ErrNoDesign
// when neither a design nor a contract in no design has the id.
func (s *Store) Design(ctx context.Context, id string) (DesignRecord, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DesignRecord{}, fmt.Errorf("begin design read: %w", err)
	}
	record, err := designWithDelivery(ctx, tx, id)
	if err != nil {
		return DesignRecord{}, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return DesignRecord{}, fmt.Errorf("end design read: %w", err)
	}
	return record, nil
}

// Designs returns every design: the real designs by created and then id, then each contract in no design as a design
// of one, by the contract's created and then id. Each is read as Design returns it.
func (s *Store) Designs(ctx context.Context) ([]DesignRecord, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin designs read: %w", err)
	}
	records, err := designsWithDelivery(ctx, tx)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end designs read: %w", err)
	}
	return records, nil
}

// Design returns the design with the given id as Store.Design does, read through the Reader.
func (r *Reader) Design(ctx context.Context, id string) (DesignRecord, error) {
	var record DesignRecord
	err := r.readEngineDB(ctx, func(db sqlcgen.DBTX) error {
		var readErr error
		record, readErr = designWithDelivery(ctx, db, id)
		return readErr
	})
	return record, err
}

// Designs returns every design as Store.Designs does, read through the Reader.
func (r *Reader) Designs(ctx context.Context) ([]DesignRecord, error) {
	var records []DesignRecord
	err := r.readEngineDB(ctx, func(db sqlcgen.DBTX) error {
		var readErr error
		records, readErr = designsWithDelivery(ctx, db)
		return readErr
	})
	return records, err
}

// ProposeContractInDesign proposes the contract id as ProposeContract does, and adds it to the design at the end of
// the design's order, at the position after the design's highest. The contract takes the id of its draft, so it keeps
// the starts-after edges the draft had in the design, on either side; edges the draft had in another design are deleted
// in the same write. It returns an error that matches ErrNoDesign when no design has the design id, a
// *WorkingConversationError when the proposal's writer is not the design's working conversation, and the error
// ProposeContract returns when it returns one. An agreement proposal or a Design already bound to a Plan refuses
// a sibling with ErrDesignAgreement. It stores nothing on an error.
func (s *Store) ProposeContractInDesign(ctx context.Context, designID, id string, proposal ContractVersion) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireDesign(ctx, queries, designID); err != nil {
			return err
		}
		if err := requireDesignWriter(ctx, queries, designID, id, proposal.Writer); err != nil {
			return err
		}
		if err := proposeContract(ctx, queries, designID, id, proposal); err != nil {
			return err
		}
		highest, err := queries.MaxDesignPosition(ctx, designID)
		if err != nil {
			return fmt.Errorf("read highest position of design %s: %w", designID, err)
		}
		if err = queries.InsertDesignContract(ctx, sqlcgen.InsertDesignContractParams{
			Contract: id, Design: designID, Position: highest + 1, Added: proposal.At,
		}); err != nil {
			return fmt.Errorf("add contract %s to design %s: %w", id, designID, agreementWriteError(err))
		}
		return nil
	})
}

// AddDesignEdge records at the given time that a contract starts after another, both of one design, with reason as
// why. Either side is a contract of the design or a draft that joins it (memberDesignOf), so a design's order can be
// recorded before its contracts are proposed. It returns an error that matches ErrNoDesign when no design has the
// design id, ErrDesignMember when the contract is not in the design or the after contract is in no design,
// ErrDesignAcross when the after contract is in another design, and ErrDesignCycle when the edge would close a cycle of
// starts-after edges, a self edge included. An edge already stored has its reason replaced when reason is not empty,
// and writes nothing when it is empty; either way it returns nil. It stores nothing on an error.
func (s *Store) AddDesignEdge(ctx context.Context, designID, contract, after, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireDesign(ctx, queries, designID); err != nil {
			return err
		}
		own, err := memberDesignOf(ctx, queries, contract)
		if err != nil {
			return err
		}
		if own != designID {
			return fmt.Errorf("contract %s is not in design %s: %w", contract, designID, ErrDesignMember)
		}
		owner, err := memberDesignOf(ctx, queries, after)
		if err != nil {
			return err
		}
		if owner == "" {
			return fmt.Errorf("contract %s is not in design %s: %w", after, designID, ErrDesignMember)
		}
		if owner != designID {
			return fmt.Errorf(
				"contract %s of design %s starts after contract %s of design %s: %w",
				contract, designID, after, owner, ErrDesignAcross,
			)
		}
		edges, err := queries.ListDesignEdges(ctx, designID)
		if err != nil {
			return fmt.Errorf("list edges of design %s: %w", designID, err)
		}
		if hasDesignEdge(edges, contract, after) {
			return setDesignEdgeReason(ctx, queries, designID, contract, after, reason)
		}
		if path := startsAfterPath(edges, after, contract); path != nil {
			cycle := append([]string{contract}, path...)
			return fmt.Errorf("design %s: %s: %w", designID, strings.Join(cycle, " -> "), ErrDesignCycle)
		}
		if err = queries.InsertDesignEdge(ctx, sqlcgen.InsertDesignEdgeParams{
			Design: designID, Contract: contract, After: after, Created: at.Unix(), Reason: reason,
		}); err != nil {
			return fmt.Errorf("insert edge of contract %s in design %s: %w", contract, designID, err)
		}
		return nil
	})
}

// heldUnorderedDecision is the id of the decision RemoveDesignEdge appends to a held epic whose starts-after edge it
// removes.
const heldUnorderedDecision = "held-unordered"

// RemoveDesignEdge deletes at the given time the stored edge that contract starts after after, in design designID. It
// returns an error that matches ErrNoDesign when no design has the design id, and ErrNoDesignEdge, naming both
// contracts, when the design stores no such edge. When the contract's epic is held, the same write appends to it the
// decision held-unordered, made by maker, whose text names after and the design. That write moves the held epic's
// revision, so the held pass reads its predecessors again: it starts once those left have shipped, as at any check,
// and starts at once when none is left. It stores nothing on an error.
func (s *Store) RemoveDesignEdge(
	ctx context.Context,
	designID, contract, after string,
	maker Maker,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireDesign(ctx, queries, designID); err != nil {
			return err
		}
		removed, err := queries.DeleteDesignEdge(ctx, sqlcgen.DeleteDesignEdgeParams{
			Design: designID, Contract: contract, After: after,
		})
		if err != nil {
			return fmt.Errorf("delete edge of contract %s in design %s: %w", contract, designID, err)
		}
		if removed == 0 {
			return fmt.Errorf(
				"design %s: contract %s does not start after contract %s: %w",
				designID,
				contract,
				after,
				ErrNoDesignEdge,
			)
		}
		head, err := queries.GetEpic(ctx, contract)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read epic %s: %w", contract, err)
		}
		if head.Phase != PhaseHeld {
			return nil
		}
		text := fmt.Sprintf(
			"No longer starts after %s: its starts-after edge in design %s was removed.",
			after,
			designID,
		)
		if _, err = appendDecision(ctx, queries, contract, heldUnorderedDecision, text, 0, maker, "", at); err != nil {
			return fmt.Errorf("record removed edge of held epic %s: %w", contract, err)
		}
		return nil
	})
}

// setDesignEdgeReason replaces the reason of the stored edge from contract to after of design designID with reason,
// and writes nothing when reason is "". It returns an error that names the contract and the design when the write fails.
func setDesignEdgeReason(
	ctx context.Context,
	queries *sqlcgen.Queries,
	designID, contract, after, reason string,
) error {
	if reason == "" {
		return nil
	}
	if err := queries.SetDesignEdgeReason(ctx, sqlcgen.SetDesignEdgeReasonParams{
		Reason: reason, Contract: contract, After: after,
	}); err != nil {
		return fmt.Errorf("set reason of edge of contract %s in design %s: %w", contract, designID, err)
	}
	return nil
}

// designIDHeld reports whether a design or a contract already holds id, read with queries.
func designIDHeld(ctx context.Context, queries *sqlcgen.Queries, id string) (bool, error) {
	designs, err := queries.CountDesign(ctx, id)
	if err != nil {
		return false, fmt.Errorf("count design %s: %w", id, err)
	}
	contracts, err := queries.CountContract(ctx, id)
	if err != nil {
		return false, fmt.Errorf("count contract %s: %w", id, err)
	}
	return designs > 0 || contracts > 0, nil
}

// requireDesign returns an error that matches ErrNoDesign when no design has id, read with queries.
func requireDesign(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	count, err := queries.CountDesign(ctx, id)
	if err != nil {
		return fmt.Errorf("count design %s: %w", id, err)
	}
	if count == 0 {
		return fmt.Errorf("design %s: %w", id, ErrNoDesign)
	}
	return nil
}

// contractDesignOf returns the id of the design the contract is in, or "" when it is in none, read with queries.
func contractDesignOf(ctx context.Context, queries *sqlcgen.Queries, contract string) (string, error) {
	design, err := queries.GetContractDesign(ctx, contract)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read design of contract %s: %w", contract, err)
	}
	return design, nil
}

// memberDesignOf returns the id of the design that id is a member of: the design the contract id is in
// (contractDesignOf), or else the design the draft id joins. It is "" when id is in no design: a contract proposed with
// none, a draft that joins none, or an id neither holds. Read with queries.
func memberDesignOf(ctx context.Context, queries *sqlcgen.Queries, id string) (string, error) {
	design, err := contractDesignOf(ctx, queries, id)
	if err != nil || design != "" {
		return design, err
	}
	draft, err := queries.GetContractDraft(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read design of draft %s: %w", id, err)
	}
	return draft.Design, nil
}

// deleteEdgesOutsideDesign deletes, with queries, every starts-after edge that names member on either side in a design
// other than designID. An edge joins two members of one design, so each write that settles the design of a draft, or of
// the contract proposed from it, calls it: an edge member had in a design it has left is deleted in that write, and
// none is left dangling. A designID of "" deletes every edge of member.
func deleteEdgesOutsideDesign(ctx context.Context, queries *sqlcgen.Queries, designID, member string) error {
	if err := queries.DeleteEdgesOutsideDesign(ctx, sqlcgen.DeleteEdgesOutsideDesignParams{
		Member: member, Design: designID,
	}); err != nil {
		return fmt.Errorf("delete edges of %s outside design %q: %w", member, designID, err)
	}
	return nil
}

// hasDesignEdge reports whether edges holds the edge that contract starts after after.
func hasDesignEdge(edges []sqlcgen.DesignEdge, contract, after string) bool {
	for _, edge := range edges {
		if edge.Contract == contract && edge.After == after {
			return true
		}
	}
	return false
}

// startsAfterShipped reports whether every contract the contract starts after has an epic in a phase that ships. A
// predecessor with no epic, one still a draft included, reads as phase "", which no shipped phase is, so it does not
// ship. Read with queries.
func startsAfterShipped(ctx context.Context, queries *sqlcgen.Queries, contract string) (bool, error) {
	phases, err := queries.ListContractPredecessors(ctx, contract)
	if err != nil {
		return false, fmt.Errorf("list predecessors of contract %s: %w", contract, err)
	}
	for _, phase := range phases {
		if !ShippedPhase(phase) {
			return false, nil
		}
	}
	return true, nil
}

// ShippedPhase reports whether phase is one an epic ends in having shipped its change: released, done or
// closed_shipped, or verifying, whose release has landed and is only read again (PhaseVerifying). It is the one
// definition of shipped that the hold of an epic at its creation, the start of a held epic and the design's state phrase
// read.
func ShippedPhase(phase string) bool {
	switch phase {
	case phaseReleased, phaseDone, PhaseClosedShipped, PhaseVerifying:
		return true
	}
	return false
}

// LivePhase reports whether an epic in phase is live: the engine works it on with no call. It is neither closed, held,
// nor one of the phases an epic ends or stops in: ended_with_gaps, done, released, stopped or verifying. clean is
// live, since an epic's release begins at once from it. A pass reads only a live epic for a stall, and a predecessor
// whose epic is live is under way (PredecessorStoppedShort). A verifying epic waits on its planner's resume, so it is
// not live.
func LivePhase(phase string) bool {
	if IsClosedPhase(phase) || phase == PhaseHeld {
		return false
	}
	switch phase {
	case phaseEndedWithGaps, phaseDone, phaseReleased, PhaseStopped, PhaseVerifying:
		return false
	}
	return true
}

// PredecessorStoppedShort reports whether predecessor, a contract a held epic starts after, has stopped short of
// shipping: its epic is not in a shipped phase (ShippedPhase), and nothing under way takes it there without a call.
// That is when its contract is set aside, when it has no epic, as one still a draft has none, or when its epic is
// neither live (LivePhase) nor held: ended_with_gaps, stopped, closed_superseded or closed_abandoned. A predecessor
// whose epic is live, or held itself after contracts of its own, is under way. It says when the steering conversation
// of the held epic hears about its predecessors; it judges nothing about whether the predecessor will ship.
func PredecessorStoppedShort(predecessor HeldPredecessor) bool {
	if ShippedPhase(predecessor.EpicPhase) {
		return false
	}
	return predecessor.ContractState == ContractSetAside || predecessor.EpicPhase == "" ||
		!LivePhase(predecessor.EpicPhase) && predecessor.EpicPhase != PhaseHeld
}

// startsAfterPath returns the contracts of a path of starts-after edges from the contract from to the contract to, both
// ends included, or nil when no path joins them. A contract from reaches to when from is to, so its path is [from].
func startsAfterPath(edges []sqlcgen.DesignEdge, from, to string) []string {
	afters := make(map[string][]string)
	for _, edge := range edges {
		afters[edge.Contract] = append(afters[edge.Contract], edge.After)
	}
	parent := map[string]string{from: from}
	queue := []string{from}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if node == to {
			var path []string
			for at := to; ; at = parent[at] {
				path = append([]string{at}, path...)
				if at == from {
					return path
				}
			}
		}
		for _, after := range afters[node] {
			if _, seen := parent[after]; seen {
				continue
			}
			parent[after] = node
			queue = append(queue, after)
		}
	}
	return nil
}

// readDesign returns the design with id, read with queries. A contract in no design with id reads as a design of one.
// It returns an error that matches ErrNoDesign when neither has id.
func readDesign(ctx context.Context, queries *sqlcgen.Queries, id string) (DesignRecord, error) {
	row, err := queries.GetDesign(ctx, id)
	if err == nil {
		return readDesignRows(ctx, queries, row)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return DesignRecord{}, fmt.Errorf("read design %s: %w", id, err)
	}
	lone, err := queries.GetLoneContract(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return DesignRecord{}, fmt.Errorf("design %s: %w", id, ErrNoDesign)
	}
	if err != nil {
		return DesignRecord{}, fmt.Errorf("read contract %s: %w", id, err)
	}
	conversation, err := workingConversation(ctx, queries, lone.ID, lone.Conversation)
	if err != nil {
		return DesignRecord{}, err
	}
	return designOfOne(
		Design{ID: lone.ID, Title: lone.Title, Conversation: conversation, Created: time.Unix(lone.Created, 0)},
		DesignContract{
			ID: lone.ID, Title: lone.Title, Repository: lone.Repository, State: lone.State, Position: 1,
			Epic: lone.Epic, EpicPhase: lone.EpicPhase,
		},
	), nil
}

// workingConversation returns the working conversation of design: the session of its newest design_conversations row,
// or else own, the conversation its record holds. Read with queries.
func workingConversation(ctx context.Context, queries *sqlcgen.Queries, design, own string) (string, error) {
	newest, err := queries.NewestDesignConversation(ctx, design)
	if errors.Is(err, sql.ErrNoRows) {
		return own, nil
	}
	if err != nil {
		return "", fmt.Errorf("read newest conversation of design %s: %w", design, err)
	}
	return newest.Session, nil
}

// readDesigns returns every design as Store.Designs does, read with queries.
func readDesigns(ctx context.Context, queries *sqlcgen.Queries) ([]DesignRecord, error) {
	rows, err := queries.ListDesigns(ctx)
	if err != nil {
		return nil, fmt.Errorf("list designs: %w", err)
	}
	records := make([]DesignRecord, 0, len(rows))
	for _, row := range rows {
		record, readErr := readDesignRows(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		records = append(records, record)
	}
	lone, err := queries.ListLoneContracts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list contracts in no design: %w", err)
	}
	for _, row := range lone {
		conversation, convErr := workingConversation(ctx, queries, row.ID, row.Conversation)
		if convErr != nil {
			return nil, convErr
		}
		records = append(records, designOfOne(
			Design{ID: row.ID, Title: row.Title, Conversation: conversation, Created: time.Unix(row.Created, 0)},
			DesignContract{
				ID: row.ID, Title: row.Title, Repository: row.Repository, State: row.State, Position: 1,
				Epic: row.Epic, EpicPhase: row.EpicPhase,
			},
		))
	}
	return records, nil
}

// readDesignRows returns the design row with its contracts in position order and its drafts in the order they were
// drafted, each with the contracts and drafts it starts after, and its State as DesignState derives it, read with
// queries.
func readDesignRows(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.Design) (DesignRecord, error) {
	members, err := queries.ListDesignContracts(ctx, row.ID)
	if err != nil {
		return DesignRecord{}, fmt.Errorf("list contracts of design %s: %w", row.ID, err)
	}
	edges, err := queries.ListDesignEdges(ctx, row.ID)
	if err != nil {
		return DesignRecord{}, fmt.Errorf("list edges of design %s: %w", row.ID, err)
	}
	draftRows, err := queries.ListDesignDrafts(ctx, row.ID)
	if err != nil {
		return DesignRecord{}, fmt.Errorf("list drafts of design %s: %w", row.ID, err)
	}
	afters := make(map[string][]string)
	startsAfter := make(map[string][]DesignEdgeReason)
	for _, edge := range edges {
		afters[edge.Contract] = append(afters[edge.Contract], edge.After)
		startsAfter[edge.Contract] = append(
			startsAfter[edge.Contract], DesignEdgeReason{After: edge.After, Reason: edge.Reason},
		)
	}
	conversation, err := workingConversation(ctx, queries, row.ID, row.Conversation)
	if err != nil {
		return DesignRecord{}, err
	}
	idea, err := readIdea(row)
	if err != nil {
		return DesignRecord{}, err
	}
	record := DesignRecord{
		Design: Design{
			ID: row.ID, Title: row.Title, Conversation: conversation, Host: row.Host,
			Created: time.Unix(row.Created, 0), Idea: idea,
		},
		OfOne: len(members) == 1,
	}
	for _, member := range members {
		record.Contracts = append(record.Contracts, DesignContract{
			ID: member.Contract, Title: member.Title, Repository: member.Repository, State: member.State,
			Position: member.Position, After: afters[member.Contract], StartsAfter: startsAfter[member.Contract],
			Epic: member.Epic, EpicPhase: member.EpicPhase,
		})
	}
	for _, draftRow := range draftRows {
		draft, convErr := contractDraftOf(draftRow)
		if convErr != nil {
			return DesignRecord{}, fmt.Errorf("read draft %s of design %s: %w", draftRow.ID, row.ID, convErr)
		}
		record.Drafts = append(record.Drafts, DesignDraft{
			ContractDraft: draft, After: afters[draft.ID], StartsAfter: startsAfter[draft.ID],
		})
	}
	record.State = DesignState(record)
	return record, nil
}

// readIdea returns the idea row holds in its idea columns. A design stored before those columns were added holds the
// defaults, which read as the zero DesignIdea: its Messages nil and its At the zero time. It returns an error when the
// stored messages are not a JSON array of unix seconds.
func readIdea(row sqlcgen.Design) (DesignIdea, error) {
	var seconds []int64
	if err := json.Unmarshal([]byte(row.IdeaMessages), &seconds); err != nil {
		return DesignIdea{}, fmt.Errorf("read idea messages of design %s: %w", row.ID, err)
	}
	idea := DesignIdea{Text: row.Idea, Writer: row.IdeaWriter}
	for _, second := range seconds {
		idea.Messages = append(idea.Messages, time.Unix(second, 0))
	}
	if row.IdeaAt != 0 {
		idea.At = time.Unix(row.IdeaAt, 0)
	}
	return idea, nil
}

// designOfOne returns the design of one of the design and its only contract, at position 1, with its State as
// DesignState derives it.
func designOfOne(design Design, contract DesignContract) DesignRecord {
	record := DesignRecord{Design: design, OfOne: true, Contracts: []DesignContract{contract}}
	record.State = DesignState(record)
	return record
}

// HeldEpics returns every held epic, oldest first and ties by id, each with its repository, its host and each
// predecessor's contract state and epic phase. Question is 0 and Answer "" until a held question is asked.
func (s *Store) HeldEpics(ctx context.Context) ([]HeldEpic, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin held epics read: %w", err)
	}
	held, err := readHeldEpics(ctx, tx)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end held epics read: %w", err)
	}
	return held, nil
}

// readHeldEpics reads a snapshot of each hold and its live predecessors.
func readHeldEpics(ctx context.Context, db sqlcgen.DBTX) ([]HeldEpic, error) {
	queries := sqlcgen.New(db)
	rows, err := queries.ListHeldEpics(ctx)
	if err != nil {
		return nil, fmt.Errorf("list held epics: %w", err)
	}
	held := make([]HeldEpic, 0, len(rows))
	for _, row := range rows {
		epic := HeldEpic{ID: row.ID, Repository: row.Repository, Host: row.Host}
		if holdErr := readDeliveryHold(ctx, db, &epic); holdErr != nil {
			return nil, holdErr
		}
		if epic.Plan != 0 {
			held = append(held, epic)
			continue
		}
		predecessors, listErr := queries.ListPredecessorStates(ctx, row.ID)
		if listErr != nil {
			return nil, fmt.Errorf("list predecessors of held epic %s: %w", row.ID, listErr)
		}
		epic.Question = HeldQuestion{
			Seq: row.Question, Text: row.QuestionText, State: row.QuestionState, Choice: row.Answer,
		}
		for _, predecessor := range predecessors {
			held := HeldPredecessor{
				Contract: predecessor.Contract, ContractState: predecessor.State, EpicPhase: predecessor.EpicPhase,
				StateAt: time.Unix(predecessor.StateAt, 0),
			}
			if predecessor.EpicPhase != "" {
				held.PhaseAt = time.Unix(predecessor.PhaseAt, 0)
			}
			epic.Predecessors = append(epic.Predecessors, held)
		}
		held = append(held, epic)
	}
	return held, nil
}

// heldStartDecision is the id of the decision StartHeldEpic appends to a held epic it starts.
const heldStartDecision = "held-start"

// StartHeldEpic starts read.ID only if its Plan matches the pre-fetch snapshot, all prerequisites still ship,
// and no pause intervenes. In one write its base and stored base become base, its phase
// becomes accepted at at, and orreryd appends a decision, held-start, whose text names base as origin's default branch,
// the commit the epic starts from, and why, the reason it starts, such as its last predecessor shipping or a start
// answer. A held question still open is overtaken in the same write, after held-start (overtakeQuestion): an answer of
// start would have closed it, so the epic starts without its answer. It returns an error that matches ErrNoEpic when no
// epic has the id, and ErrNotHeld when the epic is not held. It stores nothing on an error.
func (s *Store) StartHeldEpic(ctx context.Context, read HeldEpic, base, why string, at time.Time) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		if err := checkDeliveryStart(ctx, db, read); err != nil {
			return err
		}
		id, queries := read.ID, sqlcgen.New(db)
		started, err := queries.StartHeldEpic(ctx, sqlcgen.StartHeldEpicParams{Base: base, At: at.Unix(), ID: id})
		if err != nil {
			return fmt.Errorf("start held epic %s: %w", id, err)
		}
		if started == 0 {
			return heldEpicRefusal(ctx, queries, id)
		}
		text := fmt.Sprintf("Started at base %s, origin's default branch, %s.", base, why)
		if _, err = appendDecision(
			ctx, queries, id, heldStartDecision, text, 0, Maker{By: MakerOrreryd}, "", at,
		); err != nil {
			return fmt.Errorf("record start of held epic %s: %w", id, err)
		}
		return overtakeOpenQuestions(ctx, queries, id, overtaking{
			why:   fmt.Sprintf("the epic started at base %s %s, without its answer", base, why),
			takes: isHeldQuestion,
		}, at)
	})
}

// heldEpicRefusal returns the error StartHeldEpic returns for id when it started nothing: one that matches ErrNoEpic
// when no epic has id, and ErrNotHeld otherwise. Read with queries.
func heldEpicRefusal(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	count, err := queries.CountEpic(ctx, id)
	if err != nil {
		return fmt.Errorf("count epic %s: %w", id, err)
	}
	if count == 0 {
		return fmt.Errorf("epic %s: %w", id, ErrNoEpic)
	}
	return fmt.Errorf("epic %s: %w", id, ErrNotHeld)
}

package store

import (
	"context"
	"errors"
	"fmt"
	stdmaps "maps"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"

	"github.com/joshsymonds/orrery/internal/contracttext"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrDesignAgreement reports a second proposal for a Design that already has an agreement.
var ErrDesignAgreement = errors.New("design already has a delivery agreement; revise its Plan or agreement")

// ErrDeliveryBeginRequired directs acceptance through the versioned delivery transaction.
var ErrDeliveryBeginRequired = errors.New(
	"read the agreement and Plan with plan_get; the owner accepts both and starts the Changes through Begin",
)

// ErrContractDelivery prevents ordinary staging writes from changing an agreement after its Plan has begun.
var ErrContractDelivery = errors.New("delivery has begun; use a reasoned agreement revision or replan the Changes")

// agreementWriteError translates the single-agreement triggers on design_contracts and contract_drafts.
// The statement and any earlier draft edits are rolled back by the enclosing write.
func agreementWriteError(err error) error {
	var constraint sqlite3.Error
	if errors.As(err, &constraint) && constraint.ExtendedCode == sqlite3.ErrConstraintTrigger &&
		constraint.Error() == ErrDesignAgreement.Error() {
		return ErrDesignAgreement
	}
	return err
}

// applyDeliveryAgreement writes only the agreement part of an authorized delivery decision. A Plan, question,
// rejection or judgment does not make a new agreement. For an accepted question the caller supplies the stored
// proposal, never a replacement chosen by the answering caller.
func applyDeliveryAgreement(
	ctx context.Context, db sqlcgen.DBTX, req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord,
	actor, session string, at time.Time, checkStage func(context.Context, string, []string) (AcceptedOpen, error),
) error {
	begin := req.GetAction() == deliveryBegin
	revision := req.GetAction() == deliveryRevise || (req.GetAction() == deliveryAccept && req.GetBody() != "")
	if !begin && !revision {
		return nil
	}
	queries := sqlcgen.New(db)
	listing, err := readContractListing(ctx, queries, current.GetContract())
	if err != nil {
		return err
	}
	change := agreementChange(req, actor, session, at)
	if begin {
		// Stage uses the independent read pool. BEGIN IMMEDIATE keeps its
		// committed view stable until acceptance. No writes precede this check.
		if checkStage == nil {
			return errors.New("check the open stage items before beginning delivery")
		}
		open, stageErr := checkStage(ctx, req.GetContract(), req.GetAccepting())
		if stageErr != nil {
			return stageErr
		}
		if checkErr := checkAcceptedOpen(req.GetAccepting(), current.GetDesign(), open); checkErr != nil {
			return checkErr
		}
		if len(req.GetAccepting()) != 0 {
			change.Open = open
		}
		return beginAgreement(ctx, queries, listing, change)
	}
	if listing.State != ContractAccepted {
		return &ContractStateError{Contract: listing.ID, State: listing.State}
	}
	return reviseAgreement(ctx, queries, listing, req.GetBody(), change)
}

// checkAcceptedOpen binds the stage's result to this Design and the exact exceptions the owner named. The stage
// alone determines which items are open. Like AcceptCheck, count an id named twice only once.
func checkAcceptedOpen(accepting []string, design string, open AcceptedOpen) error {
	checked := make(map[string]bool)
	for _, id := range open.Items {
		checked[id] = true
	}
	for _, seq := range open.Questions {
		checked[fmt.Sprintf("Q%d", seq)] = true
	}
	if open.Discovery {
		checked["discovery"] = true
	}
	requested := make(map[string]bool, len(accepting))
	for _, id := range accepting {
		requested[id] = true
	}
	if !stdmaps.Equal(checked, requested) || (!open.IsZero() && open.Design != design) {
		return errors.New("check the named open items against this Design before accepting them")
	}
	return nil
}

// beginAgreement does not replace a prior acceptance. If the owner explicitly accepts new open items at Begin,
// append that decision with its own maker and open set, leaving the original words and base untouched.
func beginAgreement(
	ctx context.Context,
	queries *sqlcgen.Queries,
	listing ContractListing,
	change ContractChange,
) error {
	if listing.State == ContractAccepted {
		if change.Open.IsZero() {
			return nil
		}
		return recordContractAcceptance(ctx, queries, listing, change)
	}
	_, err := readContractWorking(ctx, queries, listing.ID)
	if err == nil {
		return fmt.Errorf("contract %s has unpublished edits; propose the working copy before beginning", listing.ID)
	}
	if !errors.Is(err, ErrNoWorking) {
		return err
	}
	return acceptContract(ctx, queries, listing, change)
}

// agreementChange records the authenticated owner or the model's own decision. Conversational approval
// requires an exact match against the delivered message. The delivery decision retains the model role the stage maker does not encode.
func agreementChange(req *v1.DeliveryDecideRequest, actor, session string, at time.Time) ContractChange {
	change := ContractChange{Session: session, Words: req.GetReason(), At: at.Unix()}
	switch actor {
	case StageMakerOwnerConversation:
		change.Maker = StageMaker{Kind: actor, Quote: req.GetQuote()}
	case MakerOwner:
		change.Maker = StageMaker{Kind: StageMakerOwnerServe, Quote: req.GetQuote()}
	default:
		change.Maker = StageMaker{Kind: StageMakerConversation, Reason: req.GetReason()}
	}
	return change
}

// reviseAgreement appends the exact effective text and its authority together. Decisions live outside the body and
// carry forward intact; no edit to execution material can replace a recorded answer.
func reviseAgreement(
	ctx context.Context, queries *sqlcgen.Queries, listing ContractListing, body string, change ContractChange,
) error {
	row, err := queries.GetContractVersion(ctx, sqlcgen.GetContractVersionParams{
		Contract: listing.ID, Version: listing.Version,
	})
	if err != nil {
		return fmt.Errorf("read agreement %s version %d: %w", listing.ID, listing.Version, err)
	}
	previous, err := decodeEpicContract(row.Body)
	if err != nil {
		return fmt.Errorf("read agreement %s version %d: %w", listing.ID, listing.Version, err)
	}
	next, err := decodeEpicContract(body)
	if err != nil {
		return fmt.Errorf("read revised agreement %s: %w", listing.ID, err)
	}
	if next.GetId() != listing.ID {
		return fmt.Errorf("revised agreement id %q differs from %q", next.GetId(), listing.ID)
	}
	decisions, err := decodeList[ContractDecision](row.Decisions)
	if err != nil {
		return fmt.Errorf("read decisions of agreement %s: %w", listing.ID, err)
	}
	rows, sections := contracttext.Changes(
		&enginev1.ContractVersion{Contract: previous}, &enginev1.ContractVersion{Contract: next},
	)
	revision := ContractVersion{
		Version: listing.Version + 1, Repository: next.GetRepository(), Title: next.GetTitle(), Care: next.GetCare(),
		Body: body, Decisions: decisions, Writer: change.Session, Words: change.Words, At: change.At,
		ChangedRows: rows, ChangedSections: sections,
	}
	if insertErr := insertContractVersion(ctx, queries, listing.ID, revision); insertErr != nil {
		return insertErr
	}
	return appendContractState(withEpicEvent(ctx), queries, listing.ID, ContractAccepted, revision.Version, change)
}

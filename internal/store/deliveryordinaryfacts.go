package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// OrdinaryDeliveryMember reports whether epic is a Change of a delivery agreement.
func (s *Store) OrdinaryDeliveryMember(ctx context.Context, epic string) (bool, error) {
	var member bool
	if err := s.read.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM delivery_changes WHERE change_id=$1)`, epic,
	).Scan(&member); err != nil {
		return false, fmt.Errorf("read delivery membership of %s: %w", epic, err)
	}
	return member, nil
}

// OrdinaryDeliveryAgreement reports whether contract is a delivery agreement.
func (s *Store) OrdinaryDeliveryAgreement(ctx context.Context, contract string) (bool, error) {
	var agreement bool
	if err := s.read.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM delivery_agreements WHERE contract=$1)`, contract,
	).Scan(&agreement); err != nil {
		return false, fmt.Errorf("read delivery agreement %s: %w", contract, err)
	}
	return agreement, nil
}

// OrdinaryConversation is what participants supplied about one engine session. Design
// and Title name the one design the session is the working conversation of, and are
// empty when it works none. Contract is the design's delivery agreement, empty when it has none, State and Judgment are
// the agreement's delivery state and the Director's latest judgment, and Fulfilled reports whether that judgment found
// the agreement fulfilled. LastSender is who sent the session's latest prompt (PromptSenderOwner and the others), empty
// when unrecorded.
type OrdinaryConversation struct {
	Design, Title, Contract, State, Judgment, LastSender string
	Fulfilled                                            bool
}

// OrdinaryConversation returns the session facts and whether they can represent the whole conversation.
// A Director shared by several Designs needs independent judgment about the session.
func (s *Store) OrdinaryConversation(ctx context.Context, session string) (OrdinaryConversation, bool, error) {
	var c OrdinaryConversation
	// A single Design cannot stand for the full conversation when several
	// share the Director. Let the regular metadata and closure judges decide.
	var matches int
	err := s.read.QueryRowContext(ctx, `SELECT id,title,contract,COUNT(*) OVER() FROM (
 SELECT g.id, g.title, COALESCE(a.contract, '') AS contract
 FROM designs g LEFT JOIN delivery_agreements a ON a.design=g.id
 WHERE COALESCE((SELECT c.session FROM design_conversations c WHERE c.design=g.id ORDER BY c.seq DESC LIMIT 1),
  g.conversation)=$1
 LIMIT 2) AS working_designs LIMIT 1`, session).Scan(&c.Design, &c.Title, &c.Contract, &matches)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return OrdinaryConversation{}, false, fmt.Errorf("read design of session %s: %w", session, err)
	}
	if matches > 1 {
		return OrdinaryConversation{}, false, nil
	}
	if err = s.read.QueryRowContext(ctx, `SELECT COALESCE((SELECT orrery_internal.project_json(e.payload) #>> '{sender}'
 FROM events e WHERE e.session_id=$1 AND e.kind='engine_prompt' ORDER BY e.seq DESC LIMIT 1), '')`, session,
	).Scan(&c.LastSender); err != nil {
		return OrdinaryConversation{}, false, fmt.Errorf("read latest prompt of session %s: %w", session, err)
	}
	if c.Contract == "" {
		return c, true, nil
	}
	record, err := s.Delivery(ctx, &v1.DeliveryGetRequest{Contract: c.Contract})
	if err != nil {
		return OrdinaryConversation{}, false, fmt.Errorf("read delivery of session %s: %w", session, err)
	}
	c.State, c.Judgment, c.Fulfilled = record.GetState(), record.GetJudgment(), record.GetState() == deliveryFulfilled
	return c, true, nil
}

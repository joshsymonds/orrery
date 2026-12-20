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

// DirectsOneDesign needs only membership. Headline updates do not need proof or judgment.
func (s *Store) DirectsOneDesign(ctx context.Context, session string) (bool, error) {
	_, ok, err := s.workingDesign(ctx, session)
	return ok, err
}

func (s *Store) workingDesign(ctx context.Context, session string) (OrdinaryConversation, bool, error) {
	var c OrdinaryConversation
	// Only a session with one Design can use that Design's delivery facts.
	// Plain sessions and shared Directors still need their own summaries.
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
	if matches != 1 {
		return OrdinaryConversation{}, false, nil
	}
	return c, true, nil
}

// OrdinaryConversation returns the session facts and whether they can represent the whole conversation.
// A Director shared by several Designs needs independent judgment about the session.
func (s *Store) OrdinaryConversation(ctx context.Context, session string) (OrdinaryConversation, bool, error) {
	c, ok, err := s.workingDesign(ctx, session)
	if err != nil || !ok {
		return c, false, err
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

// MissedDirectorHeadlines recovers a lost turn-end wake on restart. The usual
// due query covers strictly newer turns. Check ties only for single-Design
// sessions where the projected reply differs from the stored summary.
func (s *Store) MissedDirectorHeadlines(ctx context.Context) (ids []string, err error) {
	rows, err := s.read.QueryContext(ctx, `WITH directors AS (
 SELECT COALESCE((SELECT c.session FROM design_conversations c WHERE c.design=g.id ORDER BY c.seq DESC LIMIT 1),
  g.conversation) AS session_id FROM designs g
 GROUP BY 1 HAVING count(*)=1)
 SELECT s.id FROM directors d JOIN sessions s ON s.id=d.session_id
 WHERE s.kind='engine' AND s.latest_reply<>''
 AND left(btrim(s.latest_reply, E' \t\n\r'), $1) <> s.conversation_summary
 AND s.headline_at=(SELECT e.at FROM events e WHERE e.session_id=s.id AND e.kind='engine_turn_ended'
 ORDER BY e.seq DESC LIMIT 1)`, conversationSummaryRunes)
	if err != nil {
		return nil, fmt.Errorf("read missed Director headlines: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan missed Director headline: %w", err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list missed Director headlines: %w", err)
	}
	return ids, nil
}

package delivery

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

// Only the bound owner conversation can give its role to a peer. The
// verified message supplies the destination, never the tool argument alone.
func (c *Controller) conversationTransfer(ctx context.Context, s *state, actor string, m *v1.ControlRequest) error {
	if s.record.Conversation != actor || s.DirectorSession != actor || s.combination() != nil ||
		combines(s.id) || len(s.Sources) != 0 || !c.handoffCheckout(ctx, s, actor) {
		return denied("transfer from the current Director in the original local checkout")
	}
	address := handoffDestination(m.OwnerInstruction, s.id, actor)
	if address == "" || localHandoff(address, actor) {
		return denied("name the Design and the conversation that should receive it")
	}
	dir := c.approvalDirectory(s.Checkout, s.agreement().Repository)
	h, err := c.db.HandoffSessions(ctx, c.host, dir)
	if err != nil {
		return fmt.Errorf("resolve Director conversation: %w", err)
	}
	if failure := resolveHandoff(h, actor, address, m.GetDirectorSession()); failure != nil {
		return failure
	}
	h.Seq, _, err = c.db.DesignInstruction(ctx, h.Destination)
	if err != nil {
		return fmt.Errorf("check destination owner turn: %w", err)
	}
	// Owner prompts share the store's event sequence. Neither chat's
	// pre-transfer messages can become fresh decisions in the new one.
	s.ownerPrompt.Handoff = h
	s.record.InstructionSeq = max(s.record.InstructionSeq, h.Seq)
	s.record.Conversation = h.Destination
	m.Action = &v1.ControlRequest_DirectorSession{DirectorSession: h.Destination}
	return c.takeDirection(ctx, s, h.Destination)
}

// A concrete tool argument narrows a verified match. It cannot resolve
// ambiguous owner words or replace an explicit target.
func resolveHandoff(h *store.DeliveryHandoff, actor, address, request string) error {
	var origin bool
	name, other := handoffName(address)
	var matched string
	for _, row := range h.Sessions {
		if row.ID == actor {
			origin = true
			if other {
				continue
			}
		}
		match := name
		if !other {
			match = matchingAddress(name, row.ID, row.Title)
		}
		if protocol.DeliverySession(row.ID) || match == "" {
			continue
		}
		if h.Destination != "" {
			return invalid("which conversation should receive this Design? Name one chat in this checkout")
		}
		h.Destination, matched = row.ID, match
	}
	if !origin || h.Destination == "" || h.Destination == actor || request == "" ||
		request != h.Destination && !strings.EqualFold(request, matched) {
		return denied("which conversation should receive this Design? Use its name or ID in this checkout")
	}
	return nil
}

func matchingAddress(literal, id, title string) string {
	beforeCourtesy := withoutCourtesy(literal)
	name := withoutStop(beforeCourtesy)
	if name == id {
		return id
	}
	// A session ID must never match another chat's display title.
	const sessionIDLength = 32
	if len(name) == sessionIDLength && strings.Trim(name, "0123456789abcdef") == "" {
		return ""
	}
	// Check both readings of the final mark with and without a courtesy.
	// Count each matching session only once.
	title = strings.TrimSpace(title)
	for _, form := range []string{literal, withoutStop(literal), beforeCourtesy, name} {
		if strings.EqualFold(form, title) {
			return title
		}
	}
	return ""
}

func handoffName(address string) (string, bool) {
	switch shortAddress(address) {
	case "the other session", "the other chat", "the other conversation", "the other one":
		return "other", true
	}
	for _, kind := range []string{"chat ", "session ", "conversation "} {
		if name, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimPrefix(address, "the "), "other "), kind); ok {
			if called, found := strings.CutPrefix(name, "called "); found {
				return called, false
			}
			return strings.TrimPrefix(name, "named "), false
		}
	}
	return address, false
}

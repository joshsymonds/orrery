package enginehost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// Under the private ordinary delivery no metadata loop calls a model. Each
// writes what the delivery's substantive participants already supplied: the
// title of the design a conversation works, or the owner's first prompt; the
// conversation's latest reply as its headline and summary; the Change's intent
// as its summary; a factual report of what a Change shipped; and a closure that
// follows the delivery's state and the Director's judgment. The store reports
// nothing outside the private ordinary delivery, so every other controller
// calls its models as before.

// OrdinaryConversations reads what the private ordinary delivery knows of an engine session, and reports false outside
// that delivery. *store.Store satisfies it.
type OrdinaryConversations interface {
	OrdinaryConversation(ctx context.Context, session string) (store.OrdinaryConversation, bool, error)
}

// OrdinaryChanges reports whether an epic is a Change of the private ordinary delivery, and false outside that delivery.
// *store.Store satisfies it.
type OrdinaryChanges interface {
	OrdinaryDeliveryMember(ctx context.Context, epic string) (bool, error)
}

// Use the store's delivery projection when the host supplies it.
func useOrdinaryFacts[T any](target *T, st any) {
	if facts, ok := st.(T); ok {
		*target = facts
	}
}

const assistantTurn = "assistant"

// metadataLineRunes is the length of a title or headline written from a participant's words, the length a stored title
// may have.
const metadataLineRunes = 120

// metadataLine returns text with each run of whitespace collapsed to one space, cut to metadataLineRunes runes, the
// last an ellipsis, when it is longer.
func metadataLine(text string) string {
	line := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(line) <= metadataLineRunes {
		return line
	}
	return string([]rune(line)[:metadataLineRunes-1]) + "…"
}

// ordinaryTitle titles row from what its conversation supplied, and reports whether the private ordinary delivery
// handled it: the title of the design it works, or else its first prompt. A failed read is logged and kept for the
// retry, and no model is called for it.
func (t *SessionTitles) ordinaryTitle(ctx context.Context, row store.UntitledSession) bool {
	if t.cfg.Ordinary == nil {
		return false
	}
	conversation, ok, err := t.cfg.Ordinary.OrdinaryConversation(ctx, row.ID)
	if err != nil {
		t.cfg.Logger.ErrorContext(ctx, "read the delivery of an untitled session", "session", row.ID, "error", err)
		t.wakes.keep(row.ID)
		return true
	}
	if !ok {
		return false
	}
	title := metadataLine(conversation.Title)
	if title == "" {
		title = metadataLine(row.FirstPrompt)
	}
	if title == "" {
		return true
	}
	if err = t.cfg.Store.SetSessionTitle(context.WithoutCancel(ctx), row.ID, title); err != nil {
		t.cfg.Logger.ErrorContext(ctx, "store session title; kept for the next pass", "session", row.ID, "error", err)
		t.unstored[row.ID] = title
	}
	return true
}

// ordinaryHeadline headlines row from its latest reply, at each turn end, and reports whether the private ordinary
// delivery handled it. The headline is the reply's first line and the summary the reply. A turn with no reply yet
// writes nothing, and a failed read or write is logged and kept for the retry.
func (h *SessionHeadlines) ordinaryHeadline(ctx context.Context, row store.HeadlineDueSession) bool {
	if h.cfg.Ordinary == nil {
		return false
	}
	_, ok, err := h.cfg.Ordinary.OrdinaryConversation(ctx, row.ID)
	if err != nil {
		h.cfg.Logger.ErrorContext(ctx, "read the delivery of a due session", "session", row.ID, "error", err)
		h.wakes.keep(row.ID)
		return true
	}
	if !ok {
		return false
	}
	turns, err := h.cfg.Store.RecentTurns(ctx, row.ID, sessionHeadlineTurns)
	if err != nil {
		h.cfg.Logger.ErrorContext(ctx, "read recent turns", "session", row.ID, "error", err)
		h.wakes.keep(row.ID)
		return true
	}
	reply := latestReply(turns)
	if reply == "" {
		return true
	}
	first, _, _ := strings.Cut(reply, "\n")
	if err = h.cfg.Store.SetSessionHeadline(
		context.WithoutCancel(ctx), row.ID, metadataLine(first), reply, h.cfg.Now(),
	); err != nil {
		h.cfg.Logger.ErrorContext(ctx, "store session headline", "session", row.ID, "error", err)
		h.wakes.keep(row.ID)
	}
	return true
}

// latestReply returns the newest non-blank assistant text of turns, trimmed, or "" when there is none.
func latestReply(turns []store.RecentTurn) string {
	for i := len(turns) - 1; i >= 0; i-- {
		if text := strings.TrimSpace(turns[i].Text); turns[i].Role == assistantTurn && text != "" {
			return text
		}
	}
	return ""
}

// ordinaryClosure stores the closure of the design conversation id, whose turn ended done, from its delivery, and
// reports whether the private ordinary delivery handled it. A delivery the Director judged fulfilled closes the
// conversation, unless the owner prompted it since: the judge reads the owner's words then. Any other state keeps it
// open and says why. A conversation that works no delivery agreement goes to the judge. A failed read is logged and
// stores nothing, as a failed judge call does.
func (c *SessionClosures) ordinaryClosure(ctx context.Context, id string, sess store.ClosureSession) bool {
	if c.cfg.Ordinary == nil {
		return false
	}
	conversation, ok, err := c.cfg.Ordinary.OrdinaryConversation(ctx, id)
	if err != nil {
		c.cfg.Logger.ErrorContext(ctx, "read the delivery of a closure session", "session", id, "error", err)
		return true
	}
	if !ok || conversation.Contract == "" {
		return false
	}
	verdict := store.ClosureVerdict{Session: id, Changed: sess.Changed}
	switch {
	case conversation.Fulfilled && conversation.LastSender != "" && conversation.LastSender != store.PromptSenderOwner:
		verdict.Closed = true
		verdict.Why = fmt.Sprintf("Contract %s was judged fulfilled: %s", conversation.Contract, conversation.Judgment)
	case conversation.Fulfilled:
		return false
	default:
		verdict.Why = fmt.Sprintf("Contract %s is %s.", conversation.Contract, conversation.State)
		if conversation.Judgment != "" {
			verdict.Why += " Latest judgment: " + conversation.Judgment
		}
	}
	c.record(ctx, verdict)
	return true
}

// ordinarySummary summarizes row by its intent, as its planner wrote it, and reports whether the private ordinary
// delivery handled it. A Change with no intent is summarized by its title. A failed read is logged and kept for the
// retry.
func (e *EpicSummaries) ordinarySummary(ctx context.Context, row store.ChangeRow) bool {
	if e.cfg.Ordinary == nil {
		return false
	}
	member, err := e.cfg.Ordinary.OrdinaryDeliveryMember(ctx, row.ID)
	if err != nil {
		e.cfg.Logger.ErrorContext(ctx, "read the delivery of an epic", "epic", row.ID, "error", err)
		e.wakes.keep(row.ID)
		return true
	}
	if !member {
		return false
	}
	summary := strings.TrimSpace(row.Intent)
	if summary == "" {
		summary = strings.TrimSpace(row.Title)
	}
	if summary == "" {
		return true
	}
	if err = e.cfg.Store.SetEpicSummary(context.WithoutCancel(ctx), row.ID, summary); err != nil {
		e.cfg.Logger.ErrorContext(ctx, "store epic summary; kept for a retry", "epic", row.ID, "error", err)
		e.unstored[row.ID] = summary
	}
	return true
}

// ordinaryWhy returns the why of a Change of the private ordinary delivery, stated from its outcome, and whether id is
// such a Change. A failed read is returned.
func (e *EpicReports) ordinaryWhy(
	ctx context.Context, id string, flow store.EpicFlow, shipped, notShipped *[]store.ChangeRequirement,
) (string, bool, error) {
	if e.cfg.Ordinary == nil {
		return "", false, nil
	}
	member, err := e.cfg.Ordinary.OrdinaryDeliveryMember(ctx, id)
	if err != nil {
		return "", false, fmt.Errorf("delivery membership: %w", err)
	}
	if !member {
		return "", false, nil
	}
	if flow.Epic.ProofStages != nil {
		*shipped, *notShipped = publishedRequirements(flow)
	}
	return reportOutcome(flow, *shipped, *notShipped), true, nil
}

func reportOutcome(flow store.EpicFlow, shipped, notShipped []store.ChangeRequirement) string {
	parts := []string{fmt.Sprintf("Ended %s.", flow.Epic.Phase)}
	if len(shipped) > 0 {
		parts = append(parts, "Shipped "+strings.Join(requirementIDs(shipped), ", ")+".")
	}
	if len(notShipped) > 0 {
		parts = append(parts, "Not shipped "+strings.Join(requirementIDs(notShipped), ", ")+".")
	}
	if gaps := kinds.Gaps(flow.Review); len(gaps) > 0 {
		parts = append(parts, "Gaps: "+strings.Join(gaps, "; ")+".")
	}
	if decided := kinds.Decided(flow.Review); len(decided) > 0 {
		parts = append(parts, "Closed by decision: "+strings.Join(decided, "; ")+".")
	}
	return strings.Join(parts, " ")
}

// Published claims use the recorded outcome of the required release
// steps and the contributing tasks. No Task evidence run is synthesized.
// The report describes shipment. Fulfillment remains the Director's call.
func publishedRequirements(flow store.EpicFlow) (shipped, pending []store.ChangeRequirement) {
	steps := store.ReleaseProofs(flow)
	if !store.ShippedPhase(flow.Epic.Phase) || len(steps) == 0 ||
		slices.ContainsFunc(steps, func(step store.ReleaseProof) bool {
			return step.State != store.ReleasePassed
		}) {
		return nil, flow.Epic.Requirements
	}
	for _, req := range flow.Epic.Requirements {
		if slices.ContainsFunc(flow.Epic.Tasks, func(task store.ChangeTask) bool {
			return task.Status == "done" && slices.Contains(task.Requirements, req.ID)
		}) {
			shipped = append(shipped, req)
		} else {
			pending = append(pending, req)
		}
	}
	return shipped, pending
}

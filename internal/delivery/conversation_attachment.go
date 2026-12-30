package delivery

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const handoffPart = "handoff"

// handoffView is the only pre-attachment read. A named handoff never
// enumerates unbound Designs or returns their work or agreement.
func (c *Controller) handoffView(
	ctx context.Context,
	s *state,
	actor string,
) (*connect.Response[v1.ReadDesignResponse], error) {
	if !c.attachable(ctx, s, actor, "") {
		return nil, denied(
			"request handoff of one named unbound Design here from its original local checkout. If the original identity is missing, reestablish it with the owner before private recovery.",
		)
	}
	return connect.NewResponse(&v1.ReadDesignResponse{
		Version: s.version, Design: &v1.Design{Generation: s.Generation, Execution: s.Execution},
	}), nil
}

// The conversation interprets the owner's handoff request. Anchor the
// reference to one literal Design and recheck identity under the write gate.
func (c *Controller) attachable(ctx context.Context, s *state, actor, instruction string) bool {
	if !s.unbound() || !c.handoffInstruction(ctx, s, actor, instruction) {
		return false
	}
	row, err := c.db.EngineSession(ctx, actor)
	if err != nil || row.Host != c.host || row.Dir == "" ||
		s.Checkout != nil && s.Checkout.Host != c.host ||
		row.Dir != c.approvalDirectory(s.Checkout, s.agreement().Repository) {
		return false
	}
	if s.Environment == nil && !s.agreement().AuthorizeWork {
		id := s.record.AgreementCheckoutId
		return id != "" && id == workspace.CheckoutID(row.Dir)
	}
	return c.handoffProfile(ctx, s)
}

func (c *Controller) handoffProfile(ctx context.Context, s *state) bool {
	p, err := c.currentProfile(ctx, s)
	if err != nil || p.Public.Host != c.host || p.Public.Repository == "" || p.Public.Worktree == "" {
		return false
	}
	s.observedSource = proto.CloneOf(p.Public)
	return true
}

func (s *state) unbound() bool {
	return s.Generation > 0 && s.record.Conversation == "" && s.DirectorSession == "" &&
		s.combination() == nil && !combines(s.id) && !s.closed() && len(s.Sources) == 0
}

func (c *Controller) handoffInstruction(ctx context.Context, s *state, actor, instruction string) bool {
	seq, words, err := c.db.DesignInstruction(ctx, actor)
	words = strings.TrimSpace(words)
	clause := ownerintent.Directive(words)
	if err != nil || seq <= s.record.InstructionSeq || !directInstruction(clause, clause, s.id) ||
		!explicitHandoff(clause, s.id, actor) {
		return false
	}
	return instruction == "" || strings.TrimSpace(instruction) == words
}

// Before any relationship exists, require an explicit handoff addressed
// to this conversation. A mention while discussing a Design cannot expose it.
func explicitHandoff(words, id, actor string) bool {
	if !ownerintent.Names(words, id) {
		return false
	}
	text := handoffText(words, id)
	mentions := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(text, " "+phrase+" ") {
				return true
			}
		}
		return false
	}
	// If the owner gives a qualified name, a different word elsewhere
	// in the same turn cannot select a second Design.
	if mentions("design") && (!mentions("design _") || strings.Count(text, " design ") != 1) {
		return false
	}
	if mentions("not", "don't", "don’t", "never", "instead", "if", "or", "another") {
		return false
	}
	// A follow-up such as "send the receipt to this chat" has its own destination.
	for clause := range strings.SplitSeq(text, ";") {
		if strings.Contains(clause, " _ ") && handoffToCaller(clause, actor) {
			return true
		}
	}
	return false
}

func handoffText(words, id string) string {
	// Keep the literal target separate from the request and destination.
	// A Design named "attach" or "here" cannot itself supply either.
	tokens := strings.Fields(words)
	for i, token := range tokens {
		if ownerintent.Names(token, id) {
			tokens[i] = "_"
		} else {
			tokens[i] = strings.Trim(strings.ToLower(token), "(),.:;!")
			if tokens[i] == "_" {
				return "" // A different literal must never stand in for the masked ID.
			}
		}
		// Preserve clause boundaries without splitting dotted Design IDs.
		if tokens[i] == "and" {
			tokens[i] = ";"
		} else if token != id && strings.TrimRight(token, ".!;") != token {
			tokens[i] += " ;"
		}
	}
	return " " + strings.Join(tokens, " ") + " "
}

func handoffToCaller(clause, actor string) bool {
	for _, verb := range []string{"attach", "transfer", "hand off", "handoff", "take over"} {
		if _, rest, ok := strings.Cut(clause, " "+verb+" "); ok {
			return localDestination(" "+rest, actor)
		}
	}
	return false
}

// An explicit destination takes precedence over incidental location words.
// Without one, accept local forms such as "take over here" or "attach _ in this chat".
func localDestination(rest, actor string) bool {
	rest = strings.ReplaceAll(rest, " into ", " to ")
	_, destination, directed := strings.Cut(rest, " to ")
	local := strings.HasPrefix(rest, " here ") || strings.Contains(rest, " _ here ") ||
		strings.Contains(rest, " as director here ")
	addressed := false
	for _, ref := range []string{"here", "this conversation", "this chat", "this session", actor} {
		if strings.Contains(rest, " from "+ref+" ") {
			return false
		}
		addressed = addressed || strings.HasPrefix(destination, ref+" ")
		local = local || strings.Contains(rest, " in "+ref+" ")
	}
	if directed {
		return addressed && !strings.Contains(destination, " to ")
	}
	return local
}

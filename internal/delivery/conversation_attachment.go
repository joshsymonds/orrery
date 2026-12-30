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
		if handoffToCaller(clause, actor) {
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
		switch {
		case tokens[i] == "and", tokens[i] == "then":
			tokens[i] = ";"
		case token != id && strings.TrimRight(token, ".!;") != token:
			tokens[i] += " ;"
		case strings.HasSuffix(token, ","):
			tokens[i] += " ,"
		}
	}
	return " " + strings.Join(tokens, " ") + " "
}

func handoffToCaller(clause, actor string) bool {
	clause = strings.ReplaceAll(clause, " hand it off ", " hand off it ")
	for _, verb := range []string{"attach", "transfer", "hand off", "handoff", "take over"} {
		before, rest, ok := strings.Cut(clause, " "+verb+" ")
		if !ok {
			continue
		}
		address := handoffAddress(before, rest)
		local := false
		for _, ref := range []string{"here", "this conversation", "this chat", "this session", actor} {
			// The source can precede the verb or follow the address.
			if strings.Contains(clause, " from "+ref+" ") {
				return false
			}
			local = local || strings.HasPrefix(address, ref+" ")
		}
		return local
	}
	return false
}

// Match the Design as the object of the handoff. A receipt for a Design
// can also be transferred, with a destination of its own.
func handoffDirection(before, rest string) string {
	rest = strings.ReplaceAll(" "+rest, " into ", " to ")
	rest = strings.ReplaceAll(rest, " , to ", " to ")
	// A comma can introduce a separate action with its own address.
	action, _, _ := strings.Cut(rest, " ,")
	object, direction, named := strings.Cut(action+" ", " _ ")
	if named {
		switch strings.TrimSpace(object) {
		case "", "design", "the design":
			return direction
		}
	} else if handoffTopic(before) {
		// "For Design list, take over here" or "Design list, transfer it ...".
		return strings.TrimPrefix(strings.TrimSpace(action)+" ", "it ")
	}
	return ""
}

// An omitted object or "it" can refer back to a standalone Design topic.
// A longer phrase such as "the receipt for Design list" names a different object.
func handoffTopic(before string) bool {
	topic := strings.TrimSpace(strings.ReplaceAll(before, " ,", ""))
	for _, courtesy := range []string{"please", "kindly"} {
		topic = strings.TrimPrefix(strings.TrimSuffix(topic, " "+courtesy), courtesy+" ")
	}
	if lead, rest, ok := strings.Cut(topic, " "); ok {
		switch lead {
		case "for", "regarding", "about":
			topic = rest
		}
	}
	return topic == "_" || topic == "design _" || topic == "the design _"
}

func handoffAddress(before, rest string) string {
	direction := strings.TrimPrefix(handoffDirection(before, rest), "as director ")
	source, address, directed := strings.Cut(" "+direction, " to ")
	if directed {
		if strings.Contains(" "+address, " to ") || source != "" && !handoffSource(source) {
			return ""
		}
		return address
	}
	if in, ok := strings.CutPrefix(direction, "in "); ok {
		return in
	}
	if strings.HasPrefix(direction, "here ") {
		return "here "
	}
	return ""
}

// A "from ... to ..." pair must end the source at a name or a session
// reference. Don't skip intervening text such as "with a copy to ...".
func handoffSource(source string) bool {
	name, ok := strings.CutPrefix(source, " from ")
	return ok && name != "" && (!strings.Contains(name, " ") || strings.HasSuffix(name, " chat") ||
		strings.HasSuffix(name, " conversation") || strings.HasSuffix(name, " session") || strings.HasSuffix(name, " one"))
}

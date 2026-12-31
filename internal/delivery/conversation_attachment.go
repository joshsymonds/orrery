package delivery

import (
	"context"
	"slices"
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
	return s.unbound() && c.handoffInstruction(ctx, s, actor, instruction) && c.handoffCheckout(ctx, s, actor)
}

func (c *Controller) handoffCheckout(ctx context.Context, s *state, actor string) bool {
	if s.Checkout != nil && s.Checkout.Host != c.host {
		return false
	}
	row, err := c.db.EngineSession(ctx, actor)
	if err != nil || row.Host != c.host || row.Dir == "" ||
		row.Dir != c.approvalDirectory(s.Checkout, s.agreement().Repository) {
		return false
	}
	if s.Checkout != nil && s.Checkout.Repository == s.agreement().Repository {
		// approvalDirectory verified the original Git registration. Keep
		// checking it even when the agreement has no execution profile.
		s.agreementPath = row.Dir
	}
	if s.Environment == nil && !s.agreement().AuthorizeWork {
		s.agreementPath = row.Dir
		id := s.agreementIdentity()
		return id != "" && id == workspace.CheckoutID(row.Dir)
	}
	return c.handoffProfile(ctx, s)
}

func (s *state) agreementIdentity() string {
	if s.Checkout != nil && s.Checkout.Directory == s.agreementPath &&
		s.Checkout.Repository == s.agreement().Repository {
		return s.Checkout.CheckoutId
	}
	return s.record.AgreementCheckoutId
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
	return localHandoff(handoffDestination(words, id, actor), actor)
}

func localHandoff(address, actor string) bool {
	return slices.Contains(localAddresses(actor), address)
}

func localAddresses(actor string) []string {
	return []string{"here", "this conversation", "this chat", "this session", actor}
}

// Resolve the Design's destination once for both unbound attachment and
// transfer by its current Director. A second address is not a fallback.
func handoffDestination(words, id, actor string) string {
	if !ownerintent.Names(words, id) {
		return ""
	}
	text, prose := handoffText(words, id)
	mentions := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(prose, " "+phrase+" ") {
				return true
			}
		}
		return false
	}
	// If the owner gives a qualified name, a different word elsewhere
	// in the same turn cannot select a second Design.
	if mentions("design") && (!mentions("design _") || strings.Count(prose, " design ") != 1) {
		return ""
	}
	if mentions("not", "don't", "don’t", "never", "instead", "if", "or", "another") {
		return ""
	}
	var address string
	for clause := range strings.SplitSeq(text, "\n") {
		if !strings.Contains(clause, " _ ") {
			continue
		}
		dest := handoffClause(clause, actor)
		if dest == "" || address != "" {
			return ""
		}
		address = dest
	}
	return address
}

// Keep the prose checks for conflicting instructions separate from the
// address. Inside a destination even a period can be part of a chat title.
func handoffText(words, id string) (string, string) {
	tokens := strings.Fields(words)
	prose := make([]string, len(tokens))
	var named bool
	address := len(tokens)
	for i, token := range tokens {
		word := strings.ToLower(token)
		prose[i] = strings.Trim(word, "(),.:;!")
		switch {
		case ownerintent.Names(token, id):
			prose[i] = "_"
			named = true
		case prose[i] == "_":
			return "", "" // A different literal must never stand in for the masked ID.
		case named && address == len(tokens) && (word == "to" || word == "into"):
			address = i + 1
		}
		// Fields removed newlines, so one can safely mark a clause break.
		switch {
		case token != id && strings.TrimRight(token, ".!;") != token:
			prose[i] += " \n"
		case strings.HasSuffix(token, ","):
			prose[i] += " ,"
		}
	}
	text := " " + strings.Join(prose[:address], " ") + " "
	text = strings.ReplaceAll(text, " hand it off ", " hand off it ")
	if address < len(tokens) {
		text += strings.ToLower(strings.Join(tokens[address:], " ")) + " "
	}
	return text, " " + strings.Join(prose, " ") + " "
}

func handoffClause(clause, actor string) string {
	for _, verb := range []string{"attach", "transfer", "hand off", "handoff", "take over"} {
		before, rest, ok := strings.Cut(clause, " "+verb+" ")
		if !ok {
			continue
		}
		address := handoffAddress(handoffDirection(before, rest), actor)
		if localHandoff(address, actor) {
			for _, ref := range localAddresses(actor) {
				if strings.Contains(clause, " from "+ref+" ") {
					return ""
				}
			}
		}
		return address
	}
	return ""
}

// Match the Design as the object of the handoff. A receipt for a Design
// can also be transferred, with a destination of its own.
func handoffDirection(before, rest string) string {
	// A comma or conjunction alone can be inside the transfer. Only
	// separate a follow-up action with its own verb and destination.
	action := " " + rest
	for _, start := range []string{", ", " and ", " then ", ". ", "! ", "; "} {
		for _, follow := range []string{"send the receipt ", "send a receipt ", "post the result ", "report back "} {
			action, _, _ = strings.Cut(action, start+follow)
		}
	}
	action = strings.TrimSuffix(strings.TrimSuffix(action, " and"), " ,")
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

// Match the entire address, including anything following an aside. A
// location before an explicit destination describes the source at most.
func handoffAddress(direction, actor string) string {
	direction = strings.TrimPrefix(direction, "as director ")
	direction = strings.ReplaceAll(" "+direction, " into ", " to ")
	source, address, directed := strings.Cut(direction, " to ")
	if directed {
		if strings.Contains(" "+address, " to ") || !handoffOrigin(source, actor) {
			return ""
		}
	} else {
		address = strings.TrimSpace(direction)
		if in, ok := strings.CutPrefix(address, "in "); ok {
			address = in
		} else if !strings.HasPrefix(address, "here ") && address != "here" {
			return ""
		}
	}
	address = strings.TrimSpace(address)
	if local := shortAddress(address); localHandoff(local, actor) {
		return local
	}
	if !directed {
		return ""
	}
	// Only the destination lookup can distinguish courtesy from a title.
	return address
}

func shortAddress(address string) string {
	return withoutStop(withoutCourtesy(address))
}

// Keep the mark before a courtesy. It may be part of the title or
// separate the destination from the courtesy.
func withoutCourtesy(address string) string {
	plain := withoutStop(address)
	for _, suffix := range []string{"please", "kindly", "thanks", "thank you"} {
		if name, ok := strings.CutSuffix(plain, " "+suffix); ok {
			return name
		}
	}
	return address
}

func withoutStop(text string) string {
	if strings.TrimRight(text, ".!;,") != text {
		return text[:len(text)-1]
	}
	return text
}

func handoffOrigin(source, actor string) bool {
	// Only an accompanying phrase can intervene between object and
	// destination. Never discard a second action or an address.
	closed := strings.HasSuffix(source, " ,")
	source = strings.TrimSuffix(source, " ,")
	if origin, aside, ok := strings.Cut(source, " , "); ok {
		if !closed ||
			!strings.HasPrefix(aside, "with ") && !strings.HasPrefix(aside, "along with ") &&
				!strings.HasPrefix(aside, "including ") {
			return false
		}
		source = origin
	}
	if location, ok := strings.CutPrefix(source, " in "); ok {
		return localHandoff(location, actor)
	}
	return source == "" || handoffSource(source)
}

// A "from ... to ..." pair must end the source at a name or a session
// reference. Don't skip intervening text such as "with a copy to ...".
func handoffSource(source string) bool {
	name, ok := strings.CutPrefix(source, " from ")
	return ok && name != "" && (!strings.Contains(name, " ") || strings.HasSuffix(name, " chat") ||
		strings.HasSuffix(name, " conversation") || strings.HasSuffix(name, " session") || strings.HasSuffix(name, " one"))
}

package delivery

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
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
		return nil, denied("request handoff of one named unbound Design here from its original local checkout")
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
	if err != nil || seq <= s.record.InstructionSeq || !directInstruction(words, words, s.id) ||
		!explicitHandoff(words, s.id, actor) {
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
	text := strings.ToLower(strings.Join(strings.Fields(words), " "))
	text = strings.TrimSuffix(strings.TrimSuffix(text, "."), "!")
	text = strings.TrimPrefix(strings.TrimPrefix(text, "please, "), "please ")
	for _, verb := range []string{"attach ", "hand off ", "transfer ", "take over ", "handoff "} {
		rest, ok := strings.CutPrefix(text, verb)
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, "design ")
		dest, ok := strings.CutPrefix(rest, strings.ToLower(id)+" ")
		if !ok {
			continue
		}
		dest = strings.TrimPrefix(strings.TrimPrefix(dest, "to "), "in ")
		return dest == "here" || dest == "this conversation" || dest == "this chat" ||
			dest == "this session" || dest == actor
	}
	return false
}

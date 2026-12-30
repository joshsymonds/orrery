package delivery

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// conversationControl runs inside the same gate as submission and private
// control. Replay has already matched the session and the entire request.
func (c *Controller) conversationControl(
	ctx context.Context, s *state, actor string, m *v1.ControlRequest, out *v1.ControlResponse,
) error {
	if s.record.Conversation != actor &&
		(m.GetDirectorSession() != actor || !c.attachable(ctx, s, actor, m.OwnerInstruction)) {
		return denied("use the originating conversation for this Design")
	}
	if m.ExpectedVersion != s.version {
		return stale("the Design changed before this decision")
	}
	if m.PreserveChecksFrom != "" && m.GetEnvironment() == nil {
		return invalid("preserve checks only when changing the environment")
	}
	words := strings.TrimSpace(m.OwnerInstruction)
	if words == "" {
		return c.recoverWorker(ctx, s, actor, m)
	}
	clause := ownerintent.Directive(words)
	if !directInstruction(clause, clause, s.id) {
		return denied("use a direct owner instruction, excluding questions, examples and quotations")
	}
	if _, err := c.sessionInstruction(ctx, s, actor, words, false, false); err != nil {
		return err
	}
	// Refer back to the original message without copying possibly sensitive
	// text into the Design. Environment detail remains a check version.
	c.history(s, actor, m.OperationId, "owner instruction",
		fmt.Sprintf("message %d", s.record.InstructionSeq), subject(designKind, s.id))
	// Control already cloned the request for the decision. Keep the resolved
	// destination on that copy for history, even after removing a question.
	m.OwnerInstruction = clause
	if dest, ok := m.Action.(*v1.ControlRequest_DirectorSession); ok && dest.DirectorSession != actor {
		return c.conversationTransfer(ctx, s, actor, m)
	}
	return c.ownerDirectedControl(ctx, s, actor, m, out)
}

func (c *Controller) ownerDirectedControl(
	ctx context.Context,
	s *state,
	actor string,
	m *v1.ControlRequest,
	out *v1.ControlResponse,
) error {
	switch a := m.Action.(type) {
	case *v1.ControlRequest_Execution, *v1.ControlRequest_DirectorSession, *v1.ControlRequest_ReplaceEngineer,
		*v1.ControlRequest_Retry, *v1.ControlRequest_Stop, *v1.ControlRequest_StopBatch,
		*v1.ControlRequest_Signal, *v1.ControlRequest_Acknowledge:
		return c.control(ctx, s, m, out)
	case *v1.ControlRequest_MoveHost:
		if !ownerintent.Names(m.OwnerInstruction, a.MoveHost) {
			return denied("name the destination host in the owner instruction")
		}
		return c.move(ctx, s, a.MoveHost, out)
	case *v1.ControlRequest_Environment:
		return c.conversationEnvironment(ctx, s, m)
	case *v1.ControlRequest_Observe:
		if err := knowledge.ConversationObservation(s.Design, actor, m, c.now()); err != nil {
			return invalid(err.Error())
		}
		return nil
	default:
		return denied(
			"use Design controls for work, the Shipper for publication or delivery_act for Director decisions",
		)
	}
}

// A Director already owns the active engineering commission. A routine
// replacement or retry cannot undo a stop, pause or superseded commission.
func (c *Controller) recoverWorker(ctx context.Context, s *state, actor string, m *v1.ControlRequest) error {
	if actor == s.DirectorSession && s.Execution == active && s.agreement().GetAuthorizeWork() {
		switch a := m.Action.(type) {
		case *v1.ControlRequest_Retry:
			i := s.invocation(a.Retry)
			if (i.GetRole() == engineer || i.GetRole() == implementer) && !i.Stopped {
				return s.retry(a.Retry)
			}
		case *v1.ControlRequest_ReplaceEngineer:
			ch := s.change(a.ReplaceEngineer)
			if i := s.invocation(ch.GetEngineer()); i != nil && !i.Stopped && ch.Candidate == "" {
				return c.replaceEngineer(ctx, s, a.ReplaceEngineer)
			}
		}
	}
	return denied("cite the latest owner instruction for this decision")
}

// readExecution uses the same sanitized projections as Inspect, including
// restored Observation bodies. Return only the requested part of the Design.
func (c *Controller) readExecution(
	ctx context.Context, s *state, req *v1.InspectRequest,
) (*connect.Response[v1.ReadDesignResponse], error) {
	if req.Part == pressurePart {
		view, err := c.pressureView(ctx, "", req)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&v1.ReadDesignResponse{Version: view.Msg.Version, Diff: view.Msg.Diff}), nil
	}
	view, err := c.executionView(ctx, s, "", req)
	if err != nil {
		return nil, err
	}
	d := &v1.Design{Generation: s.Generation, Execution: s.Execution, Environment: view.Msg.Environment}
	if a := view.Msg.Attempt; a != nil {
		d.Attempts = []*v1.CommandAttempt{a}
	}
	if o := view.Msg.Observation; o != nil {
		d.Observations = []*v1.Observation{o}
	}
	if b := view.Msg.Batch; b != nil {
		d.Batches = []*v1.RetryBatch{b}
	}
	return connect.NewResponse(&v1.ReadDesignResponse{Version: s.version, Design: d}), nil
}

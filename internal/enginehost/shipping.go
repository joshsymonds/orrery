package enginehost

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type shippingCommands interface {
	Shipping(context.Context, string) (store.Shipping, error)
	ShippingInstruction(context.Context, string, time.Time) (store.ShippingDirection, error)
	SetShippingInstruction(context.Context, string, string, time.Time, store.Maker, time.Time) error
}

func (s *epicService) ShippingEpic(
	ctx context.Context,
	req *connect.Request[v1.ShippingEpicRequest],
) (*connect.Response[v1.ShippingEpicResponse], error) {
	commands, ok := s.epics.(shippingCommands)
	if !ok {
		return nil, refuseEpic(connect.CodeUnavailable, epicUnavailableMessage)
	}
	id := strings.TrimSpace(req.Msg.GetId())
	if id == "" {
		return nil, refuseEpic(connect.CodeInvalidArgument, "missing Change id")
	}
	maker, err := s.controlMaker(ctx, id, req.Header())
	if err != nil {
		return nil, err
	}
	// Unknown named sessions normally fall back to owner. Never use that fallback
	// to authorize a shipping instruction.
	caller, _ := epicCallerOf(req.Header())
	if maker.By != store.MakerConversation && (maker.By != store.MakerOwner || caller.Session != "") {
		return nil, refuseEpic(connect.CodePermissionDenied, "shipping requires the owner or steering conversation")
	}
	text, until, err := shippingParameters(req.Msg)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if text != "" || req.Msg.GetClear() {
		if err = commands.SetShippingInstruction(ctx, id, text, until, maker, now); err != nil {
			return nil, epicControlError(id, err)
		}
	}
	direction, err := commands.ShippingInstruction(ctx, id, now)
	if err != nil {
		return nil, epicControlError(id, err)
	}
	d, err := commands.Shipping(ctx, id)
	if err != nil {
		return nil, epicControlError(id, err)
	}
	out := &v1.ShippingEpicResponse{
		Id:          id,
		Decision:    d.ID,
		State:       d.State,
		Target:      d.Target,
		Members:     d.Members,
		Reason:      d.Reason,
		Instruction: direction.Text,
		Until:       direction.Until,
	}
	if !d.Reconsider.IsZero() {
		out.Reconsider = d.Reconsider.UTC().Format(time.RFC3339Nano)
	}
	return connect.NewResponse(out), nil
}

func shippingParameters(req *v1.ShippingEpicRequest) (string, time.Time, error) {
	text := strings.TrimSpace(req.GetInstruction())
	if (text == "" && (req.GetInstruction() != "" || req.GetUntil() != "")) ||
		(req.GetClear() && text != "") {
		return "", time.Time{}, refuseEpic(
			connect.CodeInvalidArgument,
			"supply an instruction with optional expiry or clear it",
		)
	}
	var until time.Time
	var err error
	if req.GetUntil() != "" {
		until, err = time.Parse(time.RFC3339, req.GetUntil())
		if err != nil || until.IsZero() {
			return "", time.Time{}, refuseEpic(connect.CodeInvalidArgument, "until must be a future RFC 3339 timestamp")
		}
	}
	return text, until, nil
}

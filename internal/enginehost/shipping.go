package enginehost

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

type shippingCommands interface {
	ShippingStatus(context.Context, string, time.Time) (store.ShippingStatus, error)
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
	text, until, err := shippingParameters(req.Msg)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if text != "" || req.Msg.GetClear() {
		maker, makerErr := s.shippingMaker(ctx, id, req.Header())
		if makerErr != nil {
			return nil, makerErr
		}
		if err = commands.SetShippingInstruction(ctx, id, text, until, maker, now); err != nil {
			return nil, epicControlError(id, err)
		}
	}
	view, err := commands.ShippingStatus(ctx, id, now)
	if err != nil {
		return nil, epicControlError(id, err)
	}
	return connect.NewResponse(shippingResponse(id, view)), nil
}

func shippingResponse(id string, view store.ShippingStatus) *v1.ShippingEpicResponse {
	d := view.Decision
	out := &v1.ShippingEpicResponse{
		Id: id, Phase: view.Phase, Blocked: view.Blocked,
		Decision: d.ID, State: d.State, Target: d.Target, Members: d.Members, Reason: d.Reason,
		Instruction: view.Direction.Text, Until: view.Direction.Until,
	}
	switch {
	case view.Published:
		out.Status, out.Guidance = "published", view.Inactive
	case view.Inactive != "":
		out.Status, out.Guidance = "inactive", view.Inactive
	case d.State == store.ShippingSelected && slices.Contains(d.Members, id):
		out.Status = store.ShippingSelected
		out.Guidance = "Changes to this instruction reopen the selection before the first release step launches. " +
			"An instruction cannot undo a launch. Use change pause " + id + " for a hard hold."
	case d.State == store.ShippingSelected:
		out.Status = "queued"
		out.Guidance = "Another group holds the target. The Shipper reads this Change's active instruction " +
			"at the next decision after that group finishes or returns."
	case d.State == store.ShippingWaiting:
		out.Status = store.ShippingWaiting
		out.Reconsider = d.Reconsider.UTC().Format(time.RFC3339Nano)
		out.Guidance = "The Shipper will reconsider by the recorded time. Changed instructions reopen the wait immediately."
	default:
		out.Status = "pending"
		out.Guidance = "The Shipper reads active instructions at the next decision for this target. No time is set."
	}
	if view.Blocked {
		out.Guidance = "A hold blocks this Change. Instructions leave it in place. " + out.Guidance
	}
	return out
}

// CallerMaker also returns owner for a missing session. Only an actual
// empty-state pane may use owner authority when pane headers are present.
func (s *epicService) shippingMaker(ctx context.Context, id string, header http.Header) (store.Maker, error) {
	maker, err := s.controlMaker(ctx, id, header)
	if err != nil || maker.By == store.MakerConversation {
		return maker, err
	}
	denied := refuseEpic(connect.CodePermissionDenied, "shipping requires the owner or steering conversation")
	caller, named := epicCallerOf(header)
	if maker.By != store.MakerOwner || caller.Session != "" {
		return store.Maker{}, denied
	}
	if !named {
		if header.Get(protocol.HeaderTmux) != "" || header.Get(protocol.HeaderTmuxPane) != "" {
			return store.Maker{}, denied
		}
		return maker, nil
	}
	owner, err := s.shippingOwnerPane(ctx, caller)
	if err != nil {
		return store.Maker{}, err
	}
	if !owner {
		return store.Maker{}, denied
	}
	return maker, nil
}

func (s *epicService) shippingOwnerPane(ctx context.Context, caller store.EpicCaller) (bool, error) {
	session, ok, err := s.epics.CallerSession(ctx, caller)
	if err != nil {
		return false, epicStoreError(err)
	}
	if !ok {
		return false, nil
	}
	row, ok, err := s.epics.SteerTarget(ctx, session)
	if err != nil {
		return false, epicStoreError(err)
	}
	return ok && row.Kind == "" && row.State == "" && row.Server == caller.Server && row.Pane == caller.Pane, nil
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

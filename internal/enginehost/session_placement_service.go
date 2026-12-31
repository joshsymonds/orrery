package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/delivery/peer"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/hostrelay"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

// The controller admits calls under the same lock it uses to close a
// generation. An already-admitted action must return before cutover.
func (m *Manager) fenceActions(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.actionCounts[id] != 0 {
		return false
	}
	m.actionCounts[id] = -1
	return true
}

func (m *Manager) unfenceActions(id string) {
	m.mu.Lock()
	delete(m.actionCounts, id)
	m.mu.Unlock()
}

func (m *Manager) admitAction(id, generation string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := m.generation(id)
	if m.placementUnread.Load() || m.isMoving(id) && m.sessions[id] == nil {
		return false
	}
	valid := generation == "" && want == 0 || generation == strconv.FormatInt(want, 10)
	if m.actionCounts[id] < 0 || !valid {
		return false
	}
	m.actionCounts[id]++
	return true
}

func (m *Manager) endAction(id string) {
	m.mu.Lock()
	m.actionCounts[id]--
	if m.actionCounts[id] == 0 {
		delete(m.actionCounts, id)
	}
	m.mu.Unlock()
}

func (m *Manager) guardGeneration(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
		id := r.Header().Get(protocol.HeaderSession)
		if id != "" {
			if !m.admitAction(id, r.Header().Get(protocol.HeaderGeneration)) {
				return nil, errors.Join(
					connect.NewError(connect.CodeFailedPrecondition, errors.New("stale session placement")),
				)
			}
			defer m.endAction(id)
		}
		return next(ctx, r)
	}
}

type placementService struct {
	m     *Manager
	owner func(context.Context) bool
	goals *Goals
}

func locationWire(l store.SessionLocation) *v1.SessionLocation {
	return &v1.SessionLocation{Host: l.Host, Dir: l.Dir, Harness: l.Harness, Model: l.Model}
}

func placementWire(p store.SessionPlacement) *v1.Placement {
	return &v1.Placement{
		Id: p.ID, PlacementReason: p.PlacementReason,
		Operation:  p.Operation,
		Generation: p.Generation,
		Phase:      p.Phase,
		Reason:     p.Reason,
		Actual:     locationWire(p.Actual),
		Desired:    locationWire(p.Desired),
		Checkpoint: locationWire(p.Checkpoint),
		Queued:     int64(len(p.Queue)), ActualGeneration: p.ActualGeneration,
		CheckpointGeneration: p.CheckpointGeneration, CheckpointRevision: p.Revision,
		State: p.State, StateReason: p.StateReason, Reachable: p.Reachable,
	}
}

func (s placementService) Move(
	ctx context.Context,
	r *connect.Request[v1.MoveRequest],
) (*connect.Response[v1.MoveResponse], error) {
	a := r.Msg
	var instruction string
	if r.Header().Get(protocol.HeaderSession) != "" {
		if err := s.verify(ctx, r.Header(), a.Id); err != nil {
			return nil, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
		}
		if a.OwnerInstruction == "" {
			return nil, errors.Join(connect.NewError(connect.CodePermissionDenied,
				errors.New("cite the current owner instruction to move this conversation")))
		}
		instruction = a.OwnerInstruction
	} else if s.owner == nil || !s.owner(ctx) {
		return nil, errors.Join(connect.NewError(connect.CodePermissionDenied,
			errors.New("move from the owner conversation or the owner's controller socket")))
	}
	p, err := s.m.Move(
		ctx,
		MoveRequest{
			instruction:        instruction,
			ID:                 a.Id,
			Host:               a.Host,
			Harness:            a.Harness,
			Model:              a.Model,
			Operation:          a.Operation,
			ExpectedGeneration: a.ExpectedGeneration,
		},
	)
	if err != nil {
		return nil, errors.Join(connect.NewError(connect.CodeFailedPrecondition, err))
	}
	return connect.NewResponse(&v1.MoveResponse{Placement: placementWire(p)}), nil
}

func (s placementService) verify(ctx context.Context, h http.Header, id string) error {
	if id == "" || id != h.Get(protocol.HeaderSession) || s.goals == nil {
		return errors.New("use the calling conversation")
	}
	if host := hostrelay.VerifiedSessionHost(ctx, h, id); host != "" {
		row, err := s.m.engineRow(ctx, id)
		if err != nil || row.Host != host {
			return errors.New("wrong session host")
		}
		return nil
	}
	if err := peer.Authorize(ctx, s.goals.StateDir, id); err != nil {
		return fmt.Errorf("verify session: %w", err)
	}
	row, err := s.m.engineRow(ctx, id)
	if err != nil || row.Host != s.m.hostName {
		return errors.New("use the conversation on its current host")
	}
	return nil
}

func (s placementService) InspectSession(
	ctx context.Context,
	r *connect.Request[v1.InspectSessionRequest],
) (*connect.Response[v1.InspectSessionResponse], error) {
	if s.owner == nil || !s.owner(ctx) {
		if err := s.verify(ctx, r.Header(), r.Msg.Id); err != nil {
			return nil, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
		}
	}
	p, err := s.m.InspectPlacement(ctx, r.Msg.Id)
	if err != nil {
		return nil, commandError(err)
	}
	return connect.NewResponse(&v1.InspectSessionResponse{Placement: placementWire(p)}), nil
}

func (s placementService) SessionHistory(
	ctx context.Context,
	r *connect.Request[v1.SessionHistoryRequest],
) (*connect.Response[v1.SessionHistoryResponse], error) {
	id := r.Header().Get(protocol.HeaderSession)
	if err := s.verify(ctx, r.Header(), id); err != nil {
		return nil, errors.Join(connect.NewError(connect.CodePermissionDenied, err))
	}
	if r.Msg.Count <= 0 || r.Msg.Before < 0 {
		return nil, errors.Join(
			connect.NewError(connect.CodeInvalidArgument, errors.New("supply positive count and nonnegative before")),
		)
	}
	db, err := s.m.placementStore()
	if err != nil {
		return nil, commandError(err)
	}
	entries, err := db.SessionHistory(ctx, id, r.Msg.Before, r.Msg.Count)
	if err != nil {
		return nil, commandError(err)
	}
	out := new(v1.SessionHistoryResponse)
	for _, e := range entries {
		out.Entries = append(out.Entries, &v1.SessionHistoryEntry{Seq: e.Seq, Kind: e.Kind, Payload: e.Payload})
	}
	return connect.NewResponse(out), nil
}

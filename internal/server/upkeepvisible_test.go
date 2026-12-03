package server

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// upkeepVisibleStore is the epic store the upkeep listing test serves. ListEpics lists summaries as they are given, the
// upkeep epic marked; GetEpic answers not_found, which List never asks.
type upkeepVisibleStore struct {
	summaries []*enginev1.EpicSummary
}

func (f *upkeepVisibleStore) ListEpics(
	context.Context,
	*connect.Request[enginev1.ListEpicsRequest],
) (*connect.Response[enginev1.ListEpicsResponse], error) {
	return connect.NewResponse(&enginev1.ListEpicsResponse{Epics: f.summaries}), nil
}

func (f *upkeepVisibleStore) GetEpic(
	context.Context,
	*connect.Request[enginev1.GetEpicRequest],
) (*connect.Response[enginev1.GetEpicResponse], error) {
	return nil, connect.NewError(connect.CodeNotFound, errors.New("synthetic not found"))
}

// TestUpkeepEpicVisible_ServeList checks that serve's epic list marks the upkeep epic as upkeep and leaves the ordinary
// epic of the same repository unmarked.
func TestUpkeepEpicVisible_ServeList(t *testing.T) {
	t.Parallel()
	const upkeepID = "synthetic-repo-0a1b2c3/upkeep-visible"
	const ordinaryID = "synthetic-repo-0a1b2c3/ordinary-visible"
	client := epicStoreServe(t, &epicsFake{}, &upkeepVisibleStore{summaries: []*enginev1.EpicSummary{
		{Id: upkeepID, Repository: "/work/synthetic-repo", Title: "Upkeep", Phase: "accepted",
			Created: 1700000000, Changed: 1700000100, Upkeep: true},
		{Id: ordinaryID, Repository: "/work/synthetic-repo", Title: "Ordinary", Phase: "accepted",
			Created: 1700000000, Changed: 1700000100},
	}})

	upkeep := map[string]bool{}
	for _, epic := range epicsList(t, client) {
		upkeep[epic.GetId()] = epic.GetUpkeep()
	}
	if len(upkeep) != 2 {
		t.Fatalf("List lists %d epics, want the upkeep epic and the ordinary one", len(upkeep))
	}
	if !upkeep[upkeepID] {
		t.Errorf("List marks %s as upkeep = false, want true", upkeepID)
	}
	if upkeep[ordinaryID] {
		t.Errorf("List marks %s as upkeep = true, want false", ordinaryID)
	}
}

package main

import (
	"context"
	"encoding/json"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// upkeepVisibleEpics is an EpicsClient that lists the summaries it is given. Every other call is answered by the
// recordingEpics it embeds.
type upkeepVisibleEpics struct {
	*recordingEpics
	summaries []*v1.EpicSummary
}

func (f *upkeepVisibleEpics) ListEpics(
	_ context.Context,
	req *connect.Request[v1.ListEpicsRequest],
) (*connect.Response[v1.ListEpicsResponse], error) {
	return respond(f.recordingEpics, req.Msg, &v1.ListEpicsResponse{Epics: f.summaries})
}

// TestUpkeepEpicVisible_EpicListCommand checks that `orrery epic list` prints "upkeep": true for the upkeep epic and
// false for the ordinary epic of the same repository.
func TestUpkeepEpicVisible_EpicListCommand(t *testing.T) {
	t.Parallel()
	const upkeepID = "demo-0a1b2c3/upkeep-visible"
	fake := &upkeepVisibleEpics{recordingEpics: newRecordingEpics(), summaries: []*v1.EpicSummary{
		{Id: upkeepID, Repository: "/work/demo", Title: "Upkeep", Phase: "accepted", Upkeep: true},
		{Id: epicTestID, Repository: "/work/demo", Title: "Login with passkeys", Phase: "accepted"},
	}}

	stdout, _, err := runEpicCommand(t, fake, nil, "list")
	if err != nil {
		t.Fatalf("orrery epic list: %v", err)
	}
	var listed struct {
		Epics []struct {
			ID     string `json:"id"`
			Upkeep bool   `json:"upkeep"`
		} `json:"epics"`
	}
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		t.Fatalf("orrery epic list printed %q, want a JSON listing: %v", stdout, err)
	}
	if len(listed.Epics) != 2 {
		t.Fatalf("orrery epic list printed %d epics, want 2: %s", len(listed.Epics), stdout)
	}
	upkeep := map[string]bool{}
	for _, epic := range listed.Epics {
		upkeep[epic.ID] = epic.Upkeep
	}
	if !upkeep[upkeepID] {
		t.Errorf("orrery epic list marks %s as upkeep = false, want true: %s", upkeepID, stdout)
	}
	if upkeep[epicTestID] {
		t.Errorf("orrery epic list marks %s as upkeep = true, want false: %s", epicTestID, stdout)
	}
}

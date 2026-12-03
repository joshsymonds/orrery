package stepmcp

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestUpkeepEpicVisible_EpicListTool checks that the epic_list tool's result, protojson of the listing, shows
// "upkeep": true for the upkeep epic and false for the ordinary epic of the same repository.
func TestUpkeepEpicVisible_EpicListTool(t *testing.T) {
	t.Parallel()
	const upkeepID = "demo-0a1b2c3/upkeep-visible"
	fake := &fakeEpics{listReply: &v1.ListEpicsResponse{Epics: []*v1.EpicSummary{
		{Id: upkeepID, Repository: "/work/demo", Title: "Upkeep", Phase: "accepted", Upkeep: true},
		{Id: testEpicID, Repository: "/work/demo", Title: "Login with passkeys", Phase: "accepted"},
	}}}
	p := newPeer(t, nil, fake)

	outcome := p.tool("epic_list", `{}`)

	if outcome.isError {
		t.Fatalf("epic_list returned an error: %s", outcome.text)
	}
	epics, ok := decodeObject(t, outcome.text)["epics"].([]any)
	if !ok || len(epics) != 2 {
		t.Fatalf("epic_list result = %s, want the upkeep epic and the ordinary one", outcome.text)
	}
	upkeep := map[string]bool{}
	for _, item := range epics {
		epic, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("epic_list entry = %v, want an object", item)
		}
		id, idOK := epic["id"].(string)
		flag, flagOK := epic["upkeep"].(bool)
		if !idOK || !flagOK {
			t.Fatalf("epic_list entry = %v, want a string id and a boolean upkeep", epic)
		}
		upkeep[id] = flag
	}
	if !upkeep[upkeepID] {
		t.Errorf("epic_list marks %s as upkeep = false, want true: %s", upkeepID, outcome.text)
	}
	if upkeep[testEpicID] {
		t.Errorf("epic_list marks %s as upkeep = true, want false: %s", testEpicID, outcome.text)
	}
}

package server

import (
	"testing"
	"time"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// parkServedAt returns the time the synthetic park of each test is made at.
func parkServedAt() time.Time {
	return time.Unix(1_700_000_100, 0)
}

// parkServedListed returns the epic of syntheticEpicID in the answer of List, and fails the test when List lists none.
func parkServedListed(t *testing.T, epics []*orreryv1.Epic) *orreryv1.Epic {
	t.Helper()
	for _, epic := range epics {
		if epic.GetId() == syntheticEpicID {
			return epic
		}
	}
	t.Fatalf("List = %v, want the epic %s", epicIDs(epics), syntheticEpicID)
	return nil
}

// TestParkServedNotNeedingGetAndListServeAPlannerOrOrchestratorPark shows that Get and List serve a park the planner or
// the orchestrator holds, a branch, ref_move or orchestrator park, as parked: the answer carries the park's reason and
// its class, the epic opens no open question, and its centre is running rather than asks, so the owner is not asked for
// it.
func TestParkServedNotNeedingGetAndListServeAPlannerOrOrchestratorPark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		class  store.ParkClass
		reason string
	}{
		{name: "a branch park", class: store.ParkClassBranch, reason: "synthetic epic branch is gone"},
		{name: "a ref_move park", class: store.ParkClassRefMove, reason: "synthetic ref moved without an explanation"},
		{name: "an orchestrator park", class: store.ParkClassOrchestrator, reason: "synthetic role does not resolve"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			st := openEpicAnswerStore(t)
			if err := st.ParkEpic(t.Context(), syntheticEpicID, tt.class, tt.reason, parkServedAt()); err != nil {
				t.Fatalf("ParkEpic: %v", err)
			}
			client := epicStoreServe(t, &epicsFake{}, serveEngineEpics(t, st))

			got := epicsGet(t, client, syntheticEpicID)
			if got.GetParked() != tt.reason || got.GetParkClass() != string(tt.class) {
				t.Errorf("Get parked = %q with class %q, want %q with class %q",
					got.GetParked(), got.GetParkClass(), tt.reason, tt.class)
			}
			if got.GetEpic().GetParkClass() != string(tt.class) {
				t.Errorf("Get epic park_class = %q, want %q", got.GetEpic().GetParkClass(), tt.class)
			}
			if n := len(got.GetQuestions()); n != 0 {
				t.Errorf("Get open questions = %d, want none", n)
			}
			if got.GetCentre() != centerRunning {
				t.Errorf("Get centre = %q, want %q: the owner is not asked for this park",
					got.GetCentre(), centerRunning)
			}

			listed := parkServedListed(t, epicsList(t, client))
			if listed.GetParked() != tt.reason || listed.GetParkClass() != string(tt.class) {
				t.Errorf("List parked = %q with class %q, want %q with class %q",
					listed.GetParked(), listed.GetParkClass(), tt.reason, tt.class)
			}
			if listed.GetOpenQuestions() != 0 {
				t.Errorf("List open questions = %d, want none", listed.GetOpenQuestions())
			}
		})
	}
}

// TestParkServedNotNeedingReleaseOwnerStopStillAsks shows the owner's own release stop keeps asking him: the answer
// carries its reason and class, and its centre is asks.
func TestParkServedNotNeedingReleaseOwnerStopStillAsks(t *testing.T) {
	t.Parallel()
	const reason = "synthetic owner stopped the release"
	st := openEpicAnswerStore(t)
	if err := st.ParkEpic(t.Context(), syntheticEpicID, store.ParkClassReleaseOwnerStop, reason,
		parkServedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	client := epicStoreServe(t, &epicsFake{}, serveEngineEpics(t, st))

	got := epicsGet(t, client, syntheticEpicID)
	if got.GetParked() != reason || got.GetParkClass() != string(store.ParkClassReleaseOwnerStop) {
		t.Errorf("Get parked = %q with class %q, want %q with class %q", got.GetParked(), got.GetParkClass(),
			reason, store.ParkClassReleaseOwnerStop)
	}
	if got.GetCentre() != centerAsks {
		t.Errorf("Get centre = %q, want %q: the owner's own stop stays his", got.GetCentre(), centerAsks)
	}
	listed := parkServedListed(t, epicsList(t, client))
	if listed.GetParkClass() != string(store.ParkClassReleaseOwnerStop) {
		t.Errorf("List park_class = %q, want %q", listed.GetParkClass(), store.ParkClassReleaseOwnerStop)
	}
}

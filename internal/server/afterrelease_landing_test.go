package server

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestAfterReleaseLandingServed: an epic that landed answers its landing from the engine's GetEpic and from serve's
// epic read, and an epic that has not landed answers 0 from both.
func TestAfterReleaseLandingServed(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openEpicAnswerStore(t)
	landed := time.Unix(1_700_000_500, 0)
	if err := st.SetEpicLanding(ctx, syntheticEpicID, landed); err != nil {
		t.Fatalf("SetEpicLanding: %v", err)
	}
	const unlanded = "synthetic-repo/beta"
	created := time.Unix(1_700_000_000, 0)
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID: unlanded, Repository: "/synthetic/repo", Title: "unlanded epic", Phase: "accepted",
		Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}

	engine := serveEngineEpics(t, st)
	served := epicStoreServe(t, &epicsFake{}, engine)
	for _, tc := range []struct {
		id   string
		want int64
	}{
		{id: syntheticEpicID, want: landed.Unix()},
		{id: unlanded, want: 0},
	} {
		got, err := engine.GetEpic(ctx, connect.NewRequest(&enginev1.GetEpicRequest{Id: tc.id}))
		if err != nil {
			t.Fatalf("GetEpic %s: %v", tc.id, err)
		}
		if landing := got.Msg.GetEpic().GetLanding(); landing != tc.want {
			t.Errorf("GetEpic %s landing = %d, want %d", tc.id, landing, tc.want)
		}

		reply, err := served.Get(ctx, connect.NewRequest(&orreryv1.EpicsGetRequest{Id: tc.id}))
		if err != nil {
			t.Fatalf("Get %s: %v", tc.id, err)
		}
		if landing := reply.Msg.GetEpic().GetLanding(); landing != tc.want {
			t.Errorf("served epic %s landing = %d, want %d", tc.id, landing, tc.want)
		}
	}
}

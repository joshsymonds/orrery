package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// listStepsAs calls ListSteps, with session as the caller header when it is not empty, and returns the reply's message or
// the call's error.
func listStepsAs(client enginev1connect.StepsClient, session string) (*v1.ListStepsResponse, error) {
	req := connect.NewRequest(&v1.ListStepsRequest{})
	if session != "" {
		req.Header().Set(protocol.HeaderSession, session)
	}
	resp, err := client.ListSteps(context.Background(), req)
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func TestStepByPartListCaller(t *testing.T) {
	t.Run("a list without caller headers is failed_precondition", func(t *testing.T) {
		fake := &fakeStepCommands{}
		path, _ := startServerWithSteps(t, nil, fake)

		_, err := listStepsAs(newStepClient(t, path), "")
		if got := connect.CodeOf(err); got != connect.CodeFailedPrecondition {
			t.Fatalf("ListSteps code = %v, want %v (error %v)", got, connect.CodeFailedPrecondition, err)
		}
		if got := fake.recordedAsks(); len(got) != 0 {
			t.Fatalf("ListSteps without headers reached CallerListings as %+v", got)
		}
		if got := fake.recordedRunningLists(); got != 0 {
			t.Fatalf("ListSteps without headers reached RunningListings %d times, want 0", got)
		}
	})

	t.Run("Steps.CallerListings resolves the session over a real store", func(t *testing.T) {
		st := seededCallerStore(t)
		steps := &Steps{store: st}

		listed, err := steps.CallerListings(t.Context(), store.Caller{Session: "session-7"})
		if err != nil {
			t.Fatalf("CallerListings: %v", err)
		}
		if got, want := listingIDs(listed), []string{"first", "second"}; !slices.Equal(got, want) {
			t.Fatalf("CallerListings of session-7 = %v, want %v", got, want)
		}
	})

	t.Run("Steps.CallerListings returns an empty list for a caller with no sessions row", func(t *testing.T) {
		st := seededCallerStore(t)
		steps := &Steps{store: st}

		none, err := steps.CallerListings(t.Context(), store.Caller{Session: "session-9"})
		if err != nil {
			t.Fatalf("CallerListings of a caller with no row: %v", err)
		}
		if len(none) != 0 {
			t.Fatalf("CallerListings of a caller with no row = %v, want none", listingIDs(none))
		}
	})
}

// seededCallerStore opens a store that holds two sessions and, under session-7, two steps that start at one time: first,
// then second. A step under session-8 is in it too, and so is a step with no caller, which a caller with no sessions
// row would be given if the caller were not checked first.
func seededCallerStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store Close: %v", err)
		}
	})
	session7 := store.Caller{Session: "session-7"}
	ops := []store.EngineOp{
		store.EngineAdd{ID: "session-7", Dir: "/work/a", State: "idle"},
		store.EngineAdd{ID: "session-8", Dir: "/work/b", State: "idle"},
		store.StepAdd{ID: "first", Agent: "implementer", Prompt: "do it", Caller: session7},
		store.StepAdd{ID: "second", Agent: "implementer", Prompt: "do it", Caller: session7},
		store.StepAdd{
			ID: "theirs", Agent: "implementer", Prompt: "do it", Caller: store.Caller{Session: "session-8"},
		},
		store.StepAdd{ID: "orphan", Agent: "implementer", Prompt: "do it"},
	}
	if err := st.ApplyEngine(ctx, ops, fixedClock()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	return st
}

// listingIDs returns the id of each listing in order.
func listingIDs(listings []store.StepListing) []string {
	ids := make([]string, 0, len(listings))
	for _, listing := range listings {
		ids = append(ids, listing.ID)
	}
	return ids
}

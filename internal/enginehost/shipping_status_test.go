package enginehost

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func shippingReady(t *testing.T, st *store.Store, id, repo string) {
	t.Helper()
	ctx := t.Context()
	now := fixedClock()
	row := store.ChangeRow{
		ID: id, Repository: repo, Phase: store.PhaseClean, ReleaseSteps: releaseTestSteps(), Created: now,
	}
	if err := st.CreateEpic(ctx, row); err != nil {
		t.Fatal(err)
	}
	if err := st.StartRelease(ctx, id, now); err != nil {
		t.Fatal(err)
	}
	run := store.NodeRun{Path: "release", ID: id + "-release", Node: "release", Kind: "release", Attempt: 1}
	if err := st.StartNodes(ctx, id, []store.NodeRun{run}, nil, now); err != nil {
		t.Fatal(err)
	}
	ready := store.ReleaseRun{Part: store.ReleasePartShipping, Attempt: 1, Step: "ready-" + id,
		End: store.ShippingReady, Evidence: `{"id":"ready-` + id + `","state":"ready"}`, At: now}
	if err := st.RecordRelease(ctx, id, ready); err != nil {
		t.Fatal(err)
	}
}

func shippingDecide(t *testing.T, st *store.Store, id string, d store.Shipping) {
	t.Helper()
	q, err := st.ShippingQueue(t.Context(), id, fixedClock())
	if err != nil {
		t.Fatal(err)
	}
	d.Input = store.ShippingInput(q)
	if err := st.DecideShipping(t.Context(), id, q, d, fixedClock()); err != nil {
		t.Fatal(err)
	}
}

func TestShippingTargetSelection(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	c := newEpicsClient(t, startEpicServer(t, st))
	// Two different repositories share the deployment destination.
	shippingReady(t, st, "publisher", releaseTestRepo)
	shippingReady(t, st, "queued", "/work/other")
	shippingDecide(t, st, "publisher", store.Shipping{
		ID: "old", State: store.ShippingWaiting, Target: releaseTestRepo,
		Reason: "old wait", Reconsider: fixedClock().Add(time.Hour),
	})
	group := store.Shipping{
		ID: "current", State: store.ShippingSelected, Target: releaseTestRepo,
		Members: []string{"publisher"}, Reason: "unblock dependents",
	}
	shippingDecide(t, st, "publisher", group)
	for _, id := range []string{"queued", "publisher"} {
		req := connect.NewRequest(&v1.ShippingEpicRequest{Id: id, Instruction: "expedite " + id})
		reply, err := c.ShippingEpic(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		got := reply.Msg
		if id == "queued" && (got.GetStatus() != "queued" || !strings.Contains(got.GetGuidance(), "next decision")) {
			t.Errorf("direction for queued Change: %v", got)
		}
		if id == "publisher" && (got.GetStatus() != "selected" || !strings.Contains(got.GetGuidance(), "reopen") ||
			!strings.Contains(got.GetGuidance(), "change pause publisher")) {
			t.Errorf("direction for selected Change: %v", got)
		}
		if got.GetDecision() != group.ID || got.GetState() != group.State || got.GetTarget() != group.Target ||
			got.GetReason() != group.Reason || !slices.Equal(got.GetMembers(), group.Members) ||
			got.GetReconsider() != "" || got.GetInstruction() != req.Msg.GetInstruction() {
			t.Errorf("%s: want current group and own instruction, got %v", id, got)
		}
	}
}

func TestShippingWaitTiming(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	shippingReady(t, st, epicServiceID, releaseTestRepo)
	c := newEpicsClient(t, startEpicServer(t, st))
	call := func(instruction string) *v1.ShippingEpicResponse {
		t.Helper()
		req := connect.NewRequest(&v1.ShippingEpicRequest{Id: epicServiceID, Instruction: instruction})
		reply, err := c.ShippingEpic(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return reply.Msg
	}
	wait := store.Shipping{
		ID: "past", State: store.ShippingWaiting, Target: releaseTestRepo,
		Reason: "await review", Reconsider: fixedClock().Add(time.Hour),
	}
	shippingDecide(t, st, epicServiceID, wait)
	if got := call(""); got.GetReconsider() != "" || got.GetState() == store.ShippingWaiting {
		t.Errorf("past deadline still current: %v", got)
	}
	wait.ID = "future"
	wait.Reconsider = time.Now().UTC().Add(time.Hour)
	shippingDecide(t, st, epicServiceID, wait)
	got := call("")
	if got.GetStatus() != "waiting" || got.GetDecision() != wait.ID ||
		got.GetReconsider() != wait.Reconsider.Format(time.RFC3339Nano) {
		t.Errorf("missing live wait: %v", got)
	}
	got = call("ship alone")
	if got.GetStatus() != "pending" || got.GetReconsider() != "" || got.GetDecision() != "" {
		t.Errorf("stale wait after correction: %v", got)
	}
}

func TestShippingSelectionBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	shippingReady(t, st, epicServiceID, releaseTestRepo)
	c := newEpicsClient(t, startEpicServer(t, st))
	shippingDecide(t, st, epicServiceID, store.Shipping{
		ID: "group", State: store.ShippingSelected, Target: releaseTestRepo,
		Members: []string{epicServiceID}, Reason: "ready now",
	})
	if err := st.PauseEpic(ctx, epicServiceID, store.Maker{By: store.MakerOwner}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	req := &v1.ShippingEpicRequest{Id: epicServiceID, Instruction: "ship alone"}
	res, err := c.ShippingEpic(ctx, connect.NewRequest(req))
	if err != nil || !res.Msg.GetBlocked() || res.Msg.GetStatus() != "selected" ||
		!strings.Contains(res.Msg.GetGuidance(), "hold") || res.Msg.GetInstruction() != "ship alone" {
		t.Fatalf("held selection: %v %v", res, err)
	}
	if err := st.ResumeEpic(ctx, epicServiceID, store.Maker{By: store.MakerOwner}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	first := store.ReleaseRun{Part: store.ReleasePartStep, Attempt: 1, Position: 1, Passed: true, At: fixedClock()}
	if err := st.RecordRelease(ctx, epicServiceID, first); err != nil {
		t.Fatal(err)
	}
	res, err = c.ShippingEpic(ctx, connect.NewRequest(&v1.ShippingEpicRequest{Id: epicServiceID}))
	if err != nil || res.Msg.GetStatus() != "published" || res.Msg.GetDecision() != "group" ||
		res.Msg.GetInstruction() != "" || !strings.Contains(res.Msg.GetGuidance(), "first release step") {
		t.Fatalf("published selection: %v %v", res, err)
	}
	_, err = c.ShippingEpic(ctx, connect.NewRequest(&v1.ShippingEpicRequest{Id: epicServiceID, Clear: true}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "published") {
		t.Errorf("clear after publication: %v", err)
	}
}

// A completed Change keeps its own group for inspection even after a
// different selection occupies the target.
func TestShippingSelectionHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	c := newEpicsClient(t, startEpicServer(t, st))
	shippingReady(t, st, epicServiceID, releaseTestRepo)
	read := func() *v1.ShippingEpicResponse {
		t.Helper()
		res, err := c.ShippingEpic(ctx, connect.NewRequest(&v1.ShippingEpicRequest{Id: epicServiceID}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	if got := read(); got.GetStatus() != "pending" || got.GetTarget() != releaseTestRepo || got.GetDecision() != "" {
		t.Errorf("before selection: %v", got)
	}
	shippingDecide(t, st, epicServiceID, store.Shipping{
		ID: "original", Target: releaseTestRepo, State: store.ShippingSelected,
		Members: []string{epicServiceID}, Reason: "ready now",
	})
	if err := st.VerifyRelease(ctx, epicServiceID, 1, "check deployment", fixedClock()); err != nil {
		t.Fatal(err)
	}
	shippingReady(t, st, "another", releaseTestRepo)
	shippingDecide(t, st, "another", store.Shipping{
		ID: "new", Target: releaseTestRepo, State: store.ShippingSelected,
		Members: []string{"another"}, Reason: "ready now",
	})
	if got := read(); got.GetStatus() != "inactive" || got.GetDecision() != "original" ||
		!slices.Equal(got.GetMembers(), []string{epicServiceID}) || got.GetReconsider() != "" {
		t.Errorf("after publication: %v", got)
	}
}

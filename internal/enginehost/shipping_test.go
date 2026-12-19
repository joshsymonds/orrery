package enginehost

import (
	"context"
	"maps"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShippingEpicAuthority(t *testing.T) {
	t.Parallel()
	c := steerOnlyWorld(t)
	call := func(who, text, until string, clearIt bool) (string, error) {
		req := connect.NewRequest(
			&v1.ShippingEpicRequest{Id: epicServiceID, Instruction: text, Until: until, Clear: clearIt},
		)
		if who != "" {
			maps.Copy(req.Header(), sessionHeader(who))
		}
		reply, err := c.ShippingEpic(t.Context(), req)
		if err != nil {
			return "", err
		}
		return reply.Msg.GetInstruction(), nil
	}
	if got, err := call(steerOnlySteerer, "next release", "", false); err != nil || got != "next release" {
		t.Fatalf("direct: %q %v", got, err)
	}
	for _, who := range []string{steerOnlyStep, steerOnlyOther} {
		if got, err := call(who, "", "", false); err != nil || got != "next release" {
			t.Errorf("read by %s: %q %v", who, got, err)
		}
	}
	for _, who := range []string{steerOnlyStep, steerOnlyOther, "missing", steerOnlyPaneID} {
		if _, err := call(who, "rush", "", false); err == nil {
			t.Errorf("allowed set by %s", who)
		}
		if _, err := call(who, "", "", true); err == nil {
			t.Errorf("allowed %s", who)
		}
	}
	if _, err := call("", "rush", "tomorrow", false); err == nil {
		t.Error("accepted invalid expiry")
	}
	if _, err := call("", "rush", "", true); err == nil {
		t.Error("accepted conflicting directions")
	}
	if got, err := call("", "", "", false); err != nil || got != "next release" {
		t.Fatalf("read: %q %v", got, err)
	}
	if got, err := call("", "", "", true); err != nil || got != "" {
		t.Fatalf("clear: %q %v", got, err)
	}
}

// The pane mapping survived the session it named. CallerMaker falls back to
// owner when it cannot find that session.
type staleShippingPane struct{ *store.Store }

func (staleShippingPane) CallerSession(context.Context, store.EpicCaller) (string, bool, error) {
	return "gone", true, nil
}

func TestShippingPaneAuthority(t *testing.T) {
	t.Parallel()
	st, c := steerAmendWorld(t)
	ctx := t.Context()
	req := func(pane string) *connect.Request[v1.ShippingEpicRequest] {
		return steerOnlyRequest(paneHeader(pane), &v1.ShippingEpicRequest{Id: epicServiceID, Instruction: "ship alone"})
	}
	if _, err := c.ShippingEpic(ctx, req("%9")); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("missing pane: %v", err)
	}
	stale := &epicService{epics: staleShippingPane{st}}
	if _, err := stale.ShippingEpic(ctx, req("%9")); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("stale pane: %v", err)
	}
	if got, err := c.ShippingEpic(ctx, req(steerOnlyPane)); err != nil || got.Msg.GetInstruction() != "ship alone" {
		t.Fatalf("owner pane: %v %v", got, err)
	}
}

func TestShippingCallRecorded(t *testing.T) {
	t.Parallel()
	rec := &fakeEpicRecorder{}
	st, client := epicCallFixture(t, rec)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: epicServiceID, Phase: "accepted", Created: fixedClock(), ReleaseSteps: releaseTestSteps(),
	}); err != nil {
		t.Fatal(err)
	}
	req := steerOnlyRequest(sessionHeader(epicCallSession), &v1.ShippingEpicRequest{Id: " " + epicServiceID + " "})
	if _, err := client.ShippingEpic(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	wantEpicCall(t, rec.recorded(), epicCall{
		epic:   epicServiceID,
		caller: store.EpicCaller{Session: epicCallSession},
		call:   "change_shipping",
		at:     epicCallAt(),
	})
}

func TestShippingInactiveChanges(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	c := newEpicsClient(t, startEpicServer(t, st))
	for _, phase := range []string{"accepted", store.PhaseVerifying, "released", "done",
		store.PhaseClosedAbandoned, store.PhaseClosedShipped, store.PhaseClosedSuperseded} {
		row := store.ChangeRow{ID: phase, Phase: phase, Created: fixedClock(), ReleaseSteps: releaseTestSteps()}
		want := phase
		if phase == "accepted" {
			row.ReleaseSteps = nil
			want = "no release steps"
		}
		if err := st.CreateEpic(ctx, row); err != nil {
			t.Fatal(err)
		}
		read, err := c.ShippingEpic(ctx, connect.NewRequest(&v1.ShippingEpicRequest{Id: row.ID}))
		if err != nil || read.Msg.GetStatus() != "inactive" || read.Msg.GetPhase() != phase ||
			!strings.Contains(read.Msg.GetGuidance(), want) || read.Msg.GetInstruction() != "" {
			t.Errorf("inactive read %s: %v %v", phase, read, err)
		}
		for _, msg := range []*v1.ShippingEpicRequest{{Id: row.ID, Instruction: "rush"}, {Id: row.ID, Clear: true}} {
			_, err = c.ShippingEpic(ctx, connect.NewRequest(msg))
			if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), want) {
				t.Errorf("inactive %v: %v, want refusal naming %q", msg, err, want)
			}
		}
	}
}

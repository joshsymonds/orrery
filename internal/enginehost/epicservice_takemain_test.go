package enginehost

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// takeMainReason is the reason the take main tests send.
const takeMainReason = "Main holds the new gate script"

// TestEpicTakeMainRecordsTheRequestAndADecisionByEachCaller: the owner, the conversation that steers the epic and a
// conversation that does not each ask the epic to take main. Each call is accepted, records one request and one
// decision that holds the reason and names its caller as the maker, and returns the epic read back.
func TestEpicTakeMainRecordsTheRequestAndADecisionByEachCaller(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	engines := []store.EngineOp{
		store.EngineAdd{ID: steerOnlySteerer, Dir: "/work/steerer"},
		store.EngineAdd{ID: steerOnlyOther, Dir: "/work/other"},
	}
	if err := st.ApplyEngine(ctx, engines, fixedClock()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	client := newEpicsClient(t, serveEpicsWith(t, st, fixedSteering{}))
	if err := steererSetCreate(t, st, client, stepGitTestRepo(t), sessionHeader(steerOnlySteerer)); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	callers := []struct {
		name   string
		header http.Header
		maker  store.Maker
	}{
		{"the owner", nil, store.Maker{By: store.MakerOwner}},
		{"the steering conversation", sessionHeader(steerOnlySteerer), store.Maker{
			By: store.MakerConversation, Session: steerOnlySteerer,
		}},
		{"a conversation that does not steer", sessionHeader(steerOnlyOther), store.Maker{
			By: store.MakerConversation, Session: steerOnlyOther,
		}},
	}
	for i, caller := range callers {
		req := steerOnlyRequest(caller.header, &v1.TakeMainEpicRequest{Id: epicServiceID, Reason: takeMainReason})
		asked, err := client.TakeMainEpic(ctx, req)
		if err != nil {
			t.Fatalf("TakeMainEpic by %s: %v", caller.name, err)
		}
		if got := getEpicOK(t, client); !proto.Equal(got, asked.Msg.GetEpic()) {
			t.Errorf("TakeMainEpic by %s returned %v, want the stored epic %v", caller.name, asked.Msg.GetEpic(), got)
		}
		row, err := st.Epic(ctx, epicServiceID)
		if err != nil {
			t.Fatalf("Epic: %v", err)
		}
		last := row.Decisions[len(row.Decisions)-1]
		if last.Text != "take main: "+takeMainReason || last.Maker != caller.maker {
			t.Errorf(
				"decision after the call by %s = %+v, want the reason made by %+v",
				caller.name,
				last,
				caller.maker,
			)
		}
		takes, err := st.MainTakes(ctx, epicServiceID)
		if err != nil {
			t.Fatalf("MainTakes: %v", err)
		}
		if len(takes) != i+1 || takes[i].Path != store.TakeMainPath(int64(i+1)) {
			t.Errorf("take main requests after the call by %s = %+v, want %d, the last at %s", caller.name, takes,
				i+1, store.TakeMainPath(int64(i+1)))
		}
	}
}

// TestEpicTakeMainRefusals: an empty id and a blank reason are refused before the store is asked, an unknown epic is
// NotFound, and an epic in release is refused with what its release does instead. No refused call records a request.
func TestEpicTakeMainRefusals(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	createEpicOK(t, st, client, fullEpicRequest(stepGitTestRepo(t), epicServiceID))
	take := func(id, reason string) error {
		_, err := client.TakeMainEpic(ctx, connect.NewRequest(&v1.TakeMainEpicRequest{Id: id, Reason: reason}))
		return err
	}

	wantConnectError(t, take("", takeMainReason), connect.CodeInvalidArgument, "id: empty")
	wantConnectError(t, take(epicServiceID, " \t "), connect.CodeInvalidArgument, "reason: empty")
	const missing = "synthetic-repo-0a1b2c3/no-such-epic"
	wantConnectError(t, take(missing, takeMainReason), connect.CodeNotFound, "id: no epic "+missing)

	owner := store.Maker{By: store.MakerOwner}
	if _, err := st.CloseEpic(ctx, epicServiceID, "abandoned", "", "owner", owner, fixedClock()); err != nil {
		t.Fatalf("CloseEpic: %v", err)
	}
	wantConnectError(t, take(epicServiceID, takeMainReason), connect.CodeFailedPrecondition,
		store.TakeMainRefusal(epicServiceID, store.PhaseClosedAbandoned))
	takes, err := st.MainTakes(ctx, epicServiceID)
	if err != nil {
		t.Fatalf("MainTakes: %v", err)
	}
	if len(takes) != 0 {
		t.Errorf("take main requests after the refused calls = %+v, want none", takes)
	}
}

// TestEpicTakeMainIsRecordedAsEpicTakeMain: the call records under the name of its tool, change_take_main.
func TestEpicTakeMainIsRecordedAsEpicTakeMain(t *testing.T) {
	t.Parallel()
	rec := &fakeEpicRecorder{}
	st, client := epicCallFixture(t, rec)
	createEpicOK(t, st, client, fullEpicRequest(stepGitTestRepo(t), epicServiceID))

	req := connect.NewRequest(&v1.TakeMainEpicRequest{Id: epicServiceID, Reason: takeMainReason})
	req.Header().Set(protocol.HeaderSession, epicCallSession)
	if _, err := client.TakeMainEpic(t.Context(), req); err != nil {
		t.Fatalf("TakeMainEpic: %v", err)
	}
	wantEpicCall(t, rec.recorded(), epicCall{
		epic: epicServiceID, caller: store.EpicCaller{Session: epicCallSession}, call: "change_take_main",
		at: epicCallAt(),
	})
}

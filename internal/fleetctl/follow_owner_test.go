package fleetctl_test

import (
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Replay an older controller's inbox through the Keeper without attaching
// a feed first. The launch still owns its call when the follow ends.
func TestLegacyGateFollowCannotSettleLaunch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	rig := newDurableRig(t)
	const epic = "legacy-gate"
	seq, err := rig.store.StartHostCall(ctx, store.HostCall{Epic: epic, Call: "run build"}, inboxNow())
	if err != nil {
		t.Fatal(err)
	}
	owner := store.WorkOwner{Epic: epic, Seq: seq}
	queue := func(kind fleetv1.WorkKind, work *fleetv1.Work) string {
		t.Helper()
		data, err := proto.Marshal(work)
		if err != nil {
			t.Fatal(err)
		}
		id, err := rig.store.QueueWork(ctx, paneHost, kind, owner, data, inboxNow())
		if err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(id, 10)
	}
	const gateLaunch = fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH
	launch := queue(gateLaunch, emptyWorkOf(t, gateLaunch))
	follow := queue(fleetv1.WorkKind_WORK_KIND_FOLLOW, &fleetv1.Work{Kind: &fleetv1.Work_Follow{
		Follow: &fleetv1.Follow{HolderDir: "gate-holder", Gate: true},
	}})
	keeper := rig.newKeeper()
	if err := keeper.CancelOrphans(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rig.store.EndOpenHostCalls(ctx, "restart", inboxNow()); err != nil {
		t.Fatal(err)
	}
	if len(unsettledIDs(t, rig.store)) != 2 {
		t.Fatal("restart lost an outstanding item")
	}
	reportFrom(t, keeper, reportOf(&fleetv1.Result{Id: follow, Ok: true}))
	select {
	case call := <-rig.owned:
		t.Fatalf("the gate follow claimed the launch: %+v", call)
	default:
	}
	if call, open, err := rig.store.OpenHostCall(ctx, epic); err != nil || !open || call.Seq != seq {
		t.Fatalf("launch no longer pending: %+v, %t, %v", call, open, err)
	}
	reportFrom(t, keeper, reportOf(&fleetv1.Result{Id: launch, Ok: true}))
	select {
	case call := <-rig.owned:
		if call.owner.Epic != epic || call.owner.Seq != seq || call.result.GetId() != launch {
			t.Fatalf("wrong launch result: %+v", call)
		}
	default:
		t.Fatal("the launch lost its owner")
	}
}

package fleetctl_test

import (
	"io"
	"slices"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// writtenHost is the host the Written tests queue their follows, launches and writes on.
const writtenHost = "w"

// writtenFollow queues a follow of the holder named by follow on writtenHost, and returns the id the Keeper answers with.
func writtenFollow(t *testing.T, keeper *fleetctl.Keeper, follow *fleetv1.Follow) string {
	t.Helper()
	id, err := keeper.Follow(t.Context(), writtenHost, &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: follow}})
	if err != nil {
		t.Fatalf("Follow %v: %v", follow, err)
	}
	return id
}

// writtenSettle settles the item id of writtenHost with a Result that is ok or a failure.
func writtenSettle(t *testing.T, keeper *fleetctl.Keeper, id string, ok bool) {
	t.Helper()
	req := resultReport(id)
	req.GetResult().Ok = ok
	if !ok {
		req.GetResult().ResultCode = fleetv1.ResultCode_RESULT_CODE_INTERNAL
	}
	if _, err := keeper.Report(t.Context(), writtenHost, req); err != nil {
		t.Fatalf("settle %s on %s: %v", id, writtenHost, err)
	}
}

// writtenQueue queues work of kind for follow on host straight into the store, and returns its id.
func writtenQueue(
	t *testing.T, st *store.Store, host string, kind fleetv1.WorkKind, follow string, work *fleetv1.Work,
) string {
	t.Helper()
	body, err := proto.Marshal(work)
	if err != nil {
		t.Fatalf("marshal %s work: %v", kind, err)
	}
	id, err := st.QueueFollowWork(t.Context(), host, kind, follow, body, inboxNow())
	if err != nil {
		t.Fatalf("QueueFollowWork %s of %s: %v", kind, follow, err)
	}
	return strconv.FormatInt(id, 10)
}

// writtenWrite queues a write of writeID to the holder of follow on writtenHost, and returns its inbox id.
func writtenWrite(t *testing.T, st *store.Store, follow, writeID string) string {
	t.Helper()
	work := &fleetv1.Work{Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
		Follow: follow, WriteId: writeID, Data: []byte(writeID),
	}}}
	return writtenQueue(t, st, writtenHost, fleetv1.WorkKind_WORK_KIND_WRITE, follow, work)
}

// writtenLaunch queues a launch of session on writtenHost and settles it ok or as a failure.
func writtenLaunch(t *testing.T, st *store.Store, keeper *fleetctl.Keeper, session string, ok bool) {
	t.Helper()
	work := &fleetv1.Work{Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: session, Native: &fleetv1.LaunchSpec{Harness: "codex"},
	}}}
	writtenSettle(t, keeper, queueRaw(t, st, writtenHost, fleetv1.WorkKind_WORK_KIND_LAUNCH, work), ok)
}

// writtenOf returns the write ids that Written gives for the follow named follow, and fails the test when it errors.
func writtenOf(t *testing.T, keeper *fleetctl.Keeper, follow string) []string {
	t.Helper()
	got, err := keeper.Written(t.Context(), writtenHost, follow)
	if err != nil {
		t.Fatalf("Written(%s): %v", follow, err)
	}
	return got
}

// TestWrittenListsTheHoldersAppliedWritesOfItsLaunchOnward pins which writes Written lists for a session with a failed
// launch, then an ok launch. Follows before the ok launch, other sessions' follows, failed and unsettled writes, and
// follows after the requested one are left out. Each id is listed once, in the order its first write was queued, and a
// write queued after the requested follow still counts when its follow is in the holder's range.
func TestWrittenListsTheHoldersAppliedWritesOfItsLaunchOnward(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	const dir = "/holders/d"
	s1 := &fleetv1.Follow{Session: "s1", HolderDir: dir}

	f0 := writtenFollow(t, keeper, s1)
	writtenSettle(t, keeper, f0, true)
	wOld := writtenWrite(t, st, f0, "old")
	writtenSettle(t, keeper, wOld, true)

	writtenLaunch(t, st, keeper, "s1", false)
	writtenLaunch(t, st, keeper, "s1", true)

	fo := writtenFollow(t, keeper, &fleetv1.Follow{Session: "s2"})
	wOther := writtenWrite(t, st, fo, "other")
	writtenSettle(t, keeper, wOther, true)

	f1 := writtenFollow(t, keeper, s1)
	wA := writtenWrite(t, st, f1, "a")
	writtenSettle(t, keeper, wA, true)
	wFail := writtenWrite(t, st, f1, "fail")
	writtenSettle(t, keeper, wFail, false)
	wADup := writtenWrite(t, st, f1, "a")
	writtenSettle(t, keeper, wADup, true)
	writtenWrite(t, st, f1, "pending")
	stop := writtenQueue(t, st, writtenHost, fleetv1.WorkKind_WORK_KIND_STOP, f1,
		&fleetv1.Work{Kind: &fleetv1.Work_Stop{Stop: &fleetv1.Stop{Session: "s1"}}})
	writtenSettle(t, keeper, stop, true)
	wB := writtenWrite(t, st, f1, "b")
	writtenSettle(t, keeper, wB, true)
	writtenSettle(t, keeper, f1, true)

	f2 := writtenFollow(t, keeper, s1)
	if f2 == f1 {
		t.Fatalf("the settled follow %s was reused for the same holder", f1)
	}
	wD := writtenWrite(t, st, f2, "d")
	writtenSettle(t, keeper, wD, true)
	wC := writtenWrite(t, st, f1, "c")
	writtenSettle(t, keeper, wC, true)

	if got, want := writtenOf(t, keeper, f2), []string{"a", "b", "d", "c"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) = %v, want %v", f2, got, want)
	}
	if got, want := writtenOf(t, keeper, f1), []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) = %v, want %v", f1, got, want)
	}
	if got, want := writtenOf(t, keeper, f0), []string{"old"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) before the ok launch = %v, want %v", f0, got, want)
	}
	if _, err := keeper.Written(t.Context(), "elsewhere", f2); err == nil {
		t.Errorf("Written on a host that holds no follow %s = nil error, want one", f2)
	}
}

// TestWrittenWithoutASuccessfulLaunchListsEveryEarlierFollowOfTheHolder pins the no-launch case: a session whose only
// launch failed, and a holder that names only a holder directory. Every earlier follow of the holder counts, since no
// launch starts a new process.
func TestWrittenWithoutASuccessfulLaunchListsEveryEarlierFollowOfTheHolder(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)

	writtenLaunch(t, st, keeper, "s3", false)
	first := writtenFollow(t, keeper, &fleetv1.Follow{Session: "s3"})
	writtenSettle(t, keeper, first, true)
	x := writtenWrite(t, st, first, "x")
	writtenSettle(t, keeper, x, true)
	second := writtenFollow(t, keeper, &fleetv1.Follow{Session: "s3"})
	y := writtenWrite(t, st, second, "y")
	writtenSettle(t, keeper, y, true)
	if got, want := writtenOf(t, keeper, second), []string{"x", "y"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) of a session with a failed launch = %v, want %v", second, got, want)
	}

	g1 := writtenFollow(t, keeper, &fleetv1.Follow{HolderDir: "/holders/g"})
	writtenSettle(t, keeper, g1, true)
	wg1 := writtenWrite(t, st, g1, "g1")
	writtenSettle(t, keeper, wg1, true)
	g2 := writtenFollow(t, keeper, &fleetv1.Follow{HolderDir: "/holders/g"})
	wg2 := writtenWrite(t, st, g2, "g2")
	writtenSettle(t, keeper, wg2, true)
	if got, want := writtenOf(t, keeper, g2), []string{"g1", "g2"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) of a holder directory = %v, want %v", g2, got, want)
	}
}

// TestWrittenPastManyOtherLaunches pins the search for the launch before a follow across a long run of other sessions'
// launches, and an unsettled launch of the holder: the holder's successful launch is still the boundary, and its write is
// listed once.
func TestWrittenPastManyOtherLaunches(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	writtenLaunch(t, st, keeper, "s1", true)
	for range 300 {
		writtenLaunch(t, st, keeper, "other", true)
	}
	queueRaw(t, st, writtenHost, fleetv1.WorkKind_WORK_KIND_LAUNCH, &fleetv1.Work{Kind: &fleetv1.Work_Launch{
		Launch: &fleetv1.Launch{Session: "s1", Native: &fleetv1.LaunchSpec{Harness: "codex"}},
	}})

	follow := writtenFollow(t, keeper, &fleetv1.Follow{Session: "s1"})
	a := writtenWrite(t, st, follow, "a")
	writtenSettle(t, keeper, a, true)
	if got, want := writtenOf(t, keeper, follow), []string{"a"}; !slices.Equal(got, want) {
		t.Errorf("Written(%s) past 300 other launches = %v, want %v", follow, got, want)
	}
}

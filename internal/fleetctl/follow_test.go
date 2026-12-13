package fleetctl_test

import (
	"errors"
	"io"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// followHost is the host the follow tests run their follows on.
const followHost = "b"

// followWork returns the follow Work of the session named session.
func followWork(session string) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{Session: session}}}
}

// followSession is the session the tests follow.
const followSession = "s1"

// followItem queues the follow of followSession on followHost and returns the id the Keeper answers with. It fails the test when
// the follow is refused.
func followItem(t *testing.T, keeper *fleetctl.Keeper) string {
	t.Helper()
	id, err := keeper.Follow(t.Context(), followHost, followWork(followSession))
	if err != nil {
		t.Fatalf("Follow %s: %v", followSession, err)
	}
	return id
}

// A delayed follow result may leave a prior process's follow unsettled when
// the replacement starts. A rejected launch never replaces a process.
func TestFollowReusesOnlyTheCurrentHolder(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	first := followItem(t, keeper)
	launch := func(host, id string, ok bool) {
		t.Helper()
		work := &fleetv1.Work{Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
			Session: id, Native: &fleetv1.LaunchSpec{Harness: "codex"},
		}}}
		result := resultReport(queueRaw(t, st, host, fleetv1.WorkKind_WORK_KIND_LAUNCH, work))
		if !ok {
			result.GetResult().Ok = false
			result.GetResult().ResultCode = fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE
		}
		if _, err := keeper.Report(t.Context(), host, result); err != nil {
			t.Fatal(err)
		}
	}
	launch("c", followSession, true)
	launch(followHost, "another", true)
	launch(followHost, followSession, false)
	if got := followItem(t, keeper); got != first {
		t.Fatalf("unrelated or refused launch replaced follow %s with %s", first, got)
	}
	launch(followHost, followSession, true)
	second := followItem(t, keeper)
	if second == first {
		t.Fatalf("replacement reused old follow %s", first)
	}
	if got := followItem(t, keeper); got != second {
		t.Fatalf("follow changed within the replacement: %s to %s", second, got)
	}
}

// followPush reports one push of the stdout of follow, from offset, with data, as followHost sends it, and returns the answer. It
// fails the test when the report is refused.
func followPush(
	t *testing.T, keeper *fleetctl.Keeper, follow string, offset int64, data string,
) *fleetv1.ReportResponse {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Output{Output: &fleetv1.Output{
		Follow: follow, Offset: offset, Data: []byte(data),
	}}}
	resp, err := keeper.Report(t.Context(), followHost, req)
	if err != nil {
		t.Fatalf("Report output of follow %s at %d: %v", follow, offset, err)
	}
	return resp
}

// unsettledOfKind returns the unsettled items of host of kind, in id order, as the store reads them.
func unsettledOfKind(t *testing.T, st *store.Store, host string, kind fleetv1.WorkKind) []store.InboxItem {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), host)
	if err != nil {
		t.Fatalf("UnsettledWork %s: %v", host, err)
	}
	var found []store.InboxItem
	for _, item := range items {
		if item.Kind == kind {
			found = append(found, item)
		}
	}
	return found
}

// cursorOf decodes the Cursor that item stores.
func cursorOf(t *testing.T, item store.InboxItem) *fleetv1.Cursor {
	t.Helper()
	work := &fleetv1.Work{}
	if err := proto.Unmarshal(item.Work, work); err != nil {
		t.Fatalf("decode cursor item %d: %v", item.ID, err)
	}
	return work.GetCursor()
}

// TestSessionOutputPushedKeeperOrder checks that the pushes of a follow with a feed reach the feed once each and in offset order.
// A push that lies wholly below the next offset is dropped, one that overlaps it gives only its bytes above it, and a push above
// the next offset takes nothing and is answered with that offset as its need, so the node pushes from there again.
func TestSessionOutputPushedKeeperOrder(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)
	feed := keeper.Feed(followHost, follow, 0)

	pushes := []struct {
		offset int64
		data   string
		need   int64
	}{
		{offset: 0, data: "abcd"},
		{offset: 2, data: "cd"},
		{offset: 2, data: "cdef"},
		{offset: 8, data: "ijkl", need: 6},
		{offset: 6, data: "ghijkl"},
	}
	for _, push := range pushes {
		resp := followPush(t, keeper, follow, push.offset, push.data)
		if resp.GetNeed() != push.need || resp.GetHold() {
			t.Fatalf("push of %q at %d answered need %d hold %v, want need %d hold false",
				push.data, push.offset, resp.GetNeed(), resp.GetHold(), push.need)
		}
	}

	if _, err := keeper.Report(t.Context(), followHost, resultReport(follow)); err != nil {
		t.Fatalf("Report result of follow %s: %v", follow, err)
	}
	got, err := io.ReadAll(feed)
	if err != nil {
		t.Fatalf("read the feed: %v", err)
	}
	if want := "abcdefghijkl"; string(got) != want {
		t.Fatalf("the feed read %q, want %q: each byte once, in offset order", got, want)
	}
}

// TestSessionOutputPushedKeeperHold checks that a push of a follow with no feed registered is answered hold, and that closing the
// feed of a follow holds its pushes from then on, as a follow with no reader does.
func TestSessionOutputPushedKeeperHold(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	follow := followItem(t, keeper)

	if resp := followPush(t, keeper, follow, 0, "abc"); !resp.GetHold() {
		t.Fatalf("push with no feed answered hold %v, want hold true", resp.GetHold())
	}

	feed := keeper.Feed(followHost, follow, 0)
	if resp := followPush(t, keeper, follow, 0, "abc"); resp.GetHold() {
		t.Fatalf("push with a feed answered hold true, want the feed to take it")
	}

	if err := feed.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if resp := followPush(t, keeper, follow, 3, "def"); !resp.GetHold() {
		t.Fatalf("push after the feed closed answered hold %v, want hold true", resp.GetHold())
	}
	if n, err := feed.Read(make([]byte, 8)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read of a closed feed = %d, %v, want 0 and io.EOF", n, err)
	}
}

// TestSessionOutputPushedKeeperCursorReplaced checks that a cursor put while no Take has sent the previous one replaces it, so
// the newest cursor is the one a Take sends, and that a cursor put after a Take has sent its predecessor queues a new one.
func TestSessionOutputPushedKeeperCursorReplaced(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	follow := followItem(t, keeper)

	if err := keeper.Cursor(ctx, followHost, &fleetv1.Cursor{Follow: follow, Consumed: 5, ReplayFrom: 5}); err != nil {
		t.Fatalf("Cursor: %v", err)
	}
	if err := keeper.Cursor(
		ctx,
		followHost,
		&fleetv1.Cursor{Follow: follow, Consumed: 9, ReplayFrom: 9, Register: true},
	); err != nil {
		t.Fatalf("Cursor replacing: %v", err)
	}
	cursors := unsettledOfKind(t, st, followHost, fleetv1.WorkKind_WORK_KIND_CURSOR)
	if len(cursors) != 1 || cursorOf(t, cursors[0]).GetConsumed() != 9 {
		t.Fatalf("unsent cursors = %d, want one cursor with consumed 9", len(cursors))
	}

	sent := takeWorks(t, keeper, followHost, 2)
	if sent[0].GetFollow() == nil {
		t.Fatalf("the first Work a Take sent is %v, want the follow", sent[0])
	}
	if !sent[1].GetCursor().GetRegister() {
		t.Fatal("the registration marker was lost when replacing an unsent cursor")
	}
	if got := sent[1].GetCursor().GetConsumed(); got != 9 {
		t.Fatalf("the cursor a Take sent consumed %d, want 9", got)
	}

	if err := keeper.Cursor(
		ctx,
		followHost,
		&fleetv1.Cursor{Follow: follow, Consumed: 12, ReplayFrom: 12},
	); err != nil {
		t.Fatalf("Cursor after a Take: %v", err)
	}
	cursors = unsettledOfKind(t, st, followHost, fleetv1.WorkKind_WORK_KIND_CURSOR)
	if len(cursors) != 2 || cursors[0].Taken.IsZero() || !cursors[1].Taken.IsZero() ||
		cursorOf(t, cursors[1]).GetConsumed() != 12 {
		t.Fatalf("cursors after a Take = %d, want the sent cursor kept and a new one with consumed 12", len(cursors))
	}
}

// TestSessionOutputPushedKeeperNotCancelledAtStart checks that CancelOrphans leaves a follow, its write and its cursor unsettled,
// since the session's row owns them, while it still cancels an unowned item of another kind.
func TestSessionOutputPushedKeeperNotCancelledAtStart(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	follow := followItem(t, keeper)
	if err := keeper.Cursor(ctx, followHost, &fleetv1.Cursor{Follow: follow, Consumed: 4, ReplayFrom: 0}); err != nil {
		t.Fatalf("Cursor: %v", err)
	}
	write, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_Write{Write: &fleetv1.Write{
		Follow: follow, WriteId: "1", Data: []byte("y\n"),
	}}})
	if err != nil {
		t.Fatalf("marshal write: %v", err)
	}
	if _, err = st.QueueWork(
		ctx, followHost, fleetv1.WorkKind_WORK_KIND_WRITE, store.WorkOwner{}, write, inboxNow(),
	); err != nil {
		t.Fatalf("QueueWork write: %v", err)
	}
	folder, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{}}})
	if err != nil {
		t.Fatalf("marshal check folder: %v", err)
	}
	if _, err = st.QueueWork(
		ctx, followHost, fleetv1.WorkKind_WORK_KIND_CHECK_FOLDER, store.WorkOwner{}, folder, inboxNow(),
	); err != nil {
		t.Fatalf("QueueWork check folder: %v", err)
	}

	if err = keeper.CancelOrphans(ctx); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	items, err := st.UnsettledWork(ctx, followHost)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	kinds := make([]fleetv1.WorkKind, 0, len(items))
	for _, item := range items {
		kinds = append(kinds, item.Kind)
	}
	want := []fleetv1.WorkKind{
		fleetv1.WorkKind_WORK_KIND_FOLLOW, fleetv1.WorkKind_WORK_KIND_CURSOR, fleetv1.WorkKind_WORK_KIND_WRITE,
	}
	if !slices.Equal(kinds, want) {
		t.Fatalf(
			"unsettled kinds after CancelOrphans = %v, want %v: the check folder cancelled, the rest left",
			kinds,
			want,
		)
	}
}

// TestSessionOutputPushedKeeperSettles checks that the follow's Result settles its feed: Done closes, Result returns the Result, and
// the reader reads to io.EOF. It also checks that a settled follow is no longer returned for its session, and that a feed of a
// settled follow is done at once.
func TestSessionOutputPushedKeeperSettles(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	follow := followItem(t, keeper)
	if again := followItem(t, keeper); again != follow {
		t.Fatalf("Follow of a session with an unsettled follow = %s, want its follow %s", again, follow)
	}
	byDir, err := keeper.Follow(ctx, followHost, &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{
		HolderDir: "/gate", Gate: true,
	}}})
	if err != nil {
		t.Fatalf("Follow of a holder_dir: %v", err)
	}
	if byDir == follow {
		t.Fatalf("Follow of a holder_dir = %s, the session's follow", byDir)
	}

	feed := keeper.Feed(followHost, follow, 0)
	followPush(t, keeper, follow, 0, "abc")
	select {
	case <-feed.Done():
		t.Fatal("Done closed before the follow settled")
	default:
	}

	result := &fleetv1.Result{Id: follow, Ok: true, Detail: "exited"}
	if _, err = keeper.Report(
		ctx,
		followHost,
		&fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}},
	); err != nil {
		t.Fatalf("Report result of follow %s: %v", follow, err)
	}
	select {
	case <-feed.Done():
	default:
		t.Fatal("Done did not close when the follow settled")
	}
	if got := feed.Result(); !proto.Equal(got, result) {
		t.Fatalf("Result = %v, want %v", got, result)
	}
	if got, err := io.ReadAll(feed); err != nil || string(got) != "abc" {
		t.Fatalf("read of the settled feed = %q, %v, want %q and no error", got, err, "abc")
	}

	if resp := followPush(t, keeper, follow, 3, "def"); !resp.GetHold() {
		t.Fatalf("push of a settled follow answered hold %v, want hold true", resp.GetHold())
	}
	if renewed := followItem(t, keeper); renewed == follow {
		t.Fatalf("Follow after the session's follow settled returned %s again, want a new follow", renewed)
	}

	late := keeper.Feed(followHost, follow, 0)
	select {
	case <-late.Done():
	default:
		t.Fatal("Feed of a settled follow is not done")
	}
	if got := late.Result().GetOk(); !got {
		t.Fatalf("Result of a feed of a settled follow has ok %v, want the settled Result", got)
	}

	missing := keeper.Feed(followHost, "999", 0)
	if code := missing.Result().GetResultCode(); code != fleetv1.ResultCode_RESULT_CODE_NOT_FOUND {
		t.Fatalf("Result of a feed of a follow host does not hold has code %s, want NOT_FOUND", code)
	}
}

// followAt returns the follow Work of followSession at replay_from from.
func followAt(from int64) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{Session: followSession, ReplayFrom: from}}}
}

// sentFollowFrom returns the replay_from of the follow that a fresh Take of followHost sends, as a node that restarts takes its
// inbox again. The Take reads the n unsettled items it sends, and fails the test when none of them is the follow.
func sentFollowFrom(t *testing.T, keeper *fleetctl.Keeper, n int) int64 {
	t.Helper()
	for _, work := range takeWorks(t, keeper, followHost, n) {
		if follow := work.GetFollow(); follow != nil {
			return follow.GetReplayFrom()
		}
	}
	t.Fatalf("a Take of %s sent no follow", followHost)
	return 0
}

// TestSessionOutputPushedKeeperFollowTracksCursor checks that the follow a Take sends again, after the node that took it
// restarts, starts where the controller stands rather than where the follow was first queued: a cursor raises the follow's
// replay_from to its own, and a Follow that finds the unsettled follow of its session raises it to the offset it asks for. Neither
// lowers it, since the holder may have trimmed its spool below the higher offset.
func TestSessionOutputPushedKeeperFollowTracksCursor(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	follow, err := keeper.Follow(ctx, followHost, followAt(0))
	if err != nil {
		t.Fatalf("Follow at 0: %v", err)
	}
	if got := sentFollowFrom(t, keeper, 1); got != 0 {
		t.Fatalf("first Take sent the follow at %d, want 0", got)
	}

	if err = keeper.Cursor(ctx, followHost, &fleetv1.Cursor{Follow: follow, Consumed: 64, ReplayFrom: 40}); err != nil {
		t.Fatalf("Cursor: %v", err)
	}
	if got := sentFollowFrom(t, keeper, 2); got != 40 {
		t.Fatalf("Take after a cursor at 40 sent the follow at %d, want 40", got)
	}

	for _, ask := range []struct {
		from, want int64
	}{{from: 70, want: 70}, {from: 5, want: 70}} {
		again, followErr := keeper.Follow(ctx, followHost, followAt(ask.from))
		if followErr != nil {
			t.Fatalf("Follow at %d: %v", ask.from, followErr)
		}
		if again != follow {
			t.Fatalf("Follow at %d queued %s, want the unsettled follow %s", ask.from, again, follow)
		}
		if got := sentFollowFrom(t, keeper, 2); got != ask.want {
			t.Fatalf("Take after a Follow at %d sent the follow at %d, want %d", ask.from, got, ask.want)
		}
	}
}

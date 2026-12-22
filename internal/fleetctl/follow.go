package fleetctl

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// Compile-time checks that a followFeed reports the attach wait and the stall of its follow.
var (
	_ fleethost.AttachWaitFeed = (*followFeed)(nil)
	_ fleethost.StallFeed      = (*followFeed)(nil)
)

// feedKey names the feed of one follow: the host the follow runs on, and the follow's id, in decimal.
type feedKey struct {
	host   string
	follow string
}

// followFeed is the FollowFeed that Keeper.Feed registers for one follow. The pushes of the follow's stdout that Report takes
// are kept in pending, from which Read gives them once each, in offset order. next is the stdout offset of the next byte the feed
// takes, which starts at the offset Feed named. result is the Result that settled the follow, nil until it settles, and closed is
// set once Close has ended the registration. Its fields are guarded by mu, and it never takes Keeper.mu or Keeper.feedsMu while
// it holds mu.
type followFeed struct {
	keeper  *Keeper
	key     feedKey
	mu      sync.Mutex
	cond    *sync.Cond
	next    int64
	pending []byte
	result  *fleetv1.Result
	closed  bool
	done    chan struct{}
}

// newFollowFeed returns a feed of key, of the follow of the keeper k, that takes the stdout from the offset from.
func newFollowFeed(k *Keeper, key feedKey, from int64) *followFeed {
	feed := &followFeed{keeper: k, key: key, next: from, done: make(chan struct{})}
	feed.cond = sync.NewCond(&feed.mu)
	return feed
}

// followWait is what the node of one follow reported: the attach wait as it stands, and changed, which closes at the next change in
// it; and the stall of the follow's gate as it stands, and stallChanged, which closes at the next change in that. The Keeper keeps
// one for each follow that reported a wait or a stall, whether or not a feed is registered for the follow, and drops it once the
// follow settles.
type followWait struct {
	wait         hostexec.AttachWait
	changed      chan struct{}
	stall        hostexec.Stall
	stallChanged chan struct{}
}

// Read gives the pushed bytes not yet read, in offset order, and blocks while there are none and the follow has not settled.
// It returns io.EOF once the feed is closed, or once the follow has settled and every byte it took has been read.
func (f *followFeed) Read(buf []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for !f.closed && len(f.pending) == 0 && f.result == nil {
		f.cond.Wait()
	}
	if f.closed || len(f.pending) == 0 {
		return 0, io.EOF
	}
	n := copy(buf, f.pending)
	f.pending = f.pending[n:]
	return n, nil
}

// Done returns a channel that closes once the follow's Result settles it.
func (f *followFeed) Done() <-chan struct{} {
	return f.done
}

// AttachWait returns the attach wait that the follow's node reported, as hostexec.AttachWaiter describes it, and a channel that
// closes at the next change in it. A follow with no report reads as attached. A settled follow waits for nothing, so its channel is
// nil. The caller holds no lock, and the feed takes Keeper.feedsMu, never the other way round.
func (f *followFeed) AttachWait() (hostexec.AttachWait, <-chan struct{}) {
	f.keeper.feedsMu.Lock()
	defer f.keeper.feedsMu.Unlock()
	select {
	case <-f.done:
		return hostexec.AttachWait{}, nil
	default:
	}
	reported := f.keeper.waitLocked(f.key)
	return reported.wait, reported.changed
}

// Stall returns the stall of the follow's gate that the node reported, as hostexec.StallWatcher describes it, and a channel that
// closes at the next change in it. A follow with no report reads as no stall. A settled follow waits for nothing, so its channel is
// nil. The caller holds no lock, and the feed takes Keeper.feedsMu, never the other way round.
func (f *followFeed) Stall() (hostexec.Stall, <-chan struct{}) {
	f.keeper.feedsMu.Lock()
	defer f.keeper.feedsMu.Unlock()
	select {
	case <-f.done:
		return hostexec.Stall{}, nil
	default:
	}
	reported := f.keeper.waitLocked(f.key)
	return reported.stall, reported.stallChanged
}

// Result returns the Result that settled the follow, which is nil until Done closes.
func (f *followFeed) Result() *fleetv1.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result
}

// Close ends the registration: the feed is taken out of its Keeper, so the pushes of its follow are held from then on, and Read
// gives io.EOF. Close may be called more than once.
func (f *followFeed) Close() error {
	f.keeper.unregisterFeed(f)
	f.shut()
	return nil
}

// accept takes the push of data at offset, which holds the follow's stdout from that offset on, and returns its need: the offset
// the push must start from when it arrived above the next offset, which takes nothing, and 0 when the push was taken. Bytes below
// the next offset were taken already, and are dropped. The caller holds Keeper.feedsMu while it takes a push, so the feed is
// still registered, which means it is open and unsettled.
func (f *followFeed) accept(offset int64, data []byte) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if offset > f.next {
		return f.next
	}
	end := offset + int64(len(data))
	if end <= f.next {
		return 0
	}
	fresh := data[f.next-offset:]
	f.pending = append(f.pending, fresh...)
	f.next = end
	f.cond.Broadcast()
	return 0
}

// finish settles the feed with result, the Result that settles its follow: Done closes, and Read gives what is pending and then
// io.EOF. It is called once, for a feed that no Result has settled yet.
func (f *followFeed) finish(result *fleetv1.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result = result
	close(f.done)
	f.cond.Broadcast()
}

// shut marks the feed closed and drops what is pending, so Read gives io.EOF and wakes any Read that waits.
func (f *followFeed) shut() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	f.pending = nil
	f.cond.Broadcast()
}

// Follow stores work, a follow Work, as a host-work item of host's inbox, and returns the id of the item. The item has no owner,
// even when ctx carries one: it lasts as long as its session or gate, not the drive that launched it, so an owned follow would keep
// the call of a drive that a restart cut short under way until the session ended. The item is sent by each Take of host until a
// Result settles it, which only its Result or a cancel does, so it is not cancelled at start. When host's inbox already holds an unsettled follow of the same session, or of the same holder_dir, that
// follow's id is returned, and nothing is queued: its replay_from is raised to work's when work's is higher, so a Take that sends
// it again attaches the holder where the caller needs, not at an offset the holder may have trimmed since. Follow queues whether or not host holds an open Take, and it does not wait for the
// host.
func (k *Keeper) Follow(ctx context.Context, host string, work *fleetv1.Work) (string, error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return "", fmt.Errorf("follow on %s: %w", host, err)
	}
	if kind != fleetv1.WorkKind_WORK_KIND_FOLLOW {
		return "", fmt.Errorf("follow on %s: %s is not a follow", host, kindName(kind))
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return "", fmt.Errorf("list work of %s: %w", host, err)
	}
	for _, item := range slices.Backward(items) {
		if item.Kind != kind {
			continue
		}
		held, workErr := workOf(item)
		if workErr != nil {
			return "", workErr
		}
		if sameHolder(held.GetFollow(), work.GetFollow()) {
			launch, launchErr := k.holderLaunch(ctx, host, work.GetFollow(), math.MaxInt64)
			if launchErr != nil {
				return "", launchErr
			}
			if item.ID < launch {
				break // All earlier follows belong to a different process too.
			}
			id := strconv.FormatInt(item.ID, 10)
			if err = k.cfg.Store.RaiseFollowReplayFrom(ctx, host, id, work.GetFollow().GetReplayFrom()); err != nil {
				return "", fmt.Errorf("follow on %s: %w", host, err)
			}
			return id, nil
		}
	}
	id, err := k.cfg.Store.QueueWork(ctx, host, kind, store.WorkOwner{}, body, k.cfg.Now())
	if err != nil {
		return "", fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	k.callQueued(host, id)
	k.signalTakeLocked(host)
	return strconv.FormatInt(id, 10), nil
}

// followKind reports whether kind is the kind of an item that a follow owns: the follow itself, its writes and its cursors. A stop
// is listed too, so that a controller that starts leaves an unsettled stop for the host to carry out when it next takes its inbox,
// as it leaves a write (see StoreFollowWork).
func followKind(kind fleetv1.WorkKind) bool {
	switch kind {
	case fleetv1.WorkKind_WORK_KIND_FOLLOW, fleetv1.WorkKind_WORK_KIND_WRITE, fleetv1.WorkKind_WORK_KIND_CURSOR,
		fleetv1.WorkKind_WORK_KIND_STOP:
		return true
	default:
		return false
	}
}

// sameHolder reports whether the follows a and b name the same holder: the same session, or the same holder directory, when
// either one names it.
func sameHolder(a, b *fleetv1.Follow) bool {
	if a.GetSession() != "" && a.GetSession() == b.GetSession() {
		return true
	}
	return a.GetHolderDir() != "" && a.GetHolderDir() == b.GetHolderDir()
}

// Feed registers the reader of the pushes of the follow named follow on host, from the stdout offset from, and returns the
// FollowFeed that gives each push's bytes once each, in offset order. A feed that is already registered for the follow is ended,
// and the new one takes its place. When the follow has settled already, the feed is done at once with the Result that settled it,
// and it is not registered. When the store cannot say whether the follow has settled, or holds no such follow, the feed is done
// with a failed Result, since no pushes can come for it.
func (k *Keeper) Feed(host, follow string, from int64) fleethost.FollowFeed {
	key := feedKey{host: host, follow: follow}
	feed := newFollowFeed(k, key, from)
	k.mu.Lock()
	defer k.mu.Unlock()
	result, settled, err := k.followResultLocked(host, follow)
	if err != nil {
		k.cfg.Logger.ErrorContext(context.Background(), "fleetctl: read a follow", "host", host, "follow", follow,
			"error", err)
		result, settled = followFailure(follow, fleetv1.ResultCode_RESULT_CODE_INTERNAL, err.Error()), true
	}
	// The registry changes in one section, so a push sees the feed it replaces before the change, or the new feed after it.
	k.feedsMu.Lock()
	defer k.feedsMu.Unlock()
	if prev := k.feeds[key]; prev != nil {
		delete(k.feeds, key)
		prev.shut()
	}
	if settled {
		k.dropWaitLocked(key)
		feed.finish(result)
		return feed
	}
	k.feeds[key] = feed
	return feed
}

// followResultLocked reports whether the follow named follow on host has settled, and if it has, returns the Result that settled
// it. A follow host does not hold has settled with a failed Result, since none of its pushes can come. It returns the error that
// reading the follow failed with. The caller holds k.mu.
func (k *Keeper) followResultLocked(host, follow string) (*fleetv1.Result, bool, error) {
	id, ok := workID(follow)
	if !ok {
		return followFailure(follow, fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, unknownFollowDetail(follow)), true, nil
	}
	item, found, err := k.cfg.Store.WorkItem(context.Background(), host, id)
	if err != nil {
		return nil, false, fmt.Errorf("read follow %s of %s: %w", follow, host, err)
	}
	if !found {
		return followFailure(follow, fleetv1.ResultCode_RESULT_CODE_NOT_FOUND, unknownFollowDetail(follow)), true, nil
	}
	if item.Settled.IsZero() {
		return nil, false, nil
	}
	result := &fleetv1.Result{}
	if err = proto.Unmarshal(item.Result, result); err != nil {
		return nil, false, fmt.Errorf("decode the result of follow %s of %s: %w", follow, host, err)
	}
	return result, true, nil
}

// unknownFollowDetail is the detail of the failed Result of a follow that host does not hold.
func unknownFollowDetail(follow string) string {
	return fmt.Sprintf("fleetctl: no follow %s on this host", follow)
}

// followFailure returns the failed Result of the follow named follow, with code and detail.
func followFailure(follow string, code fleetv1.ResultCode, detail string) *fleetv1.Result {
	return &fleetv1.Result{Id: follow, Detail: detail, ResultCode: code}
}

// push answers one push of the stdout of a follow of host. An Output that carries an attach wait or a stall is a report: it is
// recorded for the follow whether or not a feed is registered, and it is answered with nothing, since a report neither holds nor
// restarts the follow. Any other Output is a push of bytes. A push whose follow has a feed registered is taken by the feed, and the
// answer is the need of a push at a gap, or none. A push with no feed registered is held, so the node pushes nothing more for the
// follow until its next cursor. The feed is taken under feedsMu, which the registry's changes hold too, so a feed that is registered
// has not been closed or settled. push takes no other lock, so no frame waits on a store write.
func (k *Keeper) push(host string, out *fleetv1.Output) *fleetv1.ReportResponse {
	k.feedsMu.Lock()
	defer k.feedsMu.Unlock()
	key := feedKey{host: host, follow: out.GetFollow()}
	if report := out.GetAttachWait(); report != nil {
		k.recordWaitLocked(key, report)
		return &fleetv1.ReportResponse{}
	}
	if report := out.GetStall(); report != nil {
		k.recordStallLocked(key, report)
		return &fleetv1.ReportResponse{}
	}
	feed := k.feeds[key]
	if feed == nil {
		return &fleetv1.ReportResponse{Hold: true}
	}
	return &fleetv1.ReportResponse{Need: feed.accept(out.GetOffset(), out.GetData())}
}

// waitLocked returns the record of the follow key, which is made, with no wait and no stall, when the follow has none yet. The
// caller holds k.feedsMu.
func (k *Keeper) waitLocked(key feedKey) *followWait {
	w := k.waits[key]
	if w == nil {
		w = &followWait{changed: make(chan struct{}), stallChanged: make(chan struct{})}
		k.waits[key] = w
	}
	return w
}

// recordWaitLocked stores the attach wait that report gives the follow key: a wait since the report's start, or attached once the
// holder has been attached. Each reader of the wait wakes. The caller holds k.feedsMu.
func (k *Keeper) recordWaitLocked(key feedKey, report *fleetv1.AttachWait) {
	entry := k.waitLocked(key)
	if report.GetAttached() {
		entry.wait = hostexec.AttachWait{}
	} else {
		entry.wait = hostexec.AttachWait{Waiting: true, Since: report.GetSince().AsTime()}
	}
	close(entry.changed)
	entry.changed = make(chan struct{})
}

// recordStallLocked stores the stall that report gives the follow key: whether the stall is ongoing, which Ended says otherwise,
// how long it has run, and the stall point its command is judged against. Each reader of the stall wakes. The caller holds
// k.feedsMu.
func (k *Keeper) recordStallLocked(key feedKey, report *fleetv1.StallReport) {
	entry := k.waitLocked(key)
	entry.stall = hostexec.Stall{
		Stalled:   !report.GetEnded(),
		Stall:     time.Duration(report.GetStallUsec()) * time.Microsecond,
		Point:     time.Duration(report.GetPointUsec()) * time.Microsecond,
		PointRuns: int(report.GetPointRuns()),
	}
	close(entry.stallChanged)
	entry.stallChanged = make(chan struct{})
}

// dropWaitLocked forgets the attach wait and the stall of the follow key, once the follow has settled, and wakes each reader of
// them. The caller holds k.feedsMu.
func (k *Keeper) dropWaitLocked(key feedKey) {
	entry := k.waits[key]
	if entry == nil {
		return
	}
	delete(k.waits, key)
	close(entry.changed)
	close(entry.stallChanged)
}

// finishFeedLocked settles the feed of the follow of item id on host with result, when a reader has registered one, and reports
// whether it did. The feed is then unregistered, so the pushes of its follow are held, and the follow's attach wait and stall are
// dropped, since a settled follow waits for nothing. The caller holds k.mu, and finishFeedLocked takes feedsMu after it.
func (k *Keeper) finishFeedLocked(host string, id int64, result *fleetv1.Result) bool {
	key := feedKey{host: host, follow: strconv.FormatInt(id, 10)}
	k.feedsMu.Lock()
	defer k.feedsMu.Unlock()
	k.dropWaitLocked(key)
	feed := k.feeds[key]
	if feed == nil {
		return false
	}
	delete(k.feeds, key)
	feed.finish(result)
	return true
}

// unregisterFeed takes feed out of the registry, unless a later Feed of its follow has replaced it. It takes feedsMu alone.
func (k *Keeper) unregisterFeed(feed *followFeed) {
	k.feedsMu.Lock()
	defer k.feedsMu.Unlock()
	if k.feeds[feed.key] == feed {
		delete(k.feeds, feed.key)
	}
}

// Cursor stores the cursor of the follow named follow on host: consumed is the stdout offset the controller has consumed, and
// replayFrom the offset that the follow's pushes start at from this cursor on. The cursor is one item of host's inbox, queued
// whether or not host holds an open Take. It replaces in place the cursor of the same follow that no Take has sent, so the newest
// cursor is the one a Take sends. The same write raises the follow's own item to replayFrom, so a Take that sends the follow
// again after its node restarts sends it at this cursor (see store.Store.PutCursor). The write is made under cursorMu, not mu,
// so it waits for no Take pass, claim or settle, and mu is taken only to signal host's Take. A claim reads each item inside its
// own write, so a cursor a claim takes is sent with the body that claim returns, and a cursor put after the claim is a new item,
// which the Take that this signals sends.
func (k *Keeper) Cursor(ctx context.Context, host string, cursor *fleetv1.Cursor) error {
	follow, replayFrom := cursor.GetFollow(), cursor.GetReplayFrom()
	body, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_Cursor{Cursor: cursor}})
	if err != nil {
		return fmt.Errorf("marshal the cursor of %s on %s: %w", follow, host, err)
	}
	k.cursorMu.Lock()
	err = k.cfg.Store.PutCursor(ctx, host, follow, body, replayFrom, k.cfg.Now())
	k.cursorMu.Unlock()
	if err != nil {
		return fmt.Errorf("cursor on %s: %w", host, err)
	}
	k.wakeHost(host)
	return nil
}

// Written returns the write ids that the holder of the session that the follow named follow on host belongs to has applied, as
// the controller holds them: each write Work of a follow of that session that the host answered ok, a duplicate answer included.
// Count earlier follows of this process, since requeueing a follow leaves its writes under the earlier id.
// A replacement process reuses the session id but has a new stream and its own handshake.
// Each id is listed once, in the order its first write was queued. A write that is unsettled, or that the host did not answer
// ok, is not listed, so the controller delivers it again.
func (k *Keeper) Written(ctx context.Context, host, follow string) ([]string, error) {
	id, ok := workID(follow)
	if !ok {
		return nil, fmt.Errorf("written on %s: follow %q is not an id", host, follow)
	}
	item, found, err := k.cfg.Store.WorkItem(ctx, host, id)
	if err != nil {
		return nil, fmt.Errorf("read follow %s of %s: %w", follow, host, err)
	}
	if !found {
		return nil, fmt.Errorf("written on %s: no follow %s", host, follow)
	}
	held, err := workOf(item)
	if err != nil {
		return nil, err
	}
	sessionFollows, err := k.followIDsOf(ctx, host, held.GetFollow(), id)
	if err != nil {
		return nil, err
	}
	return k.appliedWrites(ctx, host, sessionFollows)
}

// launchPage is how many settled launches holderLaunch reads from the store at a time, newest first. The search reads further
// pages until it finds its launch or the launches run out, so a page bounds one read, not the answer.
const launchPage = 64

// holderLaunch finds the successful launch of the session that held names, which precedes the item before, in inbox order.
// It reads the settled launches of host newest first, a page at a time below before, and stops at the first one that is ok
// for that session, so a host with many launches of other sessions is not read whole. A refusal (including HOLDER_LIVE) starts
// no new process. Directory-only follows are gate holders, not sessions, and have no session launch.
func (k *Keeper) holderLaunch(ctx context.Context, host string, held *fleetv1.Follow, before int64) (int64, error) {
	if held.GetSession() == "" {
		return 0, nil
	}
	next := before
	for {
		page, err := k.cfg.Store.SettledInboxOfKindBefore(
			ctx, host, fleetv1.WorkKind_WORK_KIND_LAUNCH, next, launchPage,
		)
		if err != nil {
			return 0, fmt.Errorf("list launches of %s: %w", host, err)
		}
		for _, item := range page {
			work, workErr := workOf(item)
			if workErr != nil {
				return 0, workErr
			}
			if work.GetLaunch().GetSession() != held.GetSession() {
				continue
			}
			result := &fleetv1.Result{}
			if err = proto.Unmarshal(item.Result, result); err != nil {
				return 0, fmt.Errorf("decode the result of launch %d of %s: %w", item.ID, host, err)
			}
			if result.GetOk() {
				return item.ID, nil
			}
		}
		if len(page) < launchPage {
			return 0, nil
		}
		next = page[len(page)-1].ID
	}
}

// followIDsOf returns the ids, in decimal, of this holder's follows through the requested follow. They are the follows from the
// holder's launch on, which holderLaunch finds, through id, so the read covers that range of the follow kind and no other.
func (k *Keeper) followIDsOf(
	ctx context.Context, host string, held *fleetv1.Follow, id int64,
) (map[string]bool, error) {
	launch, err := k.holderLaunch(ctx, host, held, id)
	if err != nil {
		return nil, err
	}
	follows, err := k.cfg.Store.InboxItemsOfKindBetween(ctx, host, fleetv1.WorkKind_WORK_KIND_FOLLOW, launch, id)
	if err != nil {
		return nil, fmt.Errorf("list follows of %s: %w", host, err)
	}
	ids := make(map[string]bool)
	for _, item := range follows {
		fw, workErr := workOf(item)
		if workErr != nil {
			return nil, workErr
		}
		if sameHolder(fw.GetFollow(), held) {
			ids[strconv.FormatInt(item.ID, 10)] = true
		}
	}
	return ids, nil
}

// appliedWrites returns the write ids of the settled writes of the follows named in follows that host answered ok, a duplicate
// included, each id once, in the order its first write was queued. It reads only the items that name one of those follows, of
// any kind, and keeps the writes among them.
func (k *Keeper) appliedWrites(ctx context.Context, host string, follows map[string]bool) ([]string, error) {
	items, err := k.cfg.Store.InboxItemsOfFollows(ctx, host, slices.Sorted(maps.Keys(follows)))
	if err != nil {
		return nil, fmt.Errorf("list writes of %s: %w", host, err)
	}
	var ids []string
	listed := make(map[string]bool)
	for _, item := range items {
		if item.Kind != fleetv1.WorkKind_WORK_KIND_WRITE || item.Settled.IsZero() {
			continue
		}
		result := &fleetv1.Result{}
		if err = proto.Unmarshal(item.Result, result); err != nil {
			return nil, fmt.Errorf("decode the result of write %d of %s: %w", item.ID, host, err)
		}
		if !result.GetOk() {
			continue
		}
		ww, workErr := workOf(item)
		if workErr != nil {
			return nil, workErr
		}
		if writeID := ww.GetWrite().GetWriteId(); !listed[writeID] {
			listed[writeID] = true
			ids = append(ids, writeID)
		}
	}
	return ids, nil
}

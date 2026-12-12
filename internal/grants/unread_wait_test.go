package grants

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
)

// unreadMemory is the memory the host of an unread rig has available while it reads: room for one run's peak of
// admitPeak, not two, so a second request waits for memory behind the first.
const unreadMemory = 400

// unreadRig is a broker that samples the host states of hosts on a fake clock, whose warden wakes arrive on wakes and
// whose member command and sample ends arrive on ends. Its pool fleet has two awake members on testHost, and every
// request is expected to peak at admitPeak bytes. No test of it waits on the wall clock: the samples fire as the clock
// advances, and the test waits only on the broker's signals.
type unreadRig struct {
	b     *Broker
	clock *wardenClock
	hosts *admitHosts
	wakes <-chan WardenWake
	ends  <-chan struct{}
	fleet pools.Pool
}

// newUnreadRig returns a rig whose host reads with unreadMemory available and no pressure.
func newUnreadRig(t *testing.T) *unreadRig {
	t.Helper()
	clock := newWardenClock()
	wake, wakes := wardenWakes()
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(unreadMemory, 0))
	b := NewBroker(Config{
		Host: testHost, Store: openStore(t), Environ: commandEnv(), Now: clock.Now,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: clock.AfterFunc, Sample: hosts.sample, Wake: wake,
		Expect: func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
			return Expectation{PeakBytes: admitPeak, Measured: true}, nil
		},
	})
	t.Cleanup(b.Close)
	return &unreadRig{
		b: b, clock: clock, hosts: hosts, wakes: wakes, ends: endSignals(b),
		fleet: awakePool(t, "fleet", 2, "m1", "m2"),
	}
}

// dropOwn makes the broker's own host, testHost, unreadable: each read of it from now on fails with "host box has no
// state".
func (h *admitHosts) dropOwn() {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.states, testHost)
}

// queue starts a capture of project for epic, as unit ref of task, and waits for its queue position.
func (r *unreadRig) queue(t *testing.T, project, epic, ref, task string) *call {
	t.Helper()
	req := captureRequest(r.fleet, project)
	req.Epic, req.Ref, req.Task = epic, ref, task
	c := start(t.Context(), r.b, req)
	if e := c.next(t); e.Position < 1 {
		t.Fatalf("event of %s = %+v, want its queue position", project, e)
	}
	return c
}

// runHolder grants a capture of project "a" on the readable host, and takes the nothing-runs wake that its wait for its
// members' statuses gives. The run it starts settles while it holds, since its scope is never seen, so the broker keeps
// sampling the host while it runs, whether or not a request waits.
func (r *unreadRig) runHolder(t *testing.T) {
	t.Helper()
	holder := r.queue(t, "a", "epic-a", "cap-a", "")
	awaitGrant(t, holder)
	r.quiet()
	wantReasons(t, r.next(t), WakeNothingRuns)
}

// sampleAgain advances the clock by one sample interval, which fires the armed sample, and waits for the sample and the
// settle and wakes it gives to end.
func (r *unreadRig) sampleAgain() {
	r.clock.advance(sampleInterval)
	r.quiet()
}

// quiet waits until no member command and no host sample runs, then until each wake dispatched so far is on wakes.
func (r *unreadRig) quiet() {
	awaitQuiet(r.b, r.ends)
	r.b.commands.Wait()
}

// next returns the wake on wakes, and fails the test when there is none. The test calls quiet first.
func (r *unreadRig) next(t *testing.T) WardenWake {
	t.Helper()
	select {
	case w := <-r.wakes:
		return w
	default:
		t.Fatal("warden not woken, want a wake")
		return WardenWake{}
	}
}

// none fails the test when a wake is on wakes. The test calls quiet first.
func (r *unreadRig) none(t *testing.T) {
	t.Helper()
	select {
	case w := <-r.wakes:
		t.Fatalf("warden woken %+v, want no wake", w)
	default:
	}
}

// reasonOf returns the reason the waiting request of project waits for.
func (r *unreadRig) reasonOf(t *testing.T, project string) WaitReason {
	t.Helper()
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	for _, w := range r.b.waiting {
		if w.req.Project == project {
			return w.reason
		}
	}
	t.Fatalf("no request of project %s waits", project)
	return ""
}

// waitBehindHolder runs the holder, then queues capture "b" of epic-b, unit cap-b, task T3, which waits for memory
// behind it on the readable host, and takes the room-unused wake that wait gives: the holder's whole peak is counted,
// and the host's reading, which never shows the holder's scope, still has room for b. It returns b's call and its
// request id.
func (r *unreadRig) waitBehindHolder(t *testing.T) (*call, string) {
	t.Helper()
	r.runHolder(t)
	waiter := r.queue(t, "b", "epic-b", "cap-b", "T3")
	r.quiet()
	if reason := r.reasonOf(t, "b"); reason != WaitMemory {
		t.Fatalf("b waits for %q, want memory behind the holder's peak", reason)
	}
	wantReasons(t, r.next(t), WakeRoomUnused)
	return waiter, waitingID(t, r.b, "b")
}

// TestUnreadHostWaitOneFailedSampleWakesNobody checks that a single failed sample of a host wakes no one, though a
// request waits on it: a request waiting for memory behind a running holder waits on the unread host once a sample of
// it fails, and the warden is not woken for that one miss.
func TestUnreadHostWaitOneFailedSampleWakesNobody(t *testing.T) {
	r := newUnreadRig(t)
	r.waitBehindHolder(t)
	r.hosts.dropOwn()
	r.sampleAgain()
	if reason := r.reasonOf(t, "b"); reason != WaitHostUnread {
		t.Fatalf("b waits for %q after a failed sample, want host unread", reason)
	}
	r.none(t)
}

// TestUnreadHostWaitTwoFailedSamplesWakeTheWarden checks that a request waiting on a host whose state cannot be read
// wakes the warden once a second sample in a row fails, though a run holds on the host so nothing-runs never fires. The
// wake names the host, the read error, since when reads have failed, how long the request has waited, and what it runs
// for: its kind, its unit, its epic and its task. Status and the host's board show the host unread since the first
// failure. A further failed sample in the same run wakes no one again.
func TestUnreadHostWaitTwoFailedSamplesWakeTheWarden(t *testing.T) {
	r := newUnreadRig(t)
	_, id := r.waitBehindHolder(t)
	r.hosts.dropOwn()
	r.sampleAgain()
	r.none(t)
	r.sampleAgain()

	w := r.next(t)
	wantReasons(t, w, WakeHostUnread)
	firstFailure := fixedNow().Add(sampleInterval)
	for _, want := range []string{
		"host unread on " + testHost + ": reads of its state have failed for 5s, since " +
			firstFailure.Format(time.RFC3339) + ", the last with: host " + testHost + " has no state;",
		"request " + id + " (b, capture, epic epic-b, unit cap-b, task T3, waiting on host unread) has waited 10s",
	} {
		if !strings.Contains(w.Why[0], want) {
			t.Errorf("Why = %q, want it to hold %q", w.Why[0], want)
		}
	}
	if !w.At.Equal(fixedNow().Add(2 * sampleInterval)) {
		t.Errorf("woken at %v, want the second failed sample's time", w.At)
	}
	board := r.b.Board(testHost)
	if board.Sample.Read || !board.Sample.UnreadSince.Equal(firstFailure) ||
		board.Sample.Unread != "host "+testHost+" has no state" {
		t.Errorf("board sample = %+v, want unread since %v with its error", board.Sample, firstFailure)
	}
	wantHostSample(t, r.b.Status().Hosts, HostSample{
		Host: testHost, At: fixedNow().Add(2 * sampleInterval), Unread: "host " + testHost + " has no state",
	})
	if since := r.b.Status().Hosts[0].UnreadSince; !since.Equal(firstFailure) {
		t.Errorf("Status unread since %v, want %v", since, firstFailure)
	}

	r.sampleAgain()
	r.none(t)
}

// TestUnreadHostWaitReadAgainAdmitsTheRequest checks that once the host reads again the waiting request is admitted as
// any other is, with no wake: the host has room for it now, and its sample shows it read, with no unread time.
func TestUnreadHostWaitReadAgainAdmitsTheRequest(t *testing.T) {
	r := newUnreadRig(t)
	waiter, _ := r.waitBehindHolder(t)
	r.hosts.dropOwn()
	r.sampleAgain()
	r.sampleAgain()
	wantReasons(t, r.next(t), WakeHostUnread)

	r.hosts.set(testHost, admitState(admitMemory, 0))
	r.sampleAgain()
	awaitGrant(t, waiter)
	r.quiet()
	r.none(t)
	if sample := r.b.Board(testHost).Sample; !sample.Read || !sample.UnreadSince.IsZero() {
		t.Errorf("board sample = %+v, want read, with no unread time", sample)
	}
}

// TestUnreadHostWaitNoRequestWaitingWakesNobody checks that a host whose state cannot be read wakes no one while no
// request waits on it, however many of its samples fail: a running holder keeps the host sampled, and each sample fails.
func TestUnreadHostWaitNoRequestWaitingWakesNobody(t *testing.T) {
	r := newUnreadRig(t)
	r.runHolder(t)
	r.hosts.dropOwn()
	before := r.hosts.ownReads()
	for range 4 {
		r.sampleAgain()
	}
	if reads := r.hosts.ownReads() - before; reads != 4 {
		t.Fatalf("host read %d times while unread, want 4: one per sample interval", reads)
	}
	r.none(t)
	if since := r.b.Board(testHost).Sample.UnreadSince; !since.Equal(fixedNow().Add(sampleInterval)) {
		t.Errorf("board unread since %v, want the first failed sample's time", since)
	}
}

// TestUnreadHostWaitQueuedWhileUnreadNeedsTwoFailedSamplesOfItsOwn checks that a request that queues while its host is
// already unread wakes the warden only after two failed samples taken while it waits: the failures before it queued do
// not count toward its wake.
func TestUnreadHostWaitQueuedWhileUnreadNeedsTwoFailedSamplesOfItsOwn(t *testing.T) {
	r := newUnreadRig(t)
	r.runHolder(t)
	r.hosts.dropOwn()
	r.sampleAgain()
	r.sampleAgain()
	r.clock.advance(sampleInterval / 2)
	r.queue(t, "b", "epic-b", "cap-b", "T3")
	r.quiet()
	if reason := r.reasonOf(t, "b"); reason != WaitHostUnread {
		t.Fatalf("b waits for %q, want host unread", reason)
	}
	r.none(t)
	r.clock.advance(sampleInterval / 2)
	r.quiet()
	r.none(t)
	r.sampleAgain()
	w := r.next(t)
	wantReasons(t, w, WakeHostUnread)
	if want := "has waited 7.5s"; !strings.Contains(w.Why[0], want) {
		t.Errorf("Why = %q, want it to hold %q", w.Why[0], want)
	}
}

// TestUnreadHostWaitAdmitRulingGrantsOnUnreadHost checks that a ruling admitting a request that waits on its host's
// unread state grants it there, with no readings, though an earlier request on the host still waits on that state: the
// ruling admits the request it names and no other. The run the ruling admitted shows who ruled and why on the board.
// A ruling on a request that does not wait is refused with ErrNotWaiting.
func TestUnreadHostWaitAdmitRulingGrantsOnUnreadHost(t *testing.T) {
	r := newUnreadRig(t)
	r.hosts.dropOwn()
	r.queue(t, "b", "epic-b", "cap-b", "")
	admitted := r.queue(t, "c", "epic-c", "cap-c", "T4")
	r.quiet()
	wantReasons(t, r.next(t), WakeNothingRuns)
	for _, project := range []string{"b", "c"} {
		if reason := r.reasonOf(t, project); reason != WaitHostUnread {
			t.Fatalf("%s waits for %q, want host unread", project, reason)
		}
	}

	ruling := AdmitRuling{
		Request: waitingID(t, r.b, "c"), Maker: "warden", Reason: "the host runs work; only its readings are missing",
	}
	if err := r.b.Admit([]AdmitRuling{ruling}); err != nil {
		t.Fatalf("Admit: %v", err)
	}
	awaitGrant(t, admitted)
	r.quiet()
	board := r.b.Board(testHost)
	if len(board.Running) != 1 || board.Running[0].Ref != "cap-c" || board.Running[0].Admit != ruling {
		t.Fatalf("running on %s = %+v, want cap-c alone, admitted by %+v", testHost, board.Running, ruling)
	}
	if len(board.Waiting) != 1 || board.Waiting[0].Ref != "cap-b" || board.Waiting[0].Reason != WaitHostUnread ||
		board.Waiting[0].Admit != (AdmitRuling{}) {
		t.Fatalf("waiting on %s = %+v, want cap-b alone, still on host unread with no ruling", testHost, board.Waiting)
	}
	if board.Sample.Read {
		t.Fatalf("sample of %s = %+v, want it still unread: the ruling reads nothing", testHost, board.Sample)
	}

	err := r.b.Admit([]AdmitRuling{{Request: "999", Maker: "warden", Reason: "no such request"}})
	if !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("Admit of a request that does not wait = %v, want ErrNotWaiting", err)
	}
}

package grants

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// remoteHolder is the holder directory the grants of otherHost name in these tests.
const remoteHolder = "/run/orrery/holders/remote"

// hostAnswer is one answer of an askedHost: whether the process or holder it was asked about lives, or err when the host
// does not answer.
type hostAnswer struct {
	alive bool
	err   error
}

// askedHost is the processes of otherHost in these tests. Each ask is handed to asked as it arrives, and then waits
// until the test sends its answer or the ask's context ends. An ask whose context ended is handed to dropped. So the
// test decides what the host says and when, and a host that never answers is one the test never answers.
type askedHost struct {
	asked   chan string
	answers chan hostAnswer
	dropped chan string
}

// newAskedHost returns an askedHost with room for the asks a test makes before it reads them.
func newAskedHost() *askedHost {
	return &askedHost{asked: make(chan string, 8), answers: make(chan hostAnswer), dropped: make(chan string, 8)}
}

// ProcessAlive hands the ask of the process with pid to the test, and returns the test's answer.
func (h *askedHost) ProcessAlive(ctx context.Context, pid int, _ int64) (bool, error) {
	return h.ask(ctx, processAsk(pid))
}

// HolderAlive hands the ask of the holder directory dir to the test, and returns the test's answer.
func (h *askedHost) HolderAlive(ctx context.Context, dir string) (bool, error) {
	return h.ask(ctx, holderAsk(dir))
}

// ask hands what to asked, then waits for the test's answer or the end of ctx.
func (h *askedHost) ask(ctx context.Context, what string) (bool, error) {
	h.asked <- what
	select {
	case answer := <-h.answers:
		return answer.alive, answer.err
	case <-ctx.Done():
		h.dropped <- what
		return false, fmt.Errorf("%s: %w", what, ctx.Err())
	}
}

// processAsk names the ask of the process with pid, as asked and dropped carry it.
func processAsk(pid int) string {
	return fmt.Sprintf("process %d", pid)
}

// holderAsk names the ask of the holder directory dir, as asked and dropped carry it.
func holderAsk(dir string) string {
	return "holder " + dir
}

// answer waits for the host's next ask, fails the test unless it is want, and answers it.
func (h *askedHost) answer(t *testing.T, want string, answer hostAnswer) {
	t.Helper()
	if got := <-h.asked; got != want {
		t.Fatalf("host was asked about %s, want %s", got, want)
	}
	h.answers <- answer
}

// unasked fails the test when the host has been asked since the last ask the test read.
func (h *askedHost) unasked(t *testing.T, when string) {
	t.Helper()
	select {
	case ask := <-h.asked:
		t.Fatalf("host was asked about %s %s, want no ask", ask, when)
	default:
	}
}

// pollTimers is the AfterFunc of the broker in these tests. It hands the function of each remotePoll wait to polls as a
// watch arms it, and the test runs that function to end the wait, so a watch asks its host only when the test says.
// No other timer of the broker fires.
type pollTimers struct {
	polls chan func()
}

// newPollTimers returns pollTimers with room for the waits the watches arm before a test reads them.
func newPollTimers() *pollTimers {
	return &pollTimers{polls: make(chan func(), 8)}
}

// arm hands f to polls when d is remotePoll, and returns a stop that stops nothing: a wait the test never ends never
// fires.
func (p *pollTimers) arm(d time.Duration, f func()) func() bool {
	if d == remotePoll {
		p.polls <- f
	}
	return func() bool { return true }
}

// followingBroker returns a broker on s whose host is testHost and which follows otherHost through host, with its
// timers on timers. Its own processes are all dead, so a grant it keeps is not kept by this machine's processes. It is
// closed when the test ends.
func followingBroker(t *testing.T, s *store.Store, host HostProcesses, timers *pollTimers) *Broker {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: host}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm,
		Alive:       func(int, int64) bool { return false },
		HolderAlive: func(string) bool { return false },
	})
	t.Cleanup(b.Close)
	return b
}

// remoteCaller returns the request of a client on otherHost, which states that place as its ClientHost, to a pool of
// otherHost. A request that names a holder is a gate's, whose client is orreryd on this machine, so it states no place.
func remoteCaller(name string, gate pools.Pool, holder string) Request {
	req := fromHost(name, gate, otherHost)
	req.Holder = holder
	if holder == "" {
		req.ClientHost = otherHost
	}
	return req
}

// storeRemoteGrant has a broker grant one member of gate, a pool of otherHost, to a request from otherHost that names
// holder, then closes it. It returns the grant, which the store keeps.
func storeRemoteGrant(t *testing.T, s *store.Store, gate pools.Pool, holder string) *Grant {
	t.Helper()
	before := hostsBroker(t, s)
	req := remoteCaller("kept", gate, holder)
	kept, keptCall := grantOf(t, before, req)
	closeWithBlockedCalls(t, before, keptCall)
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != kept.ID || rows[0].Host != otherHost {
		t.Fatalf("stored grants = %+v, want grant %s of host %s", rows, kept.ID, otherHost)
	}
	return kept
}

// restoreUnasked restores b, and fails the test if Restore asks host anything, without waiting for Restore to give the
// ask up. No watch of b asks before the test ends its wait, so an ask that arrives before Restore returns is Restore's.
func restoreUnasked(t *testing.T, b *Broker, host *askedHost) {
	t.Helper()
	// An ask Restore makes waits on this context, so its end lets a failing Restore return.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	restored := make(chan error, 1)
	go func() { restored <- b.Restore(ctx) }()
	select {
	case err := <-restored:
		if err != nil {
			t.Fatalf("Restore: %v", err)
		}
	case ask := <-host.asked:
		t.Fatalf("Restore asked %s about %s, want no ask: at start a host answers only through what orreryd serves "+
			"after Restore, so Restore would wait on an answer that cannot come", otherHost, ask)
	}
	host.unasked(t, "by the time Restore returned")
}

// grantHolding returns the id of the grant that holds member of pool on host in b, empty when the member is free.
func grantHolding(t *testing.T, b *Broker, host, pool, member string) string {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	use, ok := b.pools[poolKey{host: host, name: pool}]
	if !ok {
		t.Fatalf("pool %s of host %s is not in use", pool, host)
	}
	return use.members[member].grant
}

// TestRestoreAsksNoHostAndTheWatchEndsTheGrantOnceItsHostAnswers is the start that stalled orreryd: a stored grant of a
// host the broker follows, whose host cannot answer while orreryd starts, since it answers through the relay orreryd
// serves only after the restore. Restore returns without asking the host, and keeps the grant. The grant's watch asks
// afterwards, and while the host is silent the broker goes on granting, since the ask holds no lock. Once the host
// answers that the client is gone, the grant ends and its member goes to the request waiting for it.
func TestRestoreAsksNoHostAndTheWatchEndsTheGrantOnceItsHostAnswers(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 2, "gate-1", "gate-2"), otherHost)
	kept := storeRemoteGrant(t, s, gate, "")
	keptMember := kept.Members[0]

	host := newAskedHost()
	timers := newPollTimers()
	after := followingBroker(t, s, host, timers)
	restoreUnasked(t, after, host)
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != kept.ID {
		t.Fatalf("stored grants after Restore = %+v, want grant %s kept until its host answers", rows, kept.ID)
	}
	if got := grantHolding(t, after, otherHost, "gate", keptMember.Name); got != kept.ID {
		t.Fatalf("%s held by %q after Restore, want the kept grant %s", keptMember.Name, got, kept.ID)
	}

	// The watch asks once its wait ends, and the host stays silent.
	poll := <-timers.polls
	host.unasked(t, "before the watch's wait ended")
	poll()
	if ask := <-host.asked; ask != processAsk(4242) {
		t.Fatalf("watch asked about %s, want the grant's client, %s", ask, processAsk(4242))
	}

	// The ask is outstanding, and the broker still grants and queues.
	other, _ := grantOf(t, after, fromHost("other", gate, otherHost))
	if slices.Equal(other.Members, kept.Members) {
		t.Fatalf(
			"request granted %+v while the host was silent, want the member the kept grant does not hold",
			other.Members,
		)
	}
	waiter := start(t.Context(), after, fromHost("waiter", gate, otherHost))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("waiter event = %+v, want position 1 while the kept grant holds %s", e, keptMember.Name)
	}

	// The host answers: the client is gone, and the grant names no holder.
	host.answers <- hostAnswer{alive: false}
	granted := waiter.next(t).Grant
	if granted == nil || !slices.Equal(granted.Members, kept.Members) {
		t.Fatalf(
			"waiter got %+v, want %+v once the host answered that the kept grant's client is gone",
			granted,
			kept.Members,
		)
	}
	if rows := storedGrants(
		t,
		s,
	); slices.ContainsFunc(
		rows,
		func(row store.GrantRow) bool { return row.ID == kept.ID },
	) {
		t.Fatalf("stored grants = %+v, want grant %s ended", rows, kept.ID)
	}
}

// TestRemoteGrantLastsWithItsHolderAndEndsOnceItsHostReportsItGone checks what the watch of a restored gate grant of
// another host asks, and what each answer does. The grant's client is orreryd, which runs on this machine, so the watch
// never asks the host about the client: it asks about the holder alone. A holder the host reports alive keeps the
// grant, and the watch waits again. A holder reported gone ends the grant.
func TestRemoteGrantLastsWithItsHolderAndEndsOnceItsHostReportsItGone(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), otherHost)
	kept := storeRemoteGrant(t, s, gate, remoteHolder)

	host := newAskedHost()
	timers := newPollTimers()
	after := followingBroker(t, s, host, timers)
	restoreUnasked(t, after, host)
	waiter := start(t.Context(), after, fromHost("waiter", gate, otherHost))
	if e := waiter.next(t); e.Position != 1 {
		t.Fatalf("waiter event = %+v, want position 1", e)
	}
	held := func(when string) {
		t.Helper()
		if got := grantHolding(t, after, otherHost, "gate", "gate-1"); got != kept.ID {
			t.Fatalf("gate-1 held by %q %s, want the kept grant %s", got, when, kept.ID)
		}
	}

	(<-timers.polls)()
	host.answer(t, holderAsk(remoteHolder), hostAnswer{alive: true})
	poll := <-timers.polls
	host.unasked(t, "about the holder of a grant whose holder lives")
	held("after its host answered that its holder lives")

	poll()
	host.answer(t, holderAsk(remoteHolder), hostAnswer{alive: false})
	granted := waiter.next(t).Grant
	if granted == nil || !slices.Equal(granted.Members, kept.Members) {
		t.Fatalf("waiter got %+v, want %+v once the host answered that the holder is gone", granted, kept.Members)
	}
	host.unasked(t, "after the grant ended")
}

// TestRemoteGrantIsKeptWhileItsHostDoesNotAnswerAndItsReclaimEndsTheAsk checks that an ask the host does not answer
// ends nothing: the grant is kept, and the watch waits and asks again. A reclaim of the grant while an ask is
// outstanding ends that ask, since the watch stops, and the reclaimed grant is held by its call.
func TestRemoteGrantIsKeptWhileItsHostDoesNotAnswerAndItsReclaimEndsTheAsk(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), otherHost)
	kept := storeRemoteGrant(t, s, gate, "")

	host := newAskedHost()
	timers := newPollTimers()
	after := followingBroker(t, s, host, timers)
	restoreUnasked(t, after, host)

	(<-timers.polls)()
	host.answer(t, processAsk(4242), hostAnswer{err: errors.New("host is away")})
	poll := <-timers.polls
	if got := grantHolding(t, after, otherHost, "gate", "gate-1"); got != kept.ID {
		t.Fatalf("gate-1 held by %q after an ask its host did not answer, want the kept grant %s", got, kept.ID)
	}

	poll()
	if ask := <-host.asked; ask != processAsk(4242) {
		t.Fatalf("watch asked about %s after an unanswered ask, want the client again, %s", ask, processAsk(4242))
	}
	reclaimCtx, cancelReclaim := context.WithCancel(t.Context())
	reclaim := start(reclaimCtx, after, Request{Project: "kept", ClientPID: 4242, Host: otherHost, GrantID: kept.ID})
	reclaimed := reclaim.next(t).Grant
	if reclaimed == nil || reclaimed.ID != kept.ID || !slices.Equal(reclaimed.Members, kept.Members) {
		t.Fatalf("reclaim got %+v, want grant %s with members %+v", reclaimed, kept.ID, kept.Members)
	}
	if ask := <-host.dropped; ask != processAsk(4242) {
		t.Fatalf("ask of %s ended with the watch, want the outstanding ask of %s", ask, processAsk(4242))
	}
	cancelReclaim()
	if err := reclaim.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaim Acquire = %v, want context.Canceled", err)
	}
	if rows := storedGrants(t, s); len(rows) != 0 {
		t.Fatalf("stored grants = %+v, want none once the reclaimed call ended", rows)
	}
}

// TestCloseEndsTheOutstandingAskOfAHostThatNeverAnswers checks that a broker closes while a watch waits on a host that
// never answers: Close stops the watch, which ends its ask, and the grant stays stored for the next broker.
func TestCloseEndsTheOutstandingAskOfAHostThatNeverAnswers(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), otherHost)
	kept := storeRemoteGrant(t, s, gate, "")

	host := newAskedHost()
	timers := newPollTimers()
	after := followingBroker(t, s, host, timers)
	restoreUnasked(t, after, host)
	(<-timers.polls)()
	<-host.asked

	after.Close()
	if ask := <-host.dropped; ask != processAsk(4242) {
		t.Fatalf("ask of %s ended at Close, want the outstanding ask of %s", ask, processAsk(4242))
	}
	if rows := storedGrants(t, s); len(rows) != 1 || rows[0].ID != kept.ID {
		t.Fatalf("stored grants after Close = %+v, want grant %s kept for the next broker", rows, kept.ID)
	}
}

// TestRequeuedRequestOfAnotherHostEndsOnceItsHostReportsItsClientGone checks the watch of a requeued request. A hold
// stops a grant of otherHost, and once its call ends its request waits in the queue for its client's reclaim, ahead of
// the request behind it. Its host answers that its client is gone, and the request leaves the queue, so the one behind
// it is granted.
func TestRequeuedRequestOfAnotherHostEndsOnceItsHostReportsItsClientGone(t *testing.T) {
	s := openStore(t)
	gate := onHost(awakePool(t, "gate", 1, "gate-1"), otherHost)
	host := newAskedHost()
	timers := newPollTimers()
	b := followingBroker(t, s, host, timers)
	ctx, cancel := context.WithCancel(t.Context())
	stopped := start(ctx, b, remoteCaller("stopped", gate, ""))
	stopped.next(t)
	if stopped.next(t).Grant == nil {
		t.Fatal("request got no grant")
	}
	member := Member{Host: otherHost, Pool: "gate", Name: "gate-1"}
	if err := b.Hold(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Hold: %v", err)
	}
	assertStop(t, stopped.next(t), member)
	cancel()
	if err := stopped.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped Acquire = %v, want context.Canceled", err)
	}
	if err := b.Free(t.Context(), otherHost, "gate-1"); err != nil {
		t.Fatalf("Free: %v", err)
	}
	waiter := start(t.Context(), b, fromHost("waiter", gate, otherHost))
	if e := waiter.next(t); e.Position != 2 {
		t.Fatalf("waiter event = %+v, want position 2 behind the requeued request", e)
	}

	(<-timers.polls)()
	host.answer(t, processAsk(4242), hostAnswer{alive: false})
	granted := waiter.next(t).Grant
	if granted == nil || !slices.Equal(granted.Members, []Member{member}) {
		t.Fatalf("waiter got %+v, want %+v once the requeued request's client is gone", granted, member)
	}
	if got := queuedProjects(b); len(got) != 0 {
		t.Fatalf("queued = %v, want none: the requeued request ended and the waiter is granted", got)
	}
}

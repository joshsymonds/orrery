package enginehost

import (
	"context"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// batchApplier stores ops in s as the store does, and counts the calls that store. When holdNext has armed it, its next call
// waits until the release it returns, after it has announced that it began.
type batchApplier struct {
	store *store.Store
	mu    sync.Mutex
	// applied counts the ApplyEngine calls that stored their ops.
	applied int
	// gate, when set, is the release the next call waits on, and entered closes when that call begins.
	gate    chan struct{}
	entered chan struct{}
}

// newBatchApplier returns a batchApplier over s.
func newBatchApplier(s *store.Store) *batchApplier {
	return &batchApplier{store: s}
}

// holdNext arms the applier so its next ApplyEngine call waits. It returns the channel that closes once that call has begun, and
// the release that lets it go on.
func (a *batchApplier) holdNext() (entered <-chan struct{}, release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gate = make(chan struct{})
	a.entered = make(chan struct{})
	gate := a.gate
	return a.entered, func() { close(gate) }
}

// ApplyEngine stores ops in the store, after the held call is released when one is armed.
func (a *batchApplier) ApplyEngine(ctx context.Context, ops []store.EngineOp, now time.Time) error {
	a.mu.Lock()
	gate := a.gate
	if gate != nil {
		a.gate = nil
		close(a.entered)
	}
	a.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err := a.store.ApplyEngine(ctx, ops, now); err != nil {
		return err
	}
	a.mu.Lock()
	a.applied++
	a.mu.Unlock()
	return nil
}

// storedCount returns how many ApplyEngine calls have stored their ops.
func (a *batchApplier) storedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.applied
}

// cursorCall is one cursor a process stores: its consumed offset and replay-from, and how many flushes had stored their ops when
// it was stored.
type cursorCall struct {
	consumed   int64
	replayFrom int64
	register   bool
	applied    int
}

// cursorProcess is a session process whose stdout stays open until it is stopped. It records each cursor that StoreConsumed stores,
// with the count of flushes the applier had stored by then.
type cursorProcess struct {
	applier *batchApplier
	pr      *io.PipeReader
	pw      *io.PipeWriter
	mu      sync.Mutex
	calls   []cursorCall
	// stored receives a value after each cursor is recorded.
	stored chan struct{}
}

// newCursorProcess returns a cursorProcess that records against applier.
func newCursorProcess(applier *batchApplier) *cursorProcess {
	pr, pw := io.Pipe()
	return &cursorProcess{applier: applier, pr: pr, pw: pw, stored: make(chan struct{}, 64)}
}

// discardWriteCloser is the stdin of a cursorProcess, which takes every write.
type discardWriteCloser struct{}

func (discardWriteCloser) Write(b []byte) (int, error) { return len(b), nil }
func (discardWriteCloser) Close() error                { return nil }

// Stdin returns a stdin that takes every write.
func (p *cursorProcess) Stdin() io.WriteCloser { return discardWriteCloser{} }

// Stdout returns the stdout that stays open until Stop.
func (p *cursorProcess) Stdout() io.ReadCloser { return p.pr }

// Stderr returns nothing.
func (p *cursorProcess) Stderr() string { return "" }

// Stop ends the stdout, so the session's reader ends.
func (p *cursorProcess) Stop() error { return p.pw.Close() }

// Wait returns at once, since the process has no exit status to report.
func (p *cursorProcess) Wait() error { return nil }

// StoreConsumed records the cursor that a flush stores.
func (p *cursorProcess) StoreConsumed(consumed, replayFrom int64) {
	p.mu.Lock()
	p.calls = append(p.calls, cursorCall{consumed: consumed, replayFrom: replayFrom, applied: p.applier.storedCount()})
	p.mu.Unlock()
	p.stored <- struct{}{}
}

// awaitCalls waits until n cursors are recorded, and returns them.
func (p *cursorProcess) awaitCalls(t *testing.T, n int) []cursorCall {
	t.Helper()
	for {
		p.mu.Lock()
		have := len(p.calls)
		p.mu.Unlock()
		if have >= n {
			break
		}
		<-p.stored
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]cursorCall(nil), p.calls...)
}

// TestFollowCursorBatchedOncePerFlush checks that many consumed offsets that one Writer flush stores make one cursor write, made
// after that flush's ApplyEngine call. The flush that stores the first offset is held, so each later offset queues behind it,
// and the second flush stores them all, and its cursor carries the last of them.
func TestFollowCursorBatchedOncePerFlush(t *testing.T) {
	t.Parallel()
	s, _ := openStore(t)
	const id = "batched"
	addSessions(t, s, id)
	applier := newBatchApplier(s)
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	m := NewManager(Config{Writer: writer, Store: s})
	process := newCursorProcess(applier)
	sess, err := session.New(process)
	if err != nil {
		t.Fatalf("start the session: %v", err)
	}
	t.Cleanup(func() {
		if err := sess.Stop(); err != nil {
			t.Errorf("stop the session: %v", err)
		}
	})
	m.mu.Lock()
	m.sessions[id] = &liveSession{id: id, sess: &session.Attached{Driver: sess, Harness: "claude"}}
	m.mu.Unlock()

	const reads = 20
	ctx := t.Context()
	put := func(n int) {
		t.Helper()
		if err := writer.Put(ctx, id, store.EngineConsumed{ID: id, Consumed: int64(n) * 8}); err != nil {
			t.Fatalf("Put of offset %d: %v", n*8, err)
		}
	}
	entered, release := applier.holdNext()
	put(1)
	// The first flush has taken its op and is in ApplyEngine, so every op put now queues behind it.
	<-entered
	for n := 2; n <= reads; n++ {
		put(n)
	}
	release()

	got := process.awaitCalls(t, 2)
	want := []cursorCall{
		{consumed: 8, replayFrom: 0, applied: 1},
		{consumed: 8 * reads, replayFrom: 0, applied: 2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the cursors stored are %+v, want %+v: %d offsets in two flushes must make one cursor write each",
			got, want, reads)
	}
}

// idleFeed is the feed of registrationKeeper. It has no bytes and never settles.
type idleFeed struct{}

func (idleFeed) Read([]byte) (int, error) { return 0, io.EOF }
func (idleFeed) Done() <-chan struct{}    { return nil }
func (idleFeed) Result() *fleetv1.Result  { return nil }
func (idleFeed) Close() error             { return nil }

// registrationKeeper is a fleethost.Keeper whose follows queue at once and whose feeds never settle. It records the cursors stored.
// Only Follow, Feed and Cursor are called, so the other methods of the embedded Keeper are never called.
type registrationKeeper struct {
	fleethost.Keeper
	mu      sync.Mutex
	cursors []cursorCall
}

// Follow returns the id of a queued follow.
func (k *registrationKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "1", nil
}

// Feed returns a feed that never has bytes.
func (k *registrationKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return idleFeed{}
}

// Cursor records the cursor that is stored.
func (k *registrationKeeper) Cursor(_ context.Context, _ string, cursor *fleetv1.Cursor) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cursors = append(
		k.cursors,
		cursorCall{consumed: cursor.GetConsumed(), replayFrom: cursor.GetReplayFrom(), register: cursor.GetRegister()},
	)
	return nil
}

// TestFollowCursorBatchedRegistrationAtOnce checks that reattaching a follow stores its cursor at once, when the process is
// registered: the cursor is not held for a Writer flush, so it is stored before the process is returned, and before any flush
// could store output past its offset.
func TestFollowCursorBatchedRegistrationAtOnce(t *testing.T) {
	t.Parallel()
	keeper := &registrationKeeper{}
	host := fleethost.New(fleethost.Config{Name: "b", Keeper: keeper})
	const from = 5
	process, _, err := host.Reattach(t.Context(), "registered", from, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	t.Cleanup(func() {
		if err := process.Detach(); err != nil {
			t.Errorf("Detach the reattached process: %v", err)
		}
	})
	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	want := []cursorCall{{consumed: from, replayFrom: from, register: true}}
	if !reflect.DeepEqual(keeper.cursors, want) {
		t.Fatalf("the cursors stored at registration are %+v, want %+v", keeper.cursors, want)
	}
}

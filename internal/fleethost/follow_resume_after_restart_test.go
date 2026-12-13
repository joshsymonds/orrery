package fleethost_test

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// pendingFeed is a FollowFeed that gives its bytes once, in order, and never settles.
type pendingFeed struct {
	data []byte
}

// Read gives the pending bytes, and io.EOF once none are left.
func (f *pendingFeed) Read(b []byte) (int, error) {
	if len(f.data) == 0 {
		return 0, io.EOF
	}
	n := copy(b, f.data)
	f.data = f.data[n:]
	return n, nil
}

// Done never closes, since the follow does not settle.
func (f *pendingFeed) Done() <-chan struct{} { return nil }

// Result is nil, since the follow does not settle.
func (f *pendingFeed) Result() *fleetv1.Result { return nil }

// Close ends nothing, since the feed holds nothing open.
func (f *pendingFeed) Close() error { return nil }

// cursorRecord is one cursor a readAheadKeeper stored.
type cursorRecord struct {
	consumed   int64
	replayFrom int64
	register   bool
}

// readAheadKeeper is a fleethost.Keeper whose follows queue at once, whose feed holds data, and which records the cursors stored.
// Only Follow, Feed and Cursor are called, so the other methods of the embedded Keeper are never called.
type readAheadKeeper struct {
	fleethost.Keeper
	data []byte
	mu   sync.Mutex
	// cursors holds the cursors stored, in order.
	cursors []cursorRecord
}

// Follow returns the id of a queued follow.
func (k *readAheadKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "1", nil
}

// Feed returns a feed of the bytes that k holds.
func (k *readAheadKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return &pendingFeed{data: k.data}
}

// Cursor records the cursor that is stored.
func (k *readAheadKeeper) Cursor(_ context.Context, _ string, cursor *fleetv1.Cursor) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.cursors = append(
		k.cursors,
		cursorRecord{
			consumed:   cursor.GetConsumed(),
			replayFrom: cursor.GetReplayFrom(),
			register:   cursor.GetRegister(),
		},
	)
	return nil
}

// TestStoreConsumedHoldsCursorThatRestartsPushes checks the cursors a flush stores while the reads are past the offset it stores.
// A cursor whose consumed equals its replay-from restarts the node's stream, and the controller already holds the bytes past it,
// so StoreConsumed stores none while the reads are past consumed. Once the reads are not past consumed, the same cursor is stored.
func TestStoreConsumedHoldsCursorThatRestartsPushes(t *testing.T) {
	t.Parallel()
	const data = "0123456789"
	keeper := &readAheadKeeper{data: []byte(data)}
	host := fleethost.New(fleethost.Config{Name: "b", Keeper: keeper})
	process, _, err := host.Reattach(t.Context(), "ahead", 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	detachAtCleanup(t, process)
	buf := make([]byte, len(data))
	if n, err := process.Stdout().Read(buf); err != nil || n != len(data) {
		t.Fatalf("read the feed: %d bytes, %v; want %d bytes", n, err, len(data))
	}
	// The reads are at 10, and the flush stores 5 with a replay-from of 5: the cursor would restart the pushes, so it is held.
	storeConsumed(t, process, 5, 5)
	// The flush stores 10 with a replay-from of 5: the cursor is not equal, so it is stored.
	storeConsumed(t, process, 10, 5)
	// The flush stores 10 with a replay-from of 10, which the reads are not past: it is stored.
	storeConsumed(t, process, 10, 10)
	want := []cursorRecord{
		{consumed: 0, replayFrom: 0, register: true},
		{consumed: 10, replayFrom: 5},
		{consumed: 10, replayFrom: 10},
	}
	keeper.mu.Lock()
	defer keeper.mu.Unlock()
	if len(keeper.cursors) != len(want) {
		t.Fatalf("the cursors stored are %+v, want %+v", keeper.cursors, want)
	}
	for i := range want {
		if keeper.cursors[i] != want[i] {
			t.Fatalf("the cursors stored are %+v, want %+v", keeper.cursors, want)
		}
	}
}

// resumeReads is how many of the child's lines the resume tests read before the restart, and resumePrompts how many prompts they
// send, so the child writes resumePrompts+1 lines: the initialize line, and one for each prompt.
const (
	resumeReads   = 3
	resumePrompts = 10
)

// requireBytesFrom reads len(want) bytes from r, and fails the test unless they are want, so each byte is read once and in order.
func requireBytesFrom(t *testing.T, r io.Reader, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatalf("read %d bytes after the restart: %v", len(want), err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the bytes after the restart are %q, want %q: a byte was lost, repeated or reordered", got, want)
	}
}

// TestFollowResumeAfterRestartOrreryd checks that after a restart of the controller, a process reattached at the consumed offset
// the store last held reads every byte from that offset on, once and in order. The reader read past the offset before the
// restart, and those bytes are read again, since the store did not hold them.
func TestFollowResumeAfterRestartOrreryd(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	const id = "resume-orreryd"
	sess := launchFollowed(t, fleet, id)
	for n := 1; n <= resumePrompts; n++ {
		prompt(t, sess, n)
	}
	before := readLines(t, sess, resumeReads)
	recorded := before[resumeReads-1].End
	requireOnce(t, before, 0, recorded)
	// The Writer flush that stores the lines read stores their offset, which is the cursor the restart resumes from.
	sess.StoreConsumed(recorded, 0)
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	fleet.RestartController(t)
	process, _, err := fleet.Holders["b"].Reattach(t.Context(), id, recorded, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at the stored consumed offset %d: %v", recorded, err)
	}
	detachAtCleanup(t, process)
	requireBytesFrom(t, process.Stdout(), followStdout(resumePrompts + 1)[recorded:])
}

// TestFollowResumeAfterRestartNode checks that after a restart of the node, a process reattached at the consumed offset the store
// last held reads every byte from that offset on, once and in order. The node's restart stops its follow in the middle of the
// output, and the follow the agent takes again pushes from the cursor the store holds.
func TestFollowResumeAfterRestartNode(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	const id = "resume-node"
	sess := launchFollowed(t, fleet, id)
	for n := 1; n <= resumePrompts; n++ {
		prompt(t, sess, n)
	}
	before := readLines(t, sess, resumeReads)
	recorded := before[resumeReads-1].End
	requireOnce(t, before, 0, recorded)
	sess.StoreConsumed(recorded, 0)

	fleet.StopAgent(t, "b")
	fleet.RestartAgent(t, "b")
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	process, _, err := fleet.Holders["b"].Reattach(t.Context(), id, recorded, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at the stored consumed offset %d: %v", recorded, err)
	}
	detachAtCleanup(t, process)
	requireBytesFrom(t, process.Stdout(), followStdout(resumePrompts + 1)[recorded:])
}

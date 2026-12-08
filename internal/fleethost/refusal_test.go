package fleethost_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// refusalSegment is the size of a holder's spool segment, so a holder acked at this replay-from has trimmed its first segment and
// refuses an attach below it.
const refusalSegment = 4 << 20

// trimmedHolder launches session id on the fixture, whose claude is bigChildScript, reads its big line through a follow and stores
// the cursor that acks it at refusalSegment, as a Writer flush does. It returns once the holder has trimmed its first segment, with
// the follow cancelled and the process detached, so the holder runs on with no follow, retaining [refusalSegment, bigLine+1).
func trimmedHolder(t *testing.T, f *fixture, id string) {
	t.Helper()
	sess, err := f.local.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("launch %s: %v", id, err)
	}
	clearOnEnd(t, f, id)
	prompt(t, sess, 1)
	if err = sess.Detach(); err != nil {
		t.Fatalf("detach %s: %v", id, err)
	}
	process, _, err := f.host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach %s at 0: %v", id, err)
	}
	got := make([]byte, bigLine+1)
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the big line: %v", err)
	}
	storeConsumed(t, process, bigLine+1, refusalSegment)
	awaitTrimmed(t, f.keeper.dirOf(id))
	if err = process.Detach(); err != nil {
		t.Fatalf("detach the reading process: %v", err)
	}
	f.keeper.cancelFollows(id)
}

// awaitTrimmed returns once the holder in dir has trimmed its spool's first segment, which holder.OpenGone reports as trimmed
// from offset 0. It waits on nothing but the holder's own trim, which the cursor's ack starts.
func awaitTrimmed(t *testing.T, dir string) {
	t.Helper()
	for {
		gone, err := holder.OpenGone(dir, 0)
		switch {
		case errors.Is(err, holder.ErrTrimmed):
			return
		case errors.Is(err, fs.ErrNotExist):
			// The holder is removing the segment it trimmed while the spool is listed, so the listing is read again.
			continue
		case err != nil:
			t.Fatalf("open the holder's spool: %v", err)
		}
		if err = gone.Stdout().Close(); err != nil {
			t.Fatalf("close the spool: %v", err)
		}
	}
}

// resultOf returns the Result that settled the follow id of the fake host, which must have settled.
func (k *fakeKeeper) resultOf(t *testing.T, id string) *fleetv1.Result {
	t.Helper()
	k.mu.Lock()
	f := k.follows[id]
	k.mu.Unlock()
	if f == nil {
		t.Fatalf("no follow %s was queued", id)
	}
	<-f.done
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result
}

// followCount returns how many follows the fake host has queued.
func (k *fakeKeeper) followCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.followed
}

// TestFollowRefusedQueuedAgainWhereNeeded reattaches a session whose holder has trimmed its first segment, through a follow that
// the host's inbox stored at offset 0, from before the trim, as a node that restarts takes it. The holder refuses that follow's
// offset, and the follow settles OUT_OF_RANGE. The process queues its follow again at the replay-from it needs, which the holder
// retains, and reads the stdout from there, so the session is not left waiting on a holder that has already answered.
func TestFollowRefusedQueuedAgainWhereNeeded(t *testing.T) {
	t.Parallel()
	f := newFixtureOf(t, bigChildScript)
	const id = "requeued"
	trimmedHolder(t, f, id)
	before := f.keeper.followCount()

	f.keeper.mu.Lock()
	f.keeper.stale[id] = 0
	f.keeper.mu.Unlock()
	process, _, err := f.host.Reattach(t.Context(), id, refusalSegment, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at %d: %v", refusalSegment, err)
	}
	t.Cleanup(func() {
		if detachErr := process.Detach(); detachErr != nil {
			t.Errorf("detach the reattached process: %v", detachErr)
		}
	})
	want := append(bytes.Repeat([]byte("x"), bigLine-refusalSegment), '\n')
	got := make([]byte, len(want))
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the stdout from %d: %v", refusalSegment, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("stdout from %d is not the rest of the big line", refusalSegment)
	}
	if n := f.keeper.followCount() - before; n != 2 {
		t.Fatalf("the reattach queued %d follows, want two: the stale one, then one where the process needs", n)
	}
	stale := f.keeper.resultOf(t, followIDAt(before+1))
	if stale.GetResultCode() != fleetv1.ResultCode_RESULT_CODE_OUT_OF_RANGE {
		t.Fatalf("the stale follow settled %v, want OUT_OF_RANGE", stale)
	}
}

// TestFollowRefusedAtNeededOffsetSettles reattaches a session at an offset its holder has trimmed, so the offset the process needs
// is the one the holder refuses. The follow queued again there is refused too, which is no progress, so the process settles with the
// holder's refusal as a live holder that cannot be attached, after two follows and no more.
func TestFollowRefusedAtNeededOffsetSettles(t *testing.T) {
	t.Parallel()
	f := newFixtureOf(t, bigChildScript)
	const id = "refused"
	trimmedHolder(t, f, id)
	before := f.keeper.followCount()

	process, _, err := f.host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at 0: %v", err)
	}
	t.Cleanup(func() {
		if detachErr := process.Detach(); detachErr != nil {
			t.Errorf("detach the reattached process: %v", detachErr)
		}
	})
	if _, err = io.Copy(io.Discard, process.Stdout()); err != nil {
		t.Fatalf("read the refused process's stdout: %v", err)
	}
	err = process.Wait()
	if !errors.Is(err, holder.ErrUnattachable) || !strings.Contains(err.Error(), "retained output is") {
		t.Fatalf("Wait = %v, want ErrUnattachable carrying the holder's refusal", err)
	}
	if n := f.keeper.followCount() - before; n != 2 {
		t.Fatalf("the reattach queued %d follows, want two: the first, and one more at the same offset", n)
	}
}

// followIDAt returns the id the fake host gives its n-th follow.
func followIDAt(n int) string {
	return strconv.Itoa(n)
}

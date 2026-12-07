package fleethost_test

import (
	"errors"
	"io"
	"strconv"
	"sync"
	"testing"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// queuedFollows returns how many follow Works the Keeper has been asked to carry out.
func queuedFollows(k *fakeKeeper) int {
	n := 0
	for _, work := range k.works() {
		if _, isFollow := work.GetKind().(*fleetv1.Work_Follow); isFollow {
			n++
		}
	}
	return n
}

// TestFollowWithdrawnQueuedOnce checks that each follow the host withdraws is queued again exactly once, and that the holder's end
// queues none. It forces the interleaving that queued a follow once too many. The third follow is queued, and its node attaches to
// the holder and pushes the holder's first output, and that first push is held until the holder has stopped and closed its socket.
// The push then answers the registration cursor stored for the third follow, which the holder refuses. The refusal does not fail
// the push, so the third follow ends with the holder's exit record, and is not queued a fourth time.
func TestFollowWithdrawnQueuedOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const id = "withdrawn"
	startHolder(t, f, id)

	attached := make(chan struct{})
	var attachOnce sync.Once
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	// The follows are numbered in the order the Keeper queues them, so the third is the one queued after the two withdrawals. The
	// first push of the third follow, and of any follow queued after it, is held, so a follow that fails before its push cannot
	// leave the test waiting: the follow queued again is held too.
	f.keeper.holdFirstPush = func(follow string) {
		if n, err := strconv.Atoi(follow); err == nil && n >= 3 {
			attachOnce.Do(func() { close(attached) })
			<-release
		}
	}

	process, _, err := f.host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	want := `{"type":"system","subtype":"init"}` + "\n" + `{"type":"fake","n":2}` + "\n"
	got := make([]byte, len(want))
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the startup lines: %v", err)
	}
	if string(got) != want {
		t.Fatalf("startup lines = %q, want %q", got, want)
	}
	waited := make(chan error, 1)
	go func() { waited <- process.Wait() }()

	for n := 1; n <= 2; n++ {
		f.keeper.awaitFollows(n)
		f.keeper.cancelFollows(id)
	}
	f.keeper.awaitFollows(3)
	// The third follow's node is attached to the holder, with its first push held.
	<-attached
	if err = f.local.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	releaseOnce()

	err = <-waited
	var noExit *holder.NoExitRecordError
	if errors.As(err, &noExit) {
		t.Fatalf("Wait = %v: the holder's end was reported as a missing exit record, want the holder's exit", err)
	}
	if _, found := process.Exit(); !found {
		t.Fatal("the holder's end carries no exit record, want the holder's exit")
	}
	if n := queuedFollows(f.keeper); n != 3 {
		t.Fatalf("the follow was queued %d times, want 3: each of the two withdrawals queued once, and the holder's end queued none",
			n)
	}
}

package fleethost_test

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// clockTimers returns how many timers clock has set that have not fired.
func clockTimers(clock *readyClock) int {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return len(clock.timers)
}

// TestResultWakesOwnerNoOfflineGiveUp checks that a host op on a host with no open Take, which reads offline, is not given up:
// it waits however long the host stays away, well past CallTimeout, and it sets no timer of its own while it waits. It
// completes with the host's answer once a Take opens and the host answers.
func TestResultWakesOwnerNoOfflineGiveUp(t *testing.T) {
	t.Parallel()
	clock := newReadyClock()
	keeper := newReadyKeeper(t, clock)
	reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
	clock.drain()
	host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
	answers := startGit(t.Context(), host)
	<-clock.queued

	for range 10 {
		clock.advance(fleetctl.CallTimeout + time.Second)
		select {
		case answer := <-answers:
			t.Fatalf("git ended with %v while the host has no Take, want it to wait for the host", answer.err)
		default:
		}
	}
	if n := clockTimers(clock); n != 0 {
		t.Fatalf("the op set %d timers while it waited, want none", n)
	}

	works, cancelTake, takeDone := openReadyTake(t, keeper)
	work := receiveGitWork(t, works, answers)
	reportResult(t, keeper, &fleetv1.Result{Id: work.GetId(), Ok: true,
		Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: []byte("ok\n")}}})
	if answer := <-answers; answer.err != nil || string(answer.stdout) != "ok\n" {
		t.Fatalf("git = %q, %v, want the stdout the host answered", answer.stdout, answer.err)
	}
	endReadyTake(t, cancelTake, takeDone)
}

// receiveGitWork returns the next Work the Take sends, and fails the test when the git call answers first, since the call then
// ended without its Work being sent.
func receiveGitWork(t *testing.T, works <-chan *fleetv1.Work, answers <-chan gitAnswer) *fleetv1.Work {
	t.Helper()
	select {
	case work := <-works:
		if work.GetGit() == nil {
			t.Fatalf("the Take sent %v, want the git Work", work)
		}
		return work
	case answer := <-answers:
		t.Fatalf("git answered %q, %v before the host took it", answer.stdout, answer.err)
	}
	return nil
}

// TestNodeAnswersOnceEndWatchSurvivesHostRestart checks that the follow of a holder keeps running while its host restarts: a
// follow the host withdraws is queued again rather than taken as the host having left, and the holder's end is then reported
// once the host answers. The process ends with the holder's exit record, and never with a NoExitRecordError that says the host
// left.
func TestNodeAnswersOnceEndWatchSurvivesHostRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const id = "survives"
	startHolder(t, f, id)

	process, _, err := f.host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	// The holder's two startup lines are read first, so the process has taken every byte before its holder ends, and the
	// follows that follow are only the ones the withdrawals queue.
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

	// The host restarts twice, and each restart withdraws the follow it held, so the process queues it again each time.
	for n := 1; n <= 2; n++ {
		f.keeper.awaitFollows(n)
		f.keeper.cancelFollows(id)
	}
	f.keeper.awaitFollows(3)
	select {
	case err = <-waited:
		t.Fatalf("Wait ended with %v while the holder runs, want the process to keep waiting", err)
	default:
	}

	if err = f.local.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	err = <-waited
	var noExit *holder.NoExitRecordError
	if errors.As(err, &noExit) {
		t.Fatalf("Wait = %v: the holder's end was reported as a missing exit record, want the holder's exit", err)
	}
	if _, found := process.Exit(); !found {
		t.Fatal("the holder's end carries no exit record, want the holder's exit")
	}
	follows := 0
	for _, work := range f.keeper.works() {
		if _, isFollow := work.GetKind().(*fleetv1.Work_Follow); isFollow {
			follows++
		}
	}
	if follows != 3 {
		t.Fatalf("the follow was queued %d times, want 3: two withdrawn, then the holder's end answer",
			follows)
	}
}

package fleethost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
)

// followChildScript is the child of the follow tests. It writes one numbered stdout line for each stdin line it reads, so the
// stdout of a session is the initialize line the session writes, then a line for each prompt.
const followChildScript = `#!/bin/sh
n=0
while IFS= read -r _; do
	n=$((n+1))
	printf '{"type":"fake","n":%d}\n' "$n"
done
`

// followLine returns the stdout line the child writes for its n-th stdin line.
func followLine(n int) []byte {
	return []byte(fmt.Sprintf("{\"type\":\"fake\",\"n\":%d}\n", n))
}

// followStdout returns the stdout the child writes for count stdin lines: each of its count lines, in order.
func followStdout(count int) []byte {
	var out []byte
	for n := 1; n <= count; n++ {
		out = append(out, followLine(n)...)
	}
	return out
}

// followFleet starts a fleet of the one agent b, whose sessions run the child of followChildScript under the sh on PATH. Its
// removals are told to a recorder that no test reads.
func followFleet(t *testing.T) *fleettest.Fleet {
	t.Helper()
	return followFleetRecorded(t, newRemovalRecorder())
}

// followFleetRecorded is followFleet with the agent's removals told to rec, which awaitRecordsRemoved reads.
func followFleetRecorded(t *testing.T, rec *removalRecorder) *fleettest.Fleet {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(followChildScript), 0o700)
	return startRecorded(t, rec, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
	}, "b")
}

// launchFollowed launches session id on the fleet's host b, and stops its holder when the test ends, so no holder outlives the
// test. A holder that has ended already is not an error.
func launchFollowed(t *testing.T, fleet *fleettest.Fleet, id string) *session.Session {
	t.Helper()
	host := fleet.Holders["b"]
	sess, err := host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Launch %s: %v", id, err)
	}
	t.Cleanup(func() {
		if err := host.Stop(context.WithoutCancel(t.Context()), id); err != nil && !errors.Is(err, holder.ErrGone) {
			t.Errorf("stop session %s: %v", id, err)
		}
	})
	return sess
}

// prompt sends the n-th prompt of the session sess, and fails the test when the holder does not take it.
func prompt(t *testing.T, sess *session.Session, n int) {
	t.Helper()
	if err := sess.Prompt(fmt.Sprintf("prompt-%d", n), "hello"); err != nil {
		t.Fatalf("prompt %d: %v", n, err)
	}
}

// readLines reads the next count lines of sess, and fails the test when the session ends before them.
func readLines(t *testing.T, sess *session.Session, count int) []session.Line {
	t.Helper()
	lines := make([]session.Line, 0, count)
	for len(lines) < count {
		line, ok := <-sess.Lines()
		if !ok {
			t.Fatalf("session ended after %d of %d lines", len(lines), count)
		}
		lines = append(lines, line)
	}
	return lines
}

// storedConsumer is the process method that a Writer flush calls with the offset the store holds as consumed, and the replay-from
// stored with it. It stores the cursor of the follow, as Session.StoreConsumed passes it on.
type storedConsumer interface {
	StoreConsumed(consumed, replayFrom int64)
}

// storeConsumed calls StoreConsumed on process, as a Writer flush calls it, and fails the test for a process without it.
func storeConsumed(t *testing.T, process any, consumed, replayFrom int64) {
	t.Helper()
	storer, ok := process.(storedConsumer)
	if !ok {
		t.Fatalf("process %T does not store its consumed offset", process)
	}
	storer.StoreConsumed(consumed, replayFrom)
}

// requireOnce checks that lines hold each byte of the stream once and in order: the first line starts at from, each line starts
// where the one before it ended, and the last line ends at total.
func requireOnce(t *testing.T, lines []session.Line, from, total int64) {
	t.Helper()
	next := from
	for i, line := range lines {
		if line.Start != next {
			t.Fatalf("line %d starts at %d, want %d: a byte was lost, repeated or reordered", i, line.Start, next)
		}
		if line.End <= line.Start {
			t.Fatalf("line %d spans [%d, %d): it is empty", i, line.Start, line.End)
		}
		next = line.End
	}
	if next != total {
		t.Fatalf("the lines end at %d, want %d", next, total)
	}
}

// TestSessionOutputPushedLaunch checks that a launched session reads its child's output as the output the host's node pushes:
// each line arrives once, in offset order, from the start of the stream to its end.
func TestSessionOutputPushedLaunch(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	sess := launchFollowed(t, fleet, "launched")
	const prompts = 5
	for n := 1; n <= prompts; n++ {
		prompt(t, sess, n)
	}
	lines := readLines(t, sess, prompts+1)
	requireOnce(t, lines, 0, int64(len(followStdout(prompts+1))))
}

// TestSessionOutputPushedNodeRestart checks that the output of a session goes on in order across a restart of its host's agent,
// which stops the node's follow in the middle of the output: the follow is carried out again when the agent takes it again.
func TestSessionOutputPushedNodeRestart(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	sess := launchFollowed(t, fleet, "restarted")
	const prompts, before = 20, 5
	for n := 1; n <= prompts; n++ {
		prompt(t, sess, n)
	}
	first := readLines(t, sess, before)
	fleet.StopAgent(t, "b")
	fleet.RestartAgent(t, "b")
	rest := readLines(t, sess, prompts+1-before)
	requireOnce(t, append(first, rest...), 0, int64(len(followStdout(prompts+1))))
}

// TestSessionOutputPushedDroppedTake checks that the output of a session goes on in order across a host whose Take stream
// drops: the follow the node carries out is not ended by the Take, and each later prompt reaches the child once the Take is open.
func TestSessionOutputPushedDroppedTake(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	sess := launchFollowed(t, fleet, "dropped")
	const prompts, before = 6, 2
	for n := 1; n <= before-1; n++ {
		prompt(t, sess, n)
	}
	first := readLines(t, sess, before)
	fleet.DropTake(t, "b")
	for n := before; n <= prompts; n++ {
		prompt(t, sess, n)
	}
	rest := readLines(t, sess, prompts+1-before)
	requireOnce(t, append(first, rest...), 0, int64(len(followStdout(prompts+1))))
}

// TestSessionOutputPushedControllerRestart checks that a process the controller reattaches after a restart, over a new Keeper on
// the same store, reads each byte from the replay-from the store holds, in order and once: the follow the store holds is the one
// the new Keeper takes its pushes from.
func TestSessionOutputPushedControllerRestart(t *testing.T) {
	t.Parallel()
	fleet := followFleet(t)
	const id = "controller"
	sess := launchFollowed(t, fleet, id)
	const prompts, read = 10, 3
	for n := 1; n <= prompts; n++ {
		prompt(t, sess, n)
	}
	lines := readLines(t, sess, read)
	replayFrom := lines[read-1].End
	sess.SetReplayFrom(replayFrom)
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	fleet.RestartController(t)
	process, _, err := fleet.Holders["b"].Reattach(t.Context(), id, replayFrom, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at the stored replay-from %d: %v", replayFrom, err)
	}
	t.Cleanup(func() {
		if err := process.Detach(); err != nil {
			t.Errorf("Detach the reattached process: %v", err)
		}
	})
	want := followStdout(prompts + 1)[replayFrom:]
	got := make([]byte, len(want))
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the stdout from %d: %v", replayFrom, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("stdout from %d = %q, want %q", replayFrom, got, want)
	}
}

// bigChildScript is the child of TestSessionOutputPushedCursor. It reads the initialize line and one prompt, writes one line of
// five MiB of x and a newline, and then waits for its stdin to end.
const bigChildScript = `#!/bin/sh
read -r _
read -r _
head -c 5242880 /dev/zero | tr '\0' x
printf '\n'
while IFS= read -r _; do :; done
`

// bigLine is the line that bigChildScript writes: five MiB of x and a newline.
const bigLine = 5 << 20

// TestSessionOutputPushedCursor checks that the cursor a process stores reaches the holder's acks: once the reader has consumed
// more than the first segment of the holder's spool, and the replay-from is set past its end, the holder trims the segment,
// which holder.OpenGone reports as trimmed from offset 0.
func TestSessionOutputPushedCursor(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(bigChildScript), 0o700)
	fleet := fleettest.StartWith(t, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
	}, "b")
	const id = "cursor"
	host := fleet.Holders["b"]
	sess, err := host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	t.Cleanup(func() {
		if err := host.Stop(context.WithoutCancel(t.Context()), id); err != nil && !errors.Is(err, holder.ErrGone) {
			t.Errorf("stop session %s: %v", id, err)
		}
	})
	prompt(t, sess, 1)
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	process, _, err := host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	t.Cleanup(func() {
		if err := process.Detach(); err != nil {
			t.Errorf("Detach the reattached process: %v", err)
		}
	})
	// The child writes nothing before its big line, so the stream's first bytes are that line and its newline.
	got := make([]byte, bigLine+1)
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the big line: %v", err)
	}
	if got[bigLine] != '\n' || !bytes.Equal(got[:bigLine], bytes.Repeat([]byte("x"), bigLine)) {
		t.Fatalf("the child's line is not %d x and a newline", bigLine)
	}
	// A Writer flush stores the offset of the bytes read, with the replay-from, once the output they lead to is stored, so the
	// test stores them the same way.
	const segment = 4 << 20
	storeConsumed(t, process, bigLine+1, segment)
	awaitTrimmed(t, filepath.Join(fleet.StateDirs["b"], "holders", id))
}

// TestSessionOutputPushedRestartAfterTrim checks that a session whose holder has trimmed its spool past the offset its follow was
// first queued at is read again after its host's agent and the controller both restart. The node takes the follow again from the
// host's inbox, and the controller reattaches at the replay-from the store holds, which the holder retains, so the rest of the
// output is read from there and the reattach does not wait on a holder that refuses the follow's first offset.
func TestSessionOutputPushedRestartAfterTrim(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(bigChildScript), 0o700)
	fleet := fleettest.StartWith(t, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
	}, "b")
	const id = "trimmed"
	sess := launchFollowed(t, fleet, id)
	prompt(t, sess, 1)
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	process, _, err := fleet.Holders["b"].Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at 0: %v", err)
	}
	got := make([]byte, bigLine+1)
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read the big line: %v", err)
	}
	const segment = 4 << 20
	storeConsumed(t, process, bigLine+1, segment)
	awaitTrimmed(t, filepath.Join(fleet.StateDirs["b"], "holders", id))
	if err = process.Detach(); err != nil {
		t.Fatalf("Detach the reading process: %v", err)
	}

	fleet.StopAgent(t, "b")
	fleet.RestartController(t)
	fleet.RestartAgent(t, "b")
	again, _, err := fleet.Holders["b"].Reattach(t.Context(), id, segment, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at %d after the restarts: %v", segment, err)
	}
	t.Cleanup(func() {
		if err := again.Detach(); err != nil {
			t.Errorf("Detach the reattached process: %v", err)
		}
	})
	want := append(bytes.Repeat([]byte("x"), bigLine-segment), '\n')
	rest := make([]byte, len(want))
	if _, err = io.ReadFull(again.Stdout(), rest); err != nil {
		t.Fatalf("read the stdout from %d after the restarts: %v", segment, err)
	}
	if !bytes.Equal(rest, want) {
		t.Fatalf("stdout from %d after the restarts is not the rest of the big line", segment)
	}
}

// endingChildScript is the child of TestHolderEndMessageSession. It reads the initialize line and one prompt, writes two lines,
// and exits with status 3.
const endingChildScript = `#!/bin/sh
read -r _
read -r _
printf '%s\n' '{"type":"fake","n":1}'
printf '%s\n' '{"type":"fake","n":2}'
exit 3
`

// TestHolderEndMessageSession checks that Wait returns the child's exit once the follow has pushed the last byte: a child that
// writes two lines and exits with status 3 is read to its end, and then Wait reports the exit status.
func TestHolderEndMessageSession(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(endingChildScript), 0o700)
	fleet := fleettest.StartWith(t, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
	}, "b")
	const id = "ended"
	host := fleet.Holders["b"]
	sess, err := host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	t.Cleanup(func() {
		if err := host.Stop(context.WithoutCancel(t.Context()), id); err != nil && !errors.Is(err, holder.ErrGone) {
			t.Errorf("stop session %s: %v", id, err)
		}
	})
	prompt(t, sess, 1)
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	process, _, err := host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	want := append(followLine(1), followLine(2)...)
	got, err := io.ReadAll(process.Stdout())
	if err != nil {
		t.Fatalf("read the stdout to its end: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
	if err = process.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Wait = %v, want exit status 3", err)
	}
	exit, found := process.Exit()
	if !found || exit.Code != 3 {
		t.Fatalf("Exit = %+v, %t; want code 3 and a written record", exit, found)
	}
	if err = process.Stop(); err != nil {
		t.Fatalf("Stop of the ended child: %v", err)
	}
}

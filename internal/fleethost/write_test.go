package fleethost_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
)

// stdinEnv names the environment variable that holds the file the child of the write tests appends its stdin to.
const stdinEnv = "WRITE_TEST_STDIN"

// writeChildScript is the child of the write tests. It appends each stdin line it reads to the file that stdinEnv names, and then
// writes one stdout line. So a stdout line the test has read shows that the child read the stdin line before it, and the file
// holds each line the child read, in order.
const writeChildScript = `#!/bin/sh
while IFS= read -r line; do
	printf '%s\n' "$line" >> "$WRITE_TEST_STDIN"
	printf '{"type":"fake"}\n'
done
`

// silentChildScript is the child of TestStdinWriteOnceBounded. It appends each stdin line it reads to the file that stdinEnv names,
// and writes no stdout, so the session takes no cursor that could carry the settled writes to the holder.
const silentChildScript = `#!/bin/sh
while IFS= read -r line; do
	printf '%s\n' "$line" >> "$WRITE_TEST_STDIN"
done
`

// writeFleet starts a fleet of the one agent b, whose sessions run writeChildScript, and returns it with the file the child
// appends its stdin to.
func writeFleet(t *testing.T) (*fleettest.Fleet, string) {
	t.Helper()
	return stdinFleet(t, writeChildScript)
}

// stdinFleet starts a fleet of the one agent b, whose sessions run the child script, and returns it with the file the child
// appends its stdin to. Its removals are told to a recorder that no test reads.
func stdinFleet(t *testing.T, script string) (*fleettest.Fleet, string) {
	t.Helper()
	return stdinFleetRecorded(t, newRemovalRecorder(), script)
}

// stdinFleetRecorded is stdinFleet with the agent's removals told to rec, which awaitRecordsRemoved reads.
func stdinFleetRecorded(t *testing.T, rec *removalRecorder, script string) (*fleettest.Fleet, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(script), 0o700)
	stdin := filepath.Join(t.TempDir(), "stdin")
	fleet := startRecorded(t, rec, fleettest.Options{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), stdinEnv + "=" + stdin},
	}, "b")
	return fleet, stdin
}

// writeIDs returns the write ids of a session's initialize write and of its prompts 1 to n, in the order the session makes them.
func writeIDs(n int) []string {
	ids := []string{"initialize"}
	for k := 1; k <= n; k++ {
		ids = append(ids, promptID(k))
	}
	return ids
}

// promptID returns the write id of the n-th prompt of a session, which prompt and sendPrompts send.
func promptID(n int) string {
	return fmt.Sprintf("prompt-%d", n)
}

// sendPrompts sends prompts from to to through sess, in order, on the calling goroutine, which a test runs on its own so that a
// write that waits on the host does not hold the test. A write returns once the agent has carried it out, so after each prompt the
// agent of host b must have carried out the session's initialize write and each prompt up to it. It sends the first error it gets
// on errs, and closes errs once it returns.
func sendPrompts(tb testing.TB, fleet *fleettest.Fleet, sess session.Driver, from, to int, errs chan<- error) {
	tb.Helper()
	defer close(errs)
	for n := from; n <= to; n++ {
		if err := sess.Prompt(promptID(n), "hello"); err != nil {
			errs <- fmt.Errorf("prompt %d: %w", n, err)
			return
		}
		if carried := fleet.CarryOuts(tb, "b", "write"); carried < n+1 {
			errs <- fmt.Errorf("prompt %d returned with %d writes carried out, want at least %d", n, carried, n+1)
			return
		}
	}
}

// awaitPrompts waits until the sendPrompts that errs belongs to has returned, and fails the test for the error it sent.
func awaitPrompts(t *testing.T, errs <-chan error) {
	t.Helper()
	for err := range errs {
		t.Fatalf("%v", err)
	}
}

// requireStdin checks that the child's stdin file holds one line for each of ids, in order, and that each line names its id. So
// each write reached the child once, and in the order the ids name. A failure names every line the child read, and each write
// id the child read more than once.
func requireStdin(t *testing.T, path string, ids ...string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the child's stdin: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(ids) {
		t.Fatalf(
			"the child read %d stdin lines, want %d, one for each of %v; it read %q; "+
				"the write ids read more than once: %v",
			len(lines), len(ids), ids, lines, repeatedIDs(lines, ids))
	}
	for i, id := range ids {
		if !strings.Contains(lines[i], `"`+id+`"`) {
			t.Fatalf("stdin line %d is %q, want the write %s; the child read %q; the write ids read more than once: %v",
				i, lines[i], id, lines, repeatedIDs(lines, ids))
		}
	}
}

// repeatedIDs returns each of ids that more than one of lines names, in the order of ids.
func repeatedIDs(lines, ids []string) []string {
	var repeated []string
	for _, id := range ids {
		n := 0
		for _, line := range lines {
			if strings.Contains(line, `"`+id+`"`) {
				n++
			}
		}
		if n > 1 {
			repeated = append(repeated, id)
		}
	}
	return repeated
}

// requireWrittenOnReattach detaches sess, as a controller does when it stops, and re-attaches the holder of session id at replayFrom,
// the offset the lines the test read end at. The write ids the re-attached process is given are the writes the controller settled,
// which the session must not write again, so they are checked against ids, in order.
func requireWrittenOnReattach(
	t *testing.T, fleet *fleettest.Fleet, sess session.Driver, id string, replayFrom int64, ids ...string,
) {
	t.Helper()
	sess.SetReplayFrom(replayFrom)
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	process, written, err := fleet.Holders["b"].Reattach(t.Context(), id, replayFrom, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach %s at %d: %v", id, replayFrom, err)
	}
	t.Cleanup(func() {
		if err := process.Detach(); err != nil {
			t.Errorf("Detach the re-attached %s: %v", id, err)
		}
	})
	if !slices.Equal(written, ids) {
		t.Fatalf("Reattach wrote ids = %v, want the writes settled, %v", written, ids)
	}
}

// A new holder reuses the session id, but must never inherit the old process's
// handshake or prompt receipts. Reattachment still needs every write of its own.
func TestReattachAfterRelaunchForgetsPreviousHolderWrites(t *testing.T) {
	t.Parallel()
	fleet, _ := writeFleet(t)
	const id = "relaunched"
	first := launchFollowed(t, fleet, id)
	if err := first.Prompt("codex:thread", "old process"); err != nil {
		t.Fatal(err)
	}
	prompt(t, first, 1)
	readLines(t, first, 3)
	if err := first.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := fleet.Holders["b"].Clear(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	second := launchFollowed(t, fleet, id)
	prompt(t, second, 2)
	lines := readLines(t, second, 2)
	requireWrittenOnReattach(t, fleet, second, id, lines[1].End, "initialize", promptID(2))
}

// TestStdinWriteOnceNodeRestart checks that a write made while the host's agent is down reaches the child once, when the agent
// runs again, and that the writes made before the restart reach it once too.
func TestStdinWriteOnceNodeRestart(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "node-restart"
	sess := launchFollowed(t, fleet, id)
	prompt(t, sess, 1)
	fleet.StopAgent(t, "b")
	const later = 3
	sent := make(chan error, 1)
	go sendPrompts(t, fleet, sess, 2, 1+later, sent)
	fleet.RestartAgent(t, "b")
	awaitPrompts(t, sent)
	lines := readLines(t, sess, len(writeIDs(1+later)))
	requireStdin(t, stdin, writeIDs(1+later)...)
	requireWrittenOnReattach(t, fleet, sess, id, lines[len(lines)-1].End, writeIDs(1+later)...)
}

// TestStdinWriteOnceDroppedTake checks that writes reach the child once across a Take stream that drops while a write is in
// flight, and that the writes made after the drop reach it once the stream is open again.
func TestStdinWriteOnceDroppedTake(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "dropped-take"
	sess := launchFollowed(t, fleet, id)
	prompt(t, sess, 1)
	const later = 4
	sent := make(chan error, 1)
	go sendPrompts(t, fleet, sess, 2, 1+later, sent)
	fleet.DropTake(t, "b")
	awaitPrompts(t, sent)
	lines := readLines(t, sess, len(writeIDs(1+later)))
	requireStdin(t, stdin, writeIDs(1+later)...)
	requireWrittenOnReattach(t, fleet, sess, id, lines[len(lines)-1].End, writeIDs(1+later)...)
}

// TestStdinWriteOnceControllerRestart checks that the write ids a re-attached process is given are the ones the controller settled
// before the restart, so that the session does not write them again, and that a write made through the re-attached process reaches
// the child once, after the writes before the restart.
func TestStdinWriteOnceControllerRestart(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "controller-restart"
	sess := launchFollowed(t, fleet, id)
	const prompts = 3
	for n := 1; n <= prompts; n++ {
		prompt(t, sess, n)
	}
	lines := readLines(t, sess, prompts+1)
	replayFrom := lines[prompts].End
	sess.SetReplayFrom(replayFrom)
	if err := sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	fleet.RestartController(t)
	process, written, err := fleet.Holders["b"].Reattach(t.Context(), id, replayFrom, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at %d: %v", replayFrom, err)
	}
	if want := writeIDs(prompts); !slices.Equal(written, want) {
		t.Fatalf("Reattach wrote ids = %v, want the writes settled before the restart, %v", written, want)
	}
	resumed, _, err := session.Readopt(t.Context(), process, session.ReadoptOptions{
		From: replayFrom, Consumed: replayFrom, Written: written,
	})
	if err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	t.Cleanup(func() {
		if err := resumed.Detach(); err != nil {
			t.Errorf("Detach the re-adopted session: %v", err)
		}
	})
	prompt(t, resumed, prompts+1)
	readLines(t, resumed, 1)
	requireStdin(t, stdin, writeIDs(prompts+1)...)
}

// TestStdinWriteOnceOrder checks that the writes a session makes reach the child in the order it made them, across a restart of
// the host's agent and a drop of its Take stream: the writes made while the agent is down wait for it, and each later write waits for
// the one before it.
func TestStdinWriteOnceOrder(t *testing.T) {
	t.Parallel()
	fleet, stdin := writeFleet(t)
	const id = "order"
	sess := launchFollowed(t, fleet, id)
	const first, second = 3, 6
	fleet.StopAgent(t, "b")
	sent := make(chan error, 1)
	go sendPrompts(t, fleet, sess, 1, first, sent)
	fleet.RestartAgent(t, "b")
	awaitPrompts(t, sent)
	sent = make(chan error, 1)
	go sendPrompts(t, fleet, sess, first+1, second, sent)
	fleet.DropTake(t, "b")
	awaitPrompts(t, sent)
	lines := readLines(t, sess, len(writeIDs(second)))
	requireStdin(t, stdin, writeIDs(second)...)
	requireWrittenOnReattach(t, fleet, sess, id, lines[len(lines)-1].End, writeIDs(second)...)
}

// attachStopped attaches the holder in dir, as a controller does to read the writes it has applied, once the agent of the holder
// has stopped. The agent's keeper attaches the holder when the stop ends the follow of the session, and an attach whose answer
// the keeper's attach overtakes fails with io.EOF. The keeper attaches once for the stop, so the attach that follows the failed one
// is the holder's only other attach, and it is answered.
func attachStopped(ctx context.Context, dir string) (*holder.Process, []string, error) {
	process, applied, err := holder.Reattach(ctx, dir, 0, holder.WireVersion)
	if errors.Is(err, io.EOF) {
		return holder.Reattach(ctx, dir, 0, holder.WireVersion)
	}
	return process, applied, err
}

// TestStdinWriteOnceBounded checks that the holder's attach answer lists no more written ids than writes still in flight. The child
// writes no stdout, so the session reads nothing and takes no cursor: the holder forgets each write only from the ack that carries
// the write's settlement. After 500 writes, each settled by the controller, the answer lists at most the last two, whose settlement
// the agent's stop may outrun.
func TestStdinWriteOnceBounded(t *testing.T) {
	t.Parallel()
	fleet, _ := stdinFleet(t, silentChildScript)
	const id = "bounded"
	sess := launchFollowed(t, fleet, id)
	const writes = 500
	for n := 1; n <= writes; n++ {
		prompt(t, sess, n)
	}

	const inFlight = 2
	fleet.StopAgent(t, "b")
	dir := filepath.Join(fleet.StateDirs["b"], "holders", id)
	process, applied, attachErr := attachStopped(t.Context(), dir)
	var detachErr error
	if attachErr == nil {
		detachErr = process.Detach()
	}
	// The agent runs again before anything fails, so the holder's session is stopped by the test's cleanup, which needs the agent.
	fleet.RestartAgent(t, "b")
	if attachErr != nil {
		t.Fatalf("attach the holder: %v", attachErr)
	}
	if detachErr != nil {
		t.Fatalf("Detach the holder's attach: %v", detachErr)
	}
	if len(applied) > inFlight {
		t.Fatalf(
			"the holder's attach answer lists %d written ids after %d writes, want at most %d",
			len(applied), writes, inFlight,
		)
	}
}

package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandWatchTest is a watch under test. Its events are taken one at a time, and its error is read once it has returned.
type commandWatchTest struct {
	t      *testing.T
	cancel context.CancelFunc
	events chan CommandEvent
	err    error
}

// startWatch starts a watch of the command run id on runs, from from, which reads its run again on each tick. It hands each
// event it sends to events, unless refuse returns an error for that event, which ends the watch with that error.
func startWatch(
	t *testing.T, runs *CommandRuns, id string, from CommandOffsets, ticks <-chan time.Time,
	refuse func(CommandEvent) error,
) *commandWatchTest {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := &commandWatchTest{t: t, cancel: cancel, events: make(chan CommandEvent, 64)}
	send := func(ev CommandEvent) error {
		if refuse != nil {
			if err := refuse(ev); err != nil {
				return err
			}
		}
		w.events <- ev
		return nil
	}
	go func() {
		w.err = runs.watch(ctx, id, from, send, ticks)
		close(w.events)
	}()
	return w
}

// next takes the watch's next event. It fails the test when the watch returned before sending one.
func (w *commandWatchTest) next() CommandEvent {
	w.t.Helper()
	ev, ok := <-w.events
	if !ok {
		w.t.Fatalf("watch returned %v before its next event", w.err)
	}
	return ev
}

// returned waits for the watch to return, and returns its error. It fails the test for each event the watch sends first,
// since the test takes each event it expects.
func (w *commandWatchTest) returned() error {
	w.t.Helper()
	for ev := range w.events {
		w.t.Fatalf("watch sent %+v, want no more events", ev)
	}
	return w.err
}

// expectOutput takes the watch's next event, and checks that it is data of stream from offset.
func (w *commandWatchTest) expectOutput(stream string, offset int64, data string) {
	w.t.Helper()
	got := w.next()
	if got.Output == nil || got.Output.Stream != stream || got.Output.Offset != offset ||
		string(got.Output.Data) != data {
		w.t.Fatalf("event = %+v, want %s output %q from offset %d", got, stream, data, offset)
	}
}

// expectRunning takes the watch's next event, and checks that it is the run running on this machine.
func (w *commandWatchTest) expectRunning() {
	w.t.Helper()
	got := w.next()
	if got.Running == nil || *got.Running != (CommandRunning{Machine: commandHostName}) {
		w.t.Fatalf("event = %+v, want running on %s", got, commandHostName)
	}
}

// expectEnded takes the watch's next event, and checks that it is the end want.
func (w *commandWatchTest) expectEnded(want CommandEnded) {
	w.t.Helper()
	got := w.next()
	if got.Ended == nil || *got.Ended != want {
		w.t.Fatalf("event = %+v, want end %+v", got, want)
	}
}

// launched stores a command run of f as launched on this machine under the holder directory dir, and returns it.
func (f *commandFixture) launched(t *testing.T, dir string) store.CommandRun {
	t.Helper()
	argv := []string{"/bin/true"}
	run := f.add(argv, argv, t.TempDir(), "")
	if err := f.st.RecordCommandLaunch(
		t.Context(),
		run.ID,
		commandHostName,
		"grant-watch",
		dir,
		commandTestTime(),
	); err != nil {
		t.Fatalf("RecordCommandLaunch: %v", err)
	}
	return run
}

// recordEnd records end as the end of the command run of run.
func (f *commandFixture) recordEnd(t *testing.T, run store.CommandRun, end store.CommandEnd) {
	t.Helper()
	if err := f.st.RecordCommandEnd(t.Context(), run.ID, end); err != nil {
		t.Fatalf("RecordCommandEnd: %v", err)
	}
}

// writeCommandLive writes live into dir as the holder of a command run writes its live file there.
func writeCommandLive(t *testing.T, dir string, live holder.LiveOutput) {
	t.Helper()
	data, err := json.Marshal(live)
	if err != nil {
		t.Fatalf("encode live output: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, holder.LiveFileName), data, 0o600); err != nil {
		t.Fatalf("write live output: %v", err)
	}
}

// TestCommandWatchOrdersQueuedRunningAndQueuedAgain checks that a watch sends the queued event published before it opened
// first, then the running event and the queued-again event published after the store recorded each state, in that order.
func TestCommandWatchOrdersQueuedRunningAndQueuedAgain(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	argv := []string{"/bin/true"}
	run := f.add(argv, argv, t.TempDir(), "")
	queued := CommandQueued{CPUs: 2, MemoryBytes: 3 << 30, Machine: "box", Reason: string(grants.WaitMemory)}
	f.runs.publish(run.ID, CommandEvent{Queued: &queued})
	w := startWatch(t, f.runs, commandRunID(run.ID), CommandOffsets{}, make(chan time.Time), nil)
	if got := w.next(); got.Queued == nil || *got.Queued != queued {
		t.Fatalf("first event = %+v, want the queued event published before the watch", got)
	}

	holderDir := t.TempDir()
	if err := f.st.RecordCommandLaunch(
		t.Context(),
		run.ID,
		"box",
		"grant-1",
		holderDir,
		commandTestTime(),
	); err != nil {
		t.Fatalf("RecordCommandLaunch: %v", err)
	}
	running := CommandRunning{Machine: "box", Runner: "alpha"}
	f.runs.publish(run.ID, CommandEvent{Running: &running})
	if got := w.next(); got.Running == nil || *got.Running != running {
		t.Fatalf("second event = %+v, want running on box through alpha", got)
	}

	again := CommandQueued{
		CPUs:        2,
		MemoryBytes: 3 << 30,
		Machine:     "box",
		Reason:      string(grants.WaitMemory),
		Again:       true,
	}
	f.runs.publish(run.ID, CommandEvent{Queued: &again})
	if got := w.next(); got.Queued == nil || *got.Queued != again {
		t.Fatalf("third event = %+v, want the queued-again event", got)
	}
	w.cancel()
	if err := w.returned(); !errors.Is(err, context.Canceled) {
		t.Fatalf("watch returned %v, want context canceled", err)
	}
}

// TestCommandWatchStreamsLiveOutputFromItsOffsets checks that a watch of a running run sends its holder's live output: each
// stream's bytes from the offset the watch has, the stdout before the stderr, with the offset of each piece's first byte. A
// stream whose kept tail starts past the watch's offset is sent from its oldest kept byte.
func TestCommandWatchStreamsLiveOutputFromItsOffsets(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	dir := t.TempDir()
	run := f.launched(t, dir)
	writeCommandLive(t, dir, holder.LiveOutput{Stdout: "one\n", StdoutBytes: 4, Stderr: "e1\n", StderrBytes: 3})
	ticks := make(chan time.Time, 1)
	w := startWatch(t, f.runs, commandRunID(run.ID), CommandOffsets{}, ticks, nil)
	w.expectRunning()
	w.expectOutput(commandStdout, 0, "one\n")
	w.expectOutput(commandStderr, 0, "e1\n")

	writeCommandLive(
		t,
		dir,
		holder.LiveOutput{Stdout: "one\ntwo\n", StdoutBytes: 8, Stderr: "e1\ne2\n", StderrBytes: 6},
	)
	ticks <- time.Time{}
	w.expectOutput(commandStdout, 4, "two\n")
	w.expectOutput(commandStderr, 3, "e2\n")

	// The holder wrote 100 bytes of stdout and kept the newest 6, so the watch, at 8, is sent those 6 from their offset.
	writeCommandLive(t, dir, holder.LiveOutput{Stdout: "flood\n", StdoutBytes: 100, Stderr: "e1\ne2\n", StderrBytes: 6})
	ticks <- time.Time{}
	w.expectOutput(commandStdout, 94, "flood\n")

	w.cancel()
	if err := w.returned(); !errors.Is(err, context.Canceled) {
		t.Fatalf("watch returned %v, want context canceled", err)
	}
}

// TestCommandWatchEndedRunSendsItsStoredTails checks that a watch of an ended run sends its stored tails from the watch's
// offsets: the stdout tail from the offset its first byte is at, stdout bytes before the watch's offset never again, and then
// the run's end with its exit. A watch past the end of both tails sends the end alone.
func TestCommandWatchEndedRunSendsItsStoredTails(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	run := f.launched(t, t.TempDir())
	f.recordEnd(t, run, store.CommandEnd{
		State: commandExited, Exit: 3, Stdout: []byte("tail out\n"), StdoutFrom: 100,
		Stderr: []byte("tail err\n"), StderrFrom: 0, Ended: commandTestTime(),
	})
	end := CommandEnded{State: commandExited, Exit: 3}
	id := commandRunID(run.ID)

	w := startWatch(t, f.runs, id, CommandOffsets{}, make(chan time.Time), nil)
	w.expectRunning()
	w.expectOutput(commandStdout, 100, "tail out\n")
	w.expectOutput(commandStderr, 0, "tail err\n")
	w.expectEnded(end)
	if err := w.returned(); err != nil {
		t.Fatalf("watch from the start returned %v, want nil", err)
	}

	w = startWatch(t, f.runs, id, CommandOffsets{Stdout: 105, Stderr: 5}, make(chan time.Time), nil)
	w.expectRunning()
	w.expectOutput(commandStdout, 105, "out\n")
	w.expectOutput(commandStderr, 5, "err\n")
	w.expectEnded(end)
	if err := w.returned(); err != nil {
		t.Fatalf("watch part way returned %v, want nil", err)
	}

	w = startWatch(t, f.runs, id, CommandOffsets{Stdout: 500, Stderr: 9}, make(chan time.Time), nil)
	w.expectRunning()
	w.expectEnded(end)
	if err := w.returned(); err != nil {
		t.Fatalf("watch past the tails returned %v, want nil", err)
	}
}

// TestCommandWatchEndedLaunchedRunReplaysItsOutput checks that a run this instance launched and ended sends its state, its
// output and its end to a watch that opens after the end, from the tails the end stored.
func TestCommandWatchEndedLaunchedRunReplaysItsOutput(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	argv := []string{"/bin/sh", "-c", "echo out; echo err >&2"}
	run := f.add(argv, argv, t.TempDir(), "")
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	w := startWatch(t, f.runs, commandRunID(run.ID), CommandOffsets{}, make(chan time.Time), nil)
	w.expectRunning()
	w.expectOutput(commandStdout, 0, "out\n")
	w.expectOutput(commandStderr, 0, "err\n")
	w.expectEnded(CommandEnded{State: commandExited})
	if err := w.returned(); err != nil {
		t.Fatalf("watch returned %v, want nil", err)
	}
}

// TestCommandWatchResumedFromItsOffsetsLosesNoByte checks that a watch broken partway, and taken up again on a fresh
// CommandRuns over the same store and holder from the offsets it reached, sends each byte of each stream exactly once.
func TestCommandWatchResumedFromItsOffsetsLosesNoByte(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	dir := t.TempDir()
	run := f.launched(t, dir)
	id := commandRunID(run.ID)
	writeCommandLive(t, dir, holder.LiveOutput{Stdout: "one\n", StdoutBytes: 4, Stderr: "e1\n", StderrBytes: 3})

	// The first watch's send refuses the stdout piece at offset 4, so the watch breaks before the piece reaches the watcher.
	errBroken := errors.New("watcher gone")
	ticks := make(chan time.Time, 1)
	broken := startWatch(t, f.runs, id, CommandOffsets{}, ticks, func(ev CommandEvent) error {
		if ev.Output != nil && ev.Output.Offset == 4 {
			return errBroken
		}
		return nil
	})
	broken.expectRunning()
	broken.expectOutput(commandStdout, 0, "one\n")
	broken.expectOutput(commandStderr, 0, "e1\n")
	writeCommandLive(
		t,
		dir,
		holder.LiveOutput{Stdout: "one\ntwo\n", StdoutBytes: 8, Stderr: "e1\ne2\n", StderrBytes: 6},
	)
	ticks <- time.Time{}
	if err := broken.returned(); !errors.Is(err, errBroken) {
		t.Fatalf("broken watch returned %v, want %v", err, errBroken)
	}

	// The fresh CommandRuns takes the watch up from the offsets the watcher received: 4 of stdout, 3 of stderr.
	fresh := NewCommandRuns(CommandRunsConfig{
		Store: f.st, Hosts: f.runs.cfg.Hosts, Now: commandTestTime,
	})
	resumedTicks := make(chan time.Time, 1)
	resumed := startWatch(t, fresh, id, CommandOffsets{Stdout: 4, Stderr: 3}, resumedTicks, nil)
	resumed.expectRunning()
	resumed.expectOutput(commandStdout, 4, "two\n")
	resumed.expectOutput(commandStderr, 3, "e2\n")

	f.recordEnd(t, run, store.CommandEnd{
		State:  commandExited,
		Exit:   0,
		Stdout: []byte("one\ntwo\n"),
		Stderr: []byte("e1\ne2\n"),
		Ended:  commandTestTime(),
	})
	resumedTicks <- time.Time{}
	resumed.expectEnded(CommandEnded{State: commandExited})
	if err := resumed.returned(); err != nil {
		t.Fatalf("resumed watch returned %v, want nil", err)
	}
}

// TestCommandWatchUnknownIDIsNotFound checks that a watch of an id that names no command run is ErrCommandNotFound, and
// sends nothing.
func TestCommandWatchUnknownIDIsNotFound(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	for _, id := range []string{"c999", "c0", "x1"} {
		err := f.runs.Watch(t.Context(), id, CommandOffsets{}, func(ev CommandEvent) error {
			t.Errorf("Watch(%q) sent %+v, want nothing", id, ev)
			return nil
		})
		if !errors.Is(err, ErrCommandNotFound) {
			t.Errorf("Watch(%q) = %v, want ErrCommandNotFound", id, err)
		}
	}
}

// TestCommandWatchServedMapsEachEvent checks that WatchCommand, served through the session socket's handler, sends each
// event as its wire message: the queued state a run was published with, the running state and output of a stored run, and
// the end with its state, exit and reason. An unknown id is NotFound.
func TestCommandWatchServedMapsEachEvent(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	client := commandServedClient(t, NewHandler(ServeConfig{CommandRuns: f.runs}), commandCaller)

	queuedRun := f.add([]string{"/bin/true"}, []string{"/bin/true"}, t.TempDir(), "")
	f.runs.publish(queuedRun.ID, CommandEvent{Queued: &CommandQueued{
		CPUs: 2, MemoryBytes: 1 << 30, Machine: "box", Reason: "memory", Again: true,
	}})
	f.recordEnd(
		t,
		queuedRun,
		store.CommandEnd{State: commandNotRun, Exit: -1, Reason: "no grant", Ended: commandTestTime()},
	)
	servedWatchExpect(t, client, commandRunID(queuedRun.ID), []*v1.WatchCommandResponse{
		{Event: &v1.WatchCommandResponse_Queued{Queued: &v1.CommandQueued{
			Cpus: 2, MemoryBytes: 1 << 30, Machine: "box", Reason: "memory", Again: true,
		}}},
		{Event: &v1.WatchCommandResponse_Ended{Ended: &v1.CommandEnded{
			State: v1.CommandEndState_COMMAND_END_STATE_NOT_RUN, Exit: -1, Reason: "no grant",
		}}},
	})

	dir := t.TempDir()
	run := f.launched(t, dir)
	f.recordEnd(t, run, store.CommandEnd{
		State: commandStopped, Exit: -1, Reason: "the owner asked", Stdout: []byte("out\n"), Stderr: []byte("err\n"),
		Ended: commandTestTime(),
	})
	servedWatchExpect(t, client, commandRunID(run.ID), []*v1.WatchCommandResponse{
		{Event: &v1.WatchCommandResponse_Running{Running: &v1.CommandRunning{Machine: commandHostName}}},
		{Event: &v1.WatchCommandResponse_Output{Output: &v1.CommandOutput{
			Stream: v1.CommandStream_COMMAND_STREAM_STDOUT, Offset: 0, Data: []byte("out\n"),
		}}},
		{Event: &v1.WatchCommandResponse_Output{Output: &v1.CommandOutput{
			Stream: v1.CommandStream_COMMAND_STREAM_STDERR, Offset: 0, Data: []byte("err\n"),
		}}},
		{Event: &v1.WatchCommandResponse_Ended{Ended: &v1.CommandEnded{
			State: v1.CommandEndState_COMMAND_END_STATE_STOPPED, Exit: -1, Reason: "the owner asked",
		}}},
	})

	stream, err := client.WatchCommand(t.Context(), connect.NewRequest(&v1.WatchCommandRequest{Id: "c999"}))
	if err != nil {
		t.Fatalf("WatchCommand: %v", err)
	}
	if stream.Receive() {
		t.Fatalf("WatchCommand c999 sent %v, want nothing", stream.Msg())
	}
	if code := connect.CodeOf(stream.Err()); code != connect.CodeNotFound {
		t.Fatalf("WatchCommand c999 code = %v (%v), want NotFound", code, stream.Err())
	}
}

// servedWatchExpect watches the command run id through client, from the start of its output, and checks that the messages it
// receives are want, in order, and then that the watch ends without error.
func servedWatchExpect(
	t *testing.T, client enginev1connect.CommandsClient, id string, want []*v1.WatchCommandResponse,
) {
	t.Helper()
	stream, err := client.WatchCommand(t.Context(), connect.NewRequest(&v1.WatchCommandRequest{Id: id}))
	if err != nil {
		t.Fatalf("WatchCommand %s: %v", id, err)
	}
	for i, msg := range want {
		if !stream.Receive() {
			t.Fatalf("WatchCommand %s ended before message %d: %v", id, i, stream.Err())
		}
		if !proto.Equal(stream.Msg(), msg) {
			t.Fatalf("WatchCommand %s message %d = %v, want %v", id, i, stream.Msg(), msg)
		}
	}
	if stream.Receive() {
		t.Fatalf("WatchCommand %s sent %v after its end", id, stream.Msg())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("WatchCommand %s returned %v, want nil", id, err)
	}
}

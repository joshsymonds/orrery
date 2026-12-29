package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The owner message and the caller event the owed-across tests seed or send. The event's prompt id is the id its caller_events
// mark holds under.
const (
	owedOwnerPrompt = "p-owed-owner"
	owedOwnerText   = "owed owner words"
	owedEventPrompt = "p-owed-event"
	owedEventText   = "EVENT-OWED-ACROSS"
	owedAfterText   = "after the dead holder"
)

// plainHost is a holderhost.Host that is not a spoolHost, so its holders' spools are not read on this machine. A holder such a host
// finds dead is recorded lost or gone, not drained from its spool (see readsSpools). Its methods are those of the host it wraps.
type plainHost struct{ holderhost.Host }

// stopHost is a plainHost whose Stop records the session it is asked to stop in stops, and does not stop anything. A test of an
// unattachable holder has no holder to stop, so the stop is what the test checks.
type stopHost struct {
	plainHost
	stops *[]string
}

// Stop records id in the stops of h.
func (h stopHost) Stop(_ context.Context, id string) error {
	*h.stops = append(*h.stops, id)
	return nil
}

// owedRig is a manager over a store with its writer, whose controller host is the host the test wraps, and the notices it sends.
type owedRig struct {
	m    *Manager
	s    *store.Store
	path string
	sink *fakeSink
}

// newOwedRig returns a rig whose controller host is a Local that wrap returns, with the Local's claude running the fake claude.
// Close runs at the end of the test.
func newOwedRig(t *testing.T, wrap func(holderhost.Host) holderhost.Host) owedRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	claude := fakeClaudePath(t)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	local := holderhost.NewLocal(holderhost.LocalConfig{Shell: sh, Claude: claude, Environ: environ, CronHook: true})
	sink := &fakeSink{}
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   claude,
		Environ:  environ,
		Hosts:    map[string]holderhost.Host{testHostName: wrap(local)},
		Writer:   writer,
		Now:      fixedClock,
		Notifier: sink,
		Store:    s,
	})
	t.Cleanup(m.Close)
	return owedRig{m: m, s: s, path: path, sink: sink}
}

// seedOwedRow adds the engine row id in dir, working with no Claude session, so no launch resumes its turn by itself. It holds a
// queued owner message and a queued caller event, and the caller_events mark a delivered event carries.
func seedOwedRow(t *testing.T, s *store.Store, id, dir string) {
	t.Helper()
	ops := []store.EngineOp{
		store.EngineAdd{ID: id, Dir: dir, State: "working"},
		store.EnginePrompt{
			ID:       id,
			Text:     owedOwnerText,
			PromptID: owedOwnerPrompt,
			Sender:   store.PromptSenderOwner,
			WriteID:  "w-owed-owner",
		},
		store.EnginePromptState{ID: id, WriteID: "w-owed-owner", State: store.PromptQueued},
		store.EnginePrompt{
			ID:       id,
			Text:     owedEventText,
			PromptID: owedEventPrompt,
			Sender:   store.PromptSenderEvent,
			WriteID:  "w-owed-event",
		},
		store.EnginePromptState{ID: id, WriteID: "w-owed-event", State: store.PromptQueued},
	}
	if err := s.ApplyEngine(t.Context(), ops, fixedClock()); err != nil {
		t.Fatalf("seed engine row %s: %v", id, err)
	}
	if err := s.MarkCallerEvent(t.Context(), owedEventPrompt, id, fixedClock()); err != nil {
		t.Fatalf("mark event of session %s: %v", id, err)
	}
}

// storeAt opens the store at path, and closes it when the test ends.
func storeAt(t *testing.T, path string) *store.Store {
	t.Helper()
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// promptStateIn returns the newest state of the prompt promptID of session id in the store at path, "" when it has none.
func promptStateIn(t *testing.T, path, id, promptID string) string {
	t.Helper()
	for _, state := range promptStatesOf(t, path, id) {
		if state.PromptID == promptID {
			return state.State
		}
	}
	return ""
}

// requireOwedAcrossWrite checks the store at path after the write that records a dead holder of session id: the owner message
// reads queued and OwedPrompts lists it alone, and the caller event reads discarded with its caller_events mark gone. It returns
// the owed message, whose write id the launch that carries it sends.
func requireOwedAcrossWrite(t *testing.T, path, id string) store.OwedPrompt {
	t.Helper()
	if got := promptStateIn(t, path, id, owedOwnerPrompt); got != store.PromptQueued {
		t.Fatalf("state of owner message %s of session %s = %q, want %q", owedOwnerPrompt, id, got, store.PromptQueued)
	}
	if got := promptStateIn(t, path, id, owedEventPrompt); got != store.PromptDiscarded {
		t.Fatalf(
			"state of caller event %s of session %s = %q, want %q",
			owedEventPrompt,
			id,
			got,
			store.PromptDiscarded,
		)
	}
	s := storeAt(t, path)
	marked, err := s.CallerEventMarked(t.Context(), owedEventPrompt, id)
	if err != nil {
		t.Fatalf("CallerEventMarked %s of session %s: %v", owedEventPrompt, id, err)
	}
	if marked {
		t.Fatalf("caller event %s of session %s is still marked delivered, want its mark gone", owedEventPrompt, id)
	}
	owed, err := s.OwedPrompts(t.Context(), id)
	if err != nil {
		t.Fatalf("OwedPrompts %s: %v", id, err)
	}
	if len(owed) != 1 || owed[0].PromptID != owedOwnerPrompt || owed[0].Text != owedOwnerText {
		t.Fatalf("OwedPrompts of session %s = %+v, want the owner message alone", id, owed)
	}
	return owed[0]
}

// sayLaunch sends the owner's Say to session id, which launches its process in dir, and checks the launch's stdin there: it holds
// the owner message's write id, and no caller event. The fake claude's stdin log is cleared first, since it still holds the lines an
// earlier process of the session read, and the launch's stdin is the log the new process writes alone.
func sayLaunch(t *testing.T, m *Manager, id, dir string, owner store.OwedPrompt) {
	t.Helper()
	err := os.Remove(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("clear fake claude stdin log: %v", err)
	}
	if err := m.Say(t.Context(), SayRequest{ID: id, Text: owedAfterText}); err != nil {
		t.Fatalf("Say to session %s: %v", id, err)
	}
	waittest.Until(t, nil, "the launch to read the owner message", func() bool {
		return stdinLinesWith(t, dir, owner.WriteID) > 0
	})
	if n := stdinLinesWith(t, dir, owner.WriteID); n != 1 {
		t.Fatalf("stdin lines with the owner message %s of session %s = %d, want it read once", owner.WriteID, id, n)
	}
	if n := stdinLinesWith(t, dir, owedEventText); n != 0 {
		t.Fatalf("stdin lines with the caller event of session %s = %d, want none", id, n)
	}
	// The launch's holder is stopped once checked, so the test leaves no holder running.
	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop launched session %s: %v", id, err)
	}
}

// identityHost is the wrap of a host the test leaves as it is.
func identityHost(h holderhost.Host) holderhost.Host { return h }

// TestOwedAcrossExitRecordOwnerStaysOwedAndCarriedNoEventCarriedOrMarked holds the owner message and the caller event queued behind
// a HANG turn, then kills the fake claude, so the holder records its exit. The exit discards the event, which loses its mark, and
// leaves the owner message owed, so a later Say launches the session carrying the owner message and no event.
func TestOwedAcrossExitRecordOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HANG"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the hanging reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake hanging 1")
	})
	if err = m.Say(t.Context(), SayRequest{ID: id, Text: owedOwnerText, PromptID: owedOwnerPrompt}); err != nil {
		t.Fatalf("Say during the hanging turn: %v", err)
	}
	if err = m.Deliver(
		t.Context(),
		DeliverRequest{ID: id, Text: owedEventText, PromptID: owedEventPrompt},
	); err != nil {
		t.Fatalf("Deliver during the hanging turn: %v", err)
	}
	if err = storeAt(t, path).MarkCallerEvent(t.Context(), owedEventPrompt, id, fixedClock()); err != nil {
		t.Fatalf("mark event of session %s: %v", id, err)
	}
	waittest.Until(t, nil, "the owner message and the event queued", func() bool {
		return promptQueued(t, path, id, owedOwnerPrompt) && promptQueued(t, path, id, owedEventPrompt)
	})

	pid := fakePID(t, dir)
	if err = syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	waittest.Until(t, nil, "the exit record discards the event", func() bool {
		return promptStateIn(t, path, id, owedEventPrompt) == store.PromptDiscarded
	})
	owed := requireOwedAcrossWrite(t, path, id)
	sayLaunch(t, m, id, dir, owed)
}

// TestOwedAcrossLostHolderOwnerStaysOwedAndCarriedNoEventCarriedOrMarked settles a session whose holder ended with no exit record on
// a host that does not read its spools. The loss discards the event, which loses its mark, and leaves the owner message owed, so a
// later Say launches the session carrying the owner message and no event.
func TestOwedAcrossLostHolderOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, func(h holderhost.Host) holderhost.Host { return plainHost{h} })
	const id = "owed-lost"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}

	if !rig.m.drainOrLose(t.Context(), row, holder.ErrNoExitRecord) {
		t.Fatalf("drainOrLose of session %s settled nothing, want the lost row written", id)
	}
	if got := mustState(t, rig.s, id); got != stateLost {
		t.Fatalf("state of session %s after the loss = %q, want %q", id, got, stateLost)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// The controller accepted the opener but died before launching its holder.
// Settlement discards both writes before recovery decides what to send.
func TestGoneHolderRecoversOpenerAfterDiscard(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, func(h holderhost.Host) holderhost.Host { return plainHost{h} })
	ctx, queue := deferResumes(t.Context())
	sink := newReplySink()
	rig.m.notifier = sink
	const id, opener = "gone-opener", "investigate the failure"
	ops := []store.EngineOp{
		store.EngineAdd{ID: id, Dir: t.TempDir(), State: "working"},
		store.EngineLaunch{ID: id},
		store.EnginePrompt{ID: id, WriteID: "first", Text: opener},
		store.EnginePromptState{ID: id, WriteID: "first", State: store.PromptQueued},
		store.EnginePrompt{
			ID: id, WriteID: "event", Text: owedEventText, PromptID: owedEventPrompt, Sender: store.PromptSenderEvent,
		},
		store.EnginePromptState{ID: id, WriteID: "event", State: store.PromptQueued},
	}
	if err := rig.s.ApplyEngine(ctx, ops, fixedClock()); err != nil {
		t.Fatal(err)
	}
	row, err := rig.s.EngineSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = rig.m.drain(ctx, row); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"", owedEventPrompt} {
		if state := promptStateIn(t, rig.path, id, prompt); state != store.PromptDiscarded {
			t.Fatalf("prompt %q after loss = %q, want discarded", prompt, state)
		}
	}
	if got, err := rig.s.HolderPrompts(ctx, id); err != nil || len(got) != 0 {
		t.Fatalf("replayable writes after loss = %+v, %v", got, err)
	}

	queue.run(ctx, rig.m)
	got, err := rig.s.HolderPrompts(ctx, id)
	if err != nil || len(got) != 1 || got[0].Text != opener || got[0].WriteID == "" || got[0].WriteID == "first" {
		t.Fatalf("want one fresh opener after recovery, got %+v, %v", got, err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-sink.replies:
	case <-guard:
		t.Fatal("no reply to the recovered opener")
	}
	if stdinLinesWith(t, row.Dir, opener) != 1 || fakeStdinUserLines(t, row.Dir) != 1 {
		t.Fatal("expected the replacement holder to receive only the original opener once")
	}
	if err = rig.m.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
}

// TestOwedAcrossGoneHolderOwnerStaysOwedAndCarriedNoEventCarriedOrMarked drains a session whose host lists no holder for it. The
// gone holder discards the event, which loses its mark, and leaves the owner message owed, so a later Say launches the session
// carrying the owner message and no event.
func TestOwedAcrossGoneHolderOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, func(h holderhost.Host) holderhost.Host { return plainHost{h} })
	const id = "owed-gone"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}

	if err = rig.m.drain(t.Context(), row); err != nil {
		t.Fatalf("drain of session %s: %v", id, err)
	}
	if got := mustState(t, rig.s, id); got != stateLost {
		t.Fatalf("state of session %s after the gone holder = %q, want %q", id, got, stateLost)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// TestOwedAcrossUnattachableHolderStoppedAndDrainedOwnerStaysOwedAndCarriedNoEventCarriedOrMarked stops an unattachable holder and
// drains the session. The drain of the stopped holder discards the event, which loses its mark, and leaves the owner message owed,
// so a later Say launches the session carrying the owner message and no event.
func TestOwedAcrossUnattachableHolderStoppedAndDrainedOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	var stops []string
	rig := newOwedRig(t, func(h holderhost.Host) holderhost.Host {
		return stopHost{plainHost: plainHost{h}, stops: &stops}
	})
	const id = "owed-unattachable"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}

	if !rig.m.stopThenDrain(t.Context(), row, holder.ErrUnattachable) {
		t.Fatalf("stopThenDrain of session %s settled nothing, want the drained row written", id)
	}
	if !slices.Equal(stops, []string{id}) {
		t.Fatalf("holders stopped = %q, want the holder of %s stopped once", stops, id)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// TestOwedAcrossHeldReadoptionSettlesOwnerStaysOwedAndCarriedNoEventCarriedOrMarked settles a session whose held re-adoption neither
// re-adopted it nor drained it. The settle discards the event, which loses its mark, and leaves the owner message owed, so a later
// Say launches the session carrying the owner message and no event. The settle is the one settleHeld runs for a held re-adoption that
// neither re-adopted nor drained its session (see endUnsettledHeld), then the queued resumes run as settleHeld runs them.
func TestOwedAcrossHeldReadoptionSettlesOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, identityHost)
	const id = "owed-held"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)
	row, err := rig.s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}

	ctx, queue := deferResumes(t.Context())
	rig.m.endUnsettledHeld(ctx, row, false, queue, errors.New("the holder gave no answer"))
	queue.run(ctx, rig.m)
	if got := mustState(t, rig.s, id); got != stateInterrupted {
		t.Fatalf("state of session %s after the held settle = %q, want %q", id, got, stateInterrupted)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// TestOwedAcrossBootReconcileOwnerStaysOwedAndCarriedNoEventCarriedOrMarked reconciles a session whose turn was running and whose
// process is gone. The boot reconcile discards the event, which loses its mark, and leaves the owner message owed, so a later Say
// launches the session carrying the owner message and no event.
func TestOwedAcrossBootReconcileOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, identityHost)
	const id = "owed-boot"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)

	if err := rig.m.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := mustState(t, rig.s, id); got != stateInterrupted {
		t.Fatalf("state of session %s after the boot reconcile = %q, want %q", id, got, stateInterrupted)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// TestOwedAcrossFailedWriteOwnerStaysOwedAndCarriedNoEventCarriedOrMarked fails a send to a session whose write fails. The failed
// write discards the event, which loses its mark, and leaves the owner message owed, so a later Say launches the session carrying
// the owner message and no event.
func TestOwedAcrossFailedWriteOwnerStaysOwedAndCarriedNoEventCarriedOrMarked(t *testing.T) {
	t.Parallel()
	rig := newOwedRig(t, identityHost)
	const id = "owed-failed"
	dir := t.TempDir()
	seedOwedRow(t, rig.s, id, dir)

	live := &liveSession{id: id, dir: dir}
	if err := rig.m.failSend(
		t.Context(),
		live,
		errors.New("write failed"),
	); err == nil {
		t.Fatalf("failSend of session %s returned no error, want the write's error", id)
	}
	if got := mustState(t, rig.s, id); got != stateFailed {
		t.Fatalf("state of session %s after the failed write = %q, want %q", id, got, stateFailed)
	}
	owed := requireOwedAcrossWrite(t, rig.path, id)
	sayLaunch(t, rig.m, id, dir, owed)
}

// mustState returns the state of the engine row id in the store s, failing the test when the row cannot be read.
func mustState(t *testing.T, s *store.Store, id string) string {
	t.Helper()
	row, err := s.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("EngineSession %s: %v", id, err)
	}
	return row.State
}

package enginehost

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestAwaitStoppingAfterPumpEnd gives the waiter a turn to run with only the pump finished. Waiting on done instead
// of stopped must fail even if the waiter would otherwise first run after the holder had already exited.
func TestAwaitStoppingAfterPumpEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		old := &liveSession{id: "retired", done: make(chan struct{}), stopped: make(chan struct{})}
		m := &Manager{stopping: map[string]*liveSession{old.id: old}}
		close(old.done)
		result := make(chan error, 1)
		go func() { result <- m.awaitStopping(t.Context(), old.id) }()
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("awaitStopping returned %v after only the pump ended", err)
		default:
		}
		m.endStop(old)
		if err := <-result; err != nil {
			t.Fatalf("awaitStopping after the stop: %v", err)
		}
	})
}

// TestAwaitStoppingWaitsForRetiredHolderRemoval holds the turn end of a one-version-older holder in the store, so its
// session is retired at the turn end and its stop starts. On the stop's first signal the fake wakes the session reader
// and waits for release. Even after the pump ends, awaitStopping must wait for the holder to exit and its directory to
// be removed. A subsequent Say starts a new holder in the same directory, which stays and answers it.
func TestAwaitStoppingWaitsForRetiredHolderRemoval(t *testing.T) {
	t.Parallel()
	s, path := openStore(t)
	root := holderRoot(t)
	t.Cleanup(func() { clearHolderDirs(t, root) })
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	first := newDrainManager(t, s, writer, &fakeSink{}, root, holder.WireVersion)
	dir := t.TempDir()
	turn := filepath.Join(dir, "fakeclaude.turn")
	quit := filepath.Join(dir, "fakeclaude.quit")
	turnsFIFO(t, turn)
	turnsFIFO(t, quit)
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: "HOLDQUIT"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	pid := fakePID(t, dir)
	oldDir := holderDir(t, root, id)
	pids := holderPids(t, oldDir)
	first.Close()

	// The hold opens in the test body's defer, which runs before the cleanups that stop the writer it blocks.
	hold := newTurnEndHold(s)
	defer hold.open()
	restartedWriter := NewWriter(WriterConfig{Applier: hold})
	startRun(t, restartedWriter)
	restarted := newDrainManager(t, s, restartedWriter, &fakeSink{}, root, holder.WireVersion+1)
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	old, err := restarted.live(id)
	if err != nil {
		t.Fatalf("session %s is not live after the restart: %v", id, err)
	}

	turnsRelease(t, turn)
	waitUntil(t, engineOf(first, restarted), "the turn end to retire session "+id, func() bool {
		return !slices.Contains(restarted.Live(), id)
	})
	stopped := make(chan error, 1)
	go func() { stopped <- restarted.awaitStopping(t.Context(), id) }()
	hold.open()
	<-old.done
	// Only the QUIT trap opens this FIFO, before writing the line that lets the pump end. A nonblocking open fails
	// immediately if the child exited instead of holding the stop.
	release, err := os.OpenFile(quit, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("old claude did not hold SIGQUIT after its pump ended: %v", err)
	}
	defer func() {
		if err := release.Close(); err != nil {
			t.Errorf("close the SIGQUIT release: %v", err)
		}
	}()
	requireProcessRunning(t, pid)
	requireDirPresent(t, oldDir)
	restarted.mu.Lock()
	stopping := restarted.stopping[id]
	restarted.mu.Unlock()
	if stopping != old {
		t.Fatalf("session %s left the stopping set before its holder exited", id)
	}
	select {
	case <-old.stopped:
		t.Fatalf("session %s signaled stopped before its holder exited", id)
	case err := <-stopped:
		t.Fatalf("awaitStopping returned %v while the old holder's claude still ran", err)
	default:
	}
	if _, err := release.WriteString("release\n"); err != nil {
		t.Fatalf("release the old claude: %v", err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("awaitStopping: %v", err)
	}

	_, err = os.Lstat(oldDir)
	if err == nil {
		t.Fatalf("holder dir %s is still present after awaitStopping, want it removed", oldDir)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat holder dir %s: %v", oldDir, err)
	}
	requireTracked(t, restarted, id, false)
	// The holder gives up its session lock as it exits, so its process may still be ending; the directory, which a new
	// holder takes, is gone already.
	waitHolderEnded(t, pids)
	if !gateProcessGone(pid) {
		t.Fatalf("fake claude %d is still running after awaitStopping, want it ended", pid)
	}

	if err := restarted.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say after the stop: %v", err)
	}
	waitHistory(
		t,
		engineOf(first, restarted),
		path,
		id,
		"the reply to the Say that waited",
		func(h store.EngineHistory) bool {
			return h.State == "done" && hasBlock(t, h, "fake reply 2")
		},
	)
	requireDirPresent(t, oldDir)
	if starts := fakeStarts(t, dir); len(starts) != 2 || !strings.Contains(starts[1], "--resume session_1") {
		t.Fatalf("fake claude starts = %q, want a second with --resume session_1", starts)
	}
}

// turnsRelease releases the process that reads fifo. Opening the fifo for writing returns once it is open to read.
func turnsRelease(t *testing.T, fifo string) {
	t.Helper()
	f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open fifo %s: %v", fifo, err)
	}
	if _, err = f.WriteString("release\n"); err != nil {
		t.Fatalf("write fifo %s: %v", fifo, err)
	}
	if err = f.Close(); err != nil {
		t.Fatalf("close fifo %s: %v", fifo, err)
	}
}

// turnsFIFO makes the fifo at path, which a process reads to wait for its release.
func turnsFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("make fifo %s: %v", path, err)
	}
}

// gateProcessGone reports whether pid has exited: no /proc entry, or a zombie waiting to be reaped.
func gateProcessGone(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	_, after, found := strings.Cut(string(stat), ") ")
	return found && (strings.HasPrefix(after, "Z") || strings.HasPrefix(after, "X"))
}

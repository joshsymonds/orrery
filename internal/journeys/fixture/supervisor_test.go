package fixture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/sdnotify"
)

// helperVar makes the test binary act as one supervised child, so supervisor tests run real processes that signal
// readiness the way orreryd and orrery serve do, without starting either.
const (
	helperVar = "ORRERY_FIXTURE_HELPER"
	fifoVar   = "ORRERY_FIXTURE_FIFO"
	listening = "orrery serve: listening on "
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperVar); mode != "" {
		os.Exit(helper(mode))
	}
	os.Exit(m.Run())
}

// helper is one child. ready sends READY=1 to NOTIFY_SOCKET, as orreryd does. line writes serve's listening line to
// stderr between other output, as serve does. Both then run until SIGTERM. die exits before any readiness. fifo sends
// READY=1, then exits with a failure once the test closes the write end of the FIFO. stubborn sends READY=1. When SIGTERM
// arrives it logs shutdown phases as orreryd does, the last of which never ends, writes one byte to the FIFO and keeps
// running until it is killed.
func helper(mode string) int {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	switch mode {
	case "die":
		return 3
	case "stubborn":
		if sdnotify.Ready(os.Getenv("NOTIFY_SOCKET")) != nil {
			return 4
		}
		<-stop
		logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
		logger.Info("shutdown phase", "phase", "flow", "step", "start")
		logger.Info("shutdown phase", "phase", "flow", "step", "done", "took", time.Millisecond)
		logger.Info("shutdown phase", "phase", "node checks", "step", "start")
		logger.Warn("clean up", "detail", `msg="shutdown phase" phase=private step=start`)
		f, err := os.OpenFile(os.Getenv(fifoVar), os.O_WRONLY, 0)
		if err != nil {
			return 5
		}
		if _, err = f.Write([]byte{1}); err != nil {
			return 5
		}
		if f.Close() != nil {
			return 5
		}
		for {
			<-stop
		}
	case "ready":
		if sdnotify.Ready(os.Getenv("NOTIFY_SOCKET")) != nil {
			return 4
		}
	case "line":
		fmt.Fprintln(os.Stderr, "level=INFO msg=starting")
		fmt.Fprintln(os.Stderr, listening+"127.0.0.1:18181")
		// More than a pipe buffer: a supervisor that stops reading once ready leaves this child unable to exit.
		fmt.Fprintln(os.Stderr, string(bytes.Repeat([]byte("x"), 1<<17)))
	case "fifo":
		if sdnotify.Ready(os.Getenv("NOTIFY_SOCKET")) != nil {
			return 4
		}
		f, err := os.Open(os.Getenv(fifoVar))
		if err != nil {
			return 5
		}
		_, _ = io.Copy(io.Discard, f)
		return 3
	default:
		return 2
	}
	<-stop
	return 0
}

func child(t *testing.T, name, mode string, ready readiness, extra ...string) launch {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append([]string{helperVar + "=" + mode, "PATH=" + os.Getenv("PATH")}, extra...)
	if cover := os.Getenv("GOCOVERDIR"); cover != "" {
		env = append(env, "GOCOVERDIR="+cover)
	}
	return launch{name: name, path: exe, env: env, ready: ready}
}

// recorder is a minimal journeys.Recorder for observing the supervisor's process events.
type recorder struct {
	mu     sync.Mutex
	events []journeys.Event
	wake   chan struct{}
}

func newRecorder() *recorder { return &recorder{wake: make(chan struct{})} }

func (r *recorder) Emit(e journeys.Event) journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Data = bytes.Clone(e.Data)
	e.Seq = uint64(len(r.events)) + 1
	r.events = append(r.events, e)
	close(r.wake)
	r.wake = make(chan struct{})
	return e
}

func (r *recorder) Snapshot() []journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recorder) Await(ctx context.Context, match func(journeys.Event) bool) (journeys.Event, error) {
	for {
		r.mu.Lock()
		i := slices.IndexFunc(r.events, match)
		if i >= 0 {
			e := r.events[i]
			r.mu.Unlock()
			return e, nil
		}
		wake := r.wake
		r.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return journeys.Event{}, ctx.Err()
		}
	}
}

func phase(name, p string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Kind == journeys.Process && e.Name == name && e.Phase == p }
}

func TestSupervisorStartsInOrderOnReadiness(t *testing.T) {
	t.Parallel()
	rec := newRecorder()
	sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
		child(t, "daemon", "ready", readiness{notify: true}),
		child(t, nodeName, "ready", readiness{notify: true}),
		child(t, "serve", "line", readiness{line: listening}),
	})
	if err != nil {
		t.Fatal(err)
	}
	events := rec.Snapshot()
	daemonReady := slices.IndexFunc(events, phase("daemon", "ready"))
	serverFirst := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == "serve" })
	if daemonReady < 0 || serverFirst < daemonReady || !slices.ContainsFunc(events, phase("serve", "ready")) {
		t.Fatalf("readiness out of order or missing: daemon ready at %d, server first at %d", daemonReady, serverFirst)
	}
	if err = (&World{sup: sup}).Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	events = rec.Snapshot()
	if slices.IndexFunc(events, phase(nodeName, "exit")) <= slices.IndexFunc(events, phase("daemon", "exit")) {
		t.Error("controller lost the local member before draining active work")
	}
	for _, name := range []string{"daemon", "serve"} {
		if !slices.ContainsFunc(rec.Snapshot(), phase(name, "exit")) {
			t.Errorf("%s not reaped by close", name)
		}
	}
}

// TestSupervisorCleansUpPartialStart checks that a launch that cannot start or exits before it is ready fails the start
// and stops what had started, leaving nothing running for the caller to close.
func TestSupervisorCleansUpPartialStart(t *testing.T) {
	t.Parallel()
	missing := launch{name: "late", path: filepath.Join(t.TempDir(), "absent"), ready: readiness{notify: true}}
	for name, late := range map[string]launch{
		"missing binary":     missing,
		"dies before notify": child(t, "late", "die", readiness{notify: true}),
		"dies before line":   child(t, "late", "die", readiness{line: listening}),
	} {
		rec := newRecorder()
		sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
			child(t, "first", "ready", readiness{notify: true}), late,
		})
		if err == nil || sup != nil {
			t.Errorf("%s: started with supervisor %v", name, sup)
			continue
		}
		events := rec.Snapshot()
		if !slices.ContainsFunc(events, phase("first", "exit")) {
			t.Errorf("%s: started process left running", name)
		}
		if slices.ContainsFunc(events, phase("late", "ready")) {
			t.Errorf("%s: failed launch reported ready", name)
		}
	}
}

// TestSupervisorOutlivesStartContext checks that the world's processes belong to the world until close, not to the
// context that bounded their start.
func TestSupervisorOutlivesStartContext(t *testing.T) {
	t.Parallel()
	rec := newRecorder()
	ctx, cancel := context.WithCancel(t.Context())
	sup, err := startAll(ctx, rec, t.TempDir(), []launch{child(t, "daemon", "ready", readiness{notify: true})})
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rec.Snapshot(), phase("daemon", "exit")) {
		t.Fatal("daemon ended with its start context")
	}
	if err = sup.close(t.Context()); err != nil {
		t.Fatalf("close after start context ended: %v", err)
	}
}

// TestCloseReportsChildThatDiedEarly checks that a daemon that dies during the run fails close, so a world that lost a
// process cannot report a clean run.
func TestCloseReportsChildThatDiedEarly(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := newRecorder()
	sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
		child(t, "daemon", "fifo", readiness{notify: true}, fifoVar+"="+fifo),
	})
	if err != nil {
		t.Fatal(err)
	}
	release, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = release.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = rec.Await(t.Context(), phase("daemon", "exit")); err != nil {
		t.Fatal(err)
	}
	if err = sup.close(t.Context()); err == nil {
		t.Fatal("close reported a clean run after the daemon died")
	}
}

// TestCloseNamesTheProcessItHadToKill checks that close escalates to SIGKILL once its context ends and fails, and that
// the forced exit is recorded as killed, so the report names the culprit rather than a clean stop or a failure of its
// own. The daemon stops on SIGTERM. The holder ignores it, and the context ends only once the holder has received it.
func TestCloseNamesTheProcessItHadToKill(t *testing.T) {
	t.Parallel()
	fifo := filepath.Join(t.TempDir(), "terminated")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := newRecorder()
	sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
		child(t, "holder", "stubborn", readiness{notify: true}, fifoVar+"="+fifo),
		child(t, "daemon", "ready", readiness{notify: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	terminated := make(chan error, 1)
	go func() {
		f, openErr := os.Open(fifo)
		if openErr == nil {
			_, openErr = io.ReadFull(f, make([]byte, 1))
			openErr = errors.Join(openErr, f.Close())
		}
		cancel()
		terminated <- openErr
	}()

	// go test's -timeout is the hang guard: a close that never escalates stays here.
	closeErr := sup.close(ctx)

	if err = <-terminated; err != nil {
		t.Fatalf("holder did not report SIGTERM: %v", err)
	}
	if closeErr == nil || !strings.Contains(closeErr.Error(), "holder") {
		t.Errorf("close after a forced kill: %v, want a failure naming holder", closeErr)
	}
	for name, want := range map[string]string{"holder": "killed", "daemon": "stopped"} {
		events := rec.Snapshot()
		i := slices.IndexFunc(events, phase(name, "exit"))
		if i < 0 {
			t.Errorf("%s exit not recorded", name)
			continue
		}
		if got := events[i].Outcome; got != want {
			t.Errorf("%s exit outcome %q, want %q", name, got, want)
		}
	}
	var drains []journeys.Event
	for _, e := range rec.Snapshot() {
		if e.Phase == "drain" {
			drains = append(drains, e)
		}
	}
	if len(drains) != 1 || drains[0].Kind != journeys.Cleanup || drains[0].Name != "holder" ||
		drains[0].Outcome != "node checks start" {
		t.Errorf("drain records %+v, want only the shutdown phase holder was killed in", drains)
	}
}

func TestRestartRequiresAStoppedProcessAndKeepsTheOthers(t *testing.T) {
	t.Parallel()
	rec := newRecorder()
	sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
		child(t, "daemon", "ready", readiness{notify: true}),
		child(t, "node", "ready", readiness{notify: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &World{sup: sup}
	defer func() {
		if err := w.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	if w.Restart(t.Context(), "daemon") == nil {
		t.Fatal("duplicate process")
	}
	if err := w.Stop(t.Context(), "daemon"); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rec.Snapshot(), phase("daemon", "exit")) ||
		slices.ContainsFunc(rec.Snapshot(), phase("node", "exit")) {
		t.Fatal("wrong processes stopped")
	}
	if w.Stop(t.Context(), "daemon") == nil {
		t.Fatal("missing process not detected")
	}
	if err := w.Restart(t.Context(), "daemon"); err != nil {
		t.Fatal(err)
	}
	var ready int
	for _, ev := range rec.Snapshot() {
		if phase("daemon", "ready")(ev) {
			ready++
		}
	}
	if ready != 2 {
		t.Errorf("ready generations: %d", ready)
	}
}

func TestCrashDaemonKeepsNodeThroughRestart(t *testing.T) {
	t.Parallel()
	rec := newRecorder()
	sup, err := startAll(t.Context(), rec, t.TempDir(), []launch{
		child(t, "daemon", "ready", readiness{notify: true}),
		child(t, "node", "ready", readiness{notify: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &World{sup: sup}
	defer func() {
		if err := w.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	node := sup.procs[1]
	if err := w.CrashDaemon(); err != nil {
		t.Fatal(err)
	}
	if w.CrashDaemon() == nil {
		t.Fatal("crashed a missing daemon")
	}
	if err := w.Restart(t.Context(), "daemon"); err != nil {
		t.Fatal(err)
	}
	var transitions []string
	for _, event := range rec.Snapshot() {
		switch {
		case phase("daemon", "ready")(event):
			transitions = append(transitions, "ready")
		case phase("daemon", "exit")(event):
			transitions = append(transitions, event.Outcome)
		case phase("node", "exit")(event):
			t.Fatal("node stopped during daemon restart")
		}
	}
	if !slices.Contains(sup.procs, node) || !slices.Equal(transitions, []string{"ready", "killed", "ready"}) {
		t.Fatalf("lost node or wrong daemon transitions: %v", transitions)
	}
}

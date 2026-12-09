package main

import (
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// startStacksArm is the start watch's timer as a test holds it: the delay serve armed the watch for, and the function
// the timer calls once the delay has passed. The test calls fire itself, so no timer runs on the real clock.
type startStacksArm struct {
	delay time.Duration
	fire  func()
}

// startStacksHeld closes reached, then blocks until release closes. It stands for a start held in its reconcile, so the
// stacks a start watch writes must name it.
func startStacksHeld(reached chan<- struct{}, release <-chan struct{}) {
	close(reached)
	<-release
}

// startStacksOptions returns the options of a --sessions orreryd whose start is timed on clock, from the clock's time
// now. Its start watch arms on armed in place of a real timer, so the test fires the timer by calling the arm's fire.
func startStacksOptions(
	t *testing.T, getenv func(string) string, clock *flightClock, armed chan<- startStacksArm,
) options {
	t.Helper()
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", "/bin/sh",
		"--socket", filepath.Join(t.TempDir(), "orreryd.sock"),
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.clock = clock.Now
	opts.started = clock.Now()
	opts.startStacksTimer = func(delay time.Duration, fire func()) func() bool {
		armed <- startStacksArm{delay: delay, fire: fire}
		// The test fires the timer itself, so stopping it always stops it.
		return func() bool { return true }
	}
	return opts
}

// startStacksNotify listens on a notify socket, which serve sends its READY=1 to. It returns the socket's path and the
// listener.
func startStacksNotify(t *testing.T) (string, *net.UnixConn) {
	t.Helper()
	notify := filepath.Join(t.TempDir(), "notify.sock")
	ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: notify, Net: "unixgram"})
	if err != nil {
		t.Fatalf("listen notify socket: %v", err)
	}
	t.Cleanup(func() {
		if err := ready.Close(); err != nil {
			t.Errorf("close notify socket: %v", err)
		}
	})
	return notify, ready
}

// startStacksReadReady waits for the READY=1 that serve sends to ready, and fails the test if ended closes first, which
// means serve returned without sending it.
func startStacksReadReady(t *testing.T, ready *net.UnixConn, ended <-chan struct{}) {
	t.Helper()
	read := make(chan error, 1)
	go func() {
		_, _, err := ready.ReadFromUnix(make([]byte, 64))
		read <- err
	}()
	select {
	case err := <-read:
		if err != nil {
			t.Fatalf("read READY=1: %v", err)
		}
	case <-ended:
		t.Fatal("serve returned before READY=1")
	}
}

// startStacksFiles returns the start stacks files in dir.
func startStacksFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, startStacksPrefix+"*.txt"))
	if err != nil {
		t.Fatalf("glob start stacks: %v", err)
	}
	return files
}

// TestStartStacksAtThresholdWritesOnceWhenNotReady checks that a start whose watch timer fires, with the fake clock
// past flightThreshold and READY not yet signalled, writes its goroutine stacks to exactly one start stacks file in
// the traces directory. The watch logs the file's path, and the stacks name the wait the start is held in. The start
// is held in its reconcile, which moves the clock past the threshold, so the timer fires before READY, and the test
// sends the start on only after the write.
func TestStartStacksAtThresholdWritesOnceWhenNotReady(t *testing.T) {
	getenv, path, traces := flightWiringEnv(t)
	storetest.Seed(t, path)
	clock := newFlightClock()
	armed := make(chan startStacksArm, 1)
	opts := startStacksOptions(t, getenv, clock, armed)
	reached := make(chan struct{})
	release := make(chan struct{})
	opts.holdReconcile = func(context.Context) {
		clock.Advance(flightThreshold)
		startStacksHeld(reached, release)
	}
	notify, ready := startStacksNotify(t)
	opts.notifySocket = notify
	var logs logBuffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.NewTextHandler(&logs, nil)), getenv) }()
	ended, result := waittest.Closed(served)

	arm := <-armed
	if arm.delay != flightThreshold {
		t.Fatalf("start watch armed for %v, want flightThreshold %v", arm.delay, flightThreshold)
	}
	select {
	case <-reached:
	case <-ended:
		t.Fatal("serve returned before the start was held")
	}

	arm.fire()
	files := startStacksFiles(t, traces)
	if len(files) != 1 {
		t.Fatalf("start stacks files = %v, want exactly one", files)
	}
	stacks, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read start stacks: %v", err)
	}
	if !strings.Contains(string(stacks), "startStacksHeld") {
		t.Errorf("stacks do not name the held wait startStacksHeld:\n%s", stacks)
	}
	if !strings.Contains(logs.String(), "path="+files[0]) {
		t.Errorf("logs = %q, want the stacks file's path %s", logs.String(), files[0])
	}

	close(release)
	startStacksReadReady(t, ready, ended)
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if got := startStacksFiles(t, traces); len(got) != 1 {
		t.Errorf("start stacks files after READY = %v, want still exactly one", got)
	}
}

// TestStartStacksAtThresholdNoneWhenReadyFirst checks that a start whose READY is signalled before its watch timer
// fires writes no stacks. The test reads READY=1 from the notify socket first, then fires the timer with the fake clock
// past flightThreshold, and the traces directory must hold no start stacks file and the log no stacks line.
func TestStartStacksAtThresholdNoneWhenReadyFirst(t *testing.T) {
	getenv, path, traces := flightWiringEnv(t)
	storetest.Seed(t, path)
	clock := newFlightClock()
	armed := make(chan startStacksArm, 1)
	opts := startStacksOptions(t, getenv, clock, armed)
	notify, ready := startStacksNotify(t)
	opts.notifySocket = notify
	var logs logBuffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- serve(ctx, opts, slog.New(slog.NewTextHandler(&logs, nil)), getenv) }()
	ended, result := waittest.Closed(served)

	arm := <-armed
	startStacksReadReady(t, ready, ended)
	clock.Advance(flightThreshold)
	arm.fire()
	if files := startStacksFiles(t, traces); len(files) != 0 {
		t.Errorf("start stacks files = %v, want none when READY came first", files)
	}
	if strings.Contains(logs.String(), startStacksMsg) {
		t.Errorf("logs = %q, want no stacks line when READY came first", logs.String())
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("serve: %v", err)
	}
}

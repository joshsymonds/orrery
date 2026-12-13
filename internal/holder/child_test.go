package holder

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	// childTestCap is one block of the flood. One pending block fits even a one-page pipe.
	childTestCap = 4096
	// childTestRead is the buffer the spool is read back through.
	childTestRead = 1024
	// childTestGrace is the grace a test gives the child on the fake clock.
	childTestGrace = 3 * time.Second
	// childSettle is the accept deadline in TestProcessStopAfterTheExitFrameStopsNothing.
	childSettle = 200 * time.Millisecond
	// childDrainCap is far below the output of one DIE turn.
	childDrainCap = 1024

	childReplyOne    = "fake reply 1"
	childStallingOne = "fake stalling 1"
	childDyingOne    = "fake dying 1"
	childDiedStderr  = "fake died\n"
	childDiedCode    = 3
	childSignalQuit  = "quit"
	childSignalTerm  = "terminated"
	childSignalKill  = "killed"
)

// fakeClaudePath is the absolute path of the fake claude that the engine host tests share.
func fakeClaudePath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "enginehost", "testdata", "fakeclaude.sh"))
	if err != nil {
		t.Fatalf("resolve fakeclaude.sh: %v", err)
	}
	return path
}

// startFakeChild starts the fake claude in a fresh working directory, spooling its stdout into spool.
func startFakeChild(t *testing.T, spool *Spool, cfg ChildConfig) *Child {
	t.Helper()
	cfg.Path = fakeClaudePath(t)
	cfg.Dir = t.TempDir()
	return startChildUnderCleanup(t, spool, cfg)
}

// startChildUnderCleanup starts the child cfg describes, spooling its stdout into spool. The test's cleanup stops it,
// advances a fake clock past any grace, and waits for it to be reaped, so no child outlives the test.
func startChildUnderCleanup(t *testing.T, spool *Spool, cfg ChildConfig) *Child {
	t.Helper()
	child, err := StartChild(cfg, spool)
	if err != nil {
		t.Fatalf("StartChild: %v", err)
	}
	t.Cleanup(func() {
		child.Stop()
		if fake, ok := cfg.Clock.(*fakeClock); ok {
			passGraces(fake, child.Done())
		}
		<-child.Done()
	})
	return child
}

// passGraces advances clock past each grace a stop arms, in turn, until done closes. A stop arms its next grace only
// once the signal before it is sent, so each advance waits for a timer to be armed first.
func passGraces(clock *fakeClock, done <-chan struct{}) {
	for clock.waitArmedOr(1, done) {
		clock.Advance(time.Hour)
	}
}

// startQuitProofFake is startFakeChild for a fake claude that ignores SIGQUIT as well as SIGTERM. The shell ignores QUIT
// and execs the fake, which keeps the ignored disposition, so a stop's QUIT passes it by and only SIGTERM and SIGKILL
// end it.
func startQuitProofFake(t *testing.T, spool *Spool, cfg ChildConfig) *Child {
	t.Helper()
	cfg.Path = shPath(t)
	cfg.Args = []string{"-c", `trap '' QUIT; exec "$0"`, fakeClaudePath(t)}
	cfg.Dir = t.TempDir()
	return startChildUnderCleanup(t, spool, cfg)
}

// mkFifo makes a named pipe at path and returns path.
func mkFifo(t *testing.T, path string) string {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", path, err)
	}
	return path
}

// awaitFifo opens the named pipe at path for reading. The open returns once a child opens the pipe for writing, which
// a child does only at the point its script means it to, so the child is there when this returns. It has no deadline of
// its own.
func awaitFifo(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

// childPrompt sends the fake claude a user prompt carrying word, which selects the fake's turn.
func childPrompt(t *testing.T, child *Child, word string) {
	t.Helper()
	if err := child.Write([]byte(`{"type":"user","text":"` + word + `"}` + "\n")); err != nil {
		t.Fatalf("Write prompt %s: %v", word, err)
	}
}

// childSpooled returns every byte the spool holds, from its first retained offset to its end.
func childSpooled(t *testing.T, spool *Spool) []byte {
	t.Helper()
	var out bytes.Buffer
	buf := make([]byte, childTestRead)
	for off := spool.Start(); off < spool.End(); {
		n, err := spool.ReadAt(buf, off)
		if err != nil {
			t.Fatalf("ReadAt(%d): %v", off, err)
		}
		out.Write(buf[:n])
		off += int64(n)
	}
	return out.Bytes()
}

// awaitChildSpool waits until ready reports true; what names the state it waits for. The change channel is taken
// before ready runs, so no change between the two checks is missed. The wait has no deadline: the child's pace is the
// machine's, and the test binary's timeout ends a wait that never ends.
func awaitChildSpool(t *testing.T, spool *Spool, _ string, ready func() bool) {
	t.Helper()
	for {
		changed := spool.Changed()
		if ready() {
			return
		}
		<-changed
	}
}

// awaitChildDone waits for the child to be reaped and its stdout spooled. It has no deadline of its own.
func awaitChildDone(t *testing.T, child *Child) {
	t.Helper()
	<-child.Done()
}

// requireChildGroupGone fails the test when any process of process group pgid is still alive.
func requireChildGroupGone(t *testing.T, pgid int) {
	t.Helper()
	if processGroupLive(t, pgid) {
		t.Fatalf("process group %d still has a live process", pgid)
	}
}

// procStat returns the state letter and the process group of pid from /proc/<pid>/stat, and false when pid has no
// entry there or is reaped while it is read.
func procStat(t *testing.T, pid int) (byte, int, bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	// A process reaped between the open and the read fails the read with ESRCH; it is gone all the same.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return 0, 0, false
	}
	if err != nil {
		t.Fatalf("read /proc/%d/stat: %v", pid, err)
	}
	// The command name is parenthesised and may hold spaces or parentheses, so the fields start after the last ')'.
	fields := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:]))
	if len(fields) < 3 {
		t.Fatalf("/proc/%d/stat has too few fields: %q", pid, raw)
	}
	pgrp, err := strconv.Atoi(fields[2])
	if err != nil {
		t.Fatalf("/proc/%d/stat pgrp %q: %v", pid, fields[2], err)
	}
	return fields[0][0], pgrp, true
}

// processLive reports whether pid is a process that has not died. A process that has died but whose parent has not
// reaped it is a zombie: kill(pid, 0) still succeeds for it, and dash, unlike bash, leaves a child the group signal
// ended unreaped while it waits on a read. A zombie counts as dead. Off Linux there is no /proc, and kill(pid, 0) alone
// decides.
func processLive(t *testing.T, pid int) bool {
	t.Helper()
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	state, _, ok := procStat(t, pid)
	return ok && state != 'Z'
}

// processGroupLive reports whether process group pgid has a process that has not died, counting zombies as dead as
// processLive does.
func processGroupLive(t *testing.T, pgid int) bool {
	t.Helper()
	if errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc: %v", err)
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		state, pgrp, ok := procStat(t, pid)
		if ok && pgrp == pgid && state != 'Z' {
			return true
		}
	}
	return false
}

// readChildPid returns the pid that a test's shell wrote to the file name.
func readChildPid(t *testing.T, name string) int {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse the pid in %s: %v", name, err)
	}
	return pid
}

// awaitPidGone waits until process pid no longer exists; its last argument names the process. It has no deadline of
// its own.
func awaitPidGone(t *testing.T, pid int, _ string) {
	t.Helper()
	awaitExit(t, pid)
	if processLive(t, pid) {
		t.Fatalf("process %d is live after its pidfd reported it exited", pid)
	}
}

// floodToCap fills the spool one cap per ack, leaving a final block in the pipe. The shell opens the FIFO only after
// the entire write has finished: it can run its QUIT trap without a blocked writer keeping it from exiting.
func floodToCap(t *testing.T, spool *Spool, caps int64) (*Child, []byte) {
	t.Helper()
	cappedEnd := caps * childTestCap
	data := spoolBytes(0, cappedEnd+childTestCap)
	// spoolBytes repeats every 256 bytes. Distinguish the pending block from a replay of the previous one.
	copy(data[cappedEnd:], "pending block")
	dir := t.TempDir()
	written := mkFifo(t, filepath.Join(dir, "written"))
	script := `trap 'exit 0' QUIT; cat "$1" || exit 1; : >"$2"; read -r line; exit 1`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path:  shPath(t),
		Args:  []string{"-c", script, "sh", newStdoutFile(t, data), written},
		Dir:   dir,
		Clock: newFakeClock(),
	})
	for end := int64(childTestCap); end <= cappedEnd; end += childTestCap {
		awaitChildSpool(t, spool, "its cap", func() bool { return spool.End() >= end })
		if got := spool.End(); got != end {
			t.Fatalf("spool grew to %d bytes, want it capped at %d", got, end)
		}
		if end < cappedEnd {
			mustAck(t, spool, end, 0)
		}
	}
	changed := spool.Changed()
	awaitFifo(t, written)
	assertOpen(t, changed, "spool while capped with a pending block")
	assertOpen(t, child.Done(), "child that is capped")
	if got := childSpooled(t, spool); !bytes.Equal(got, data[:cappedEnd]) {
		t.Fatalf("capped spool holds %d bytes, want the first %d bytes of the flood", len(got), cappedEnd)
	}
	return child, data
}

func TestChildPromptReplyLandsInSpool(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{})
	child := startFakeChild(t, spool, ChildConfig{})
	childPrompt(t, child, "hello")
	awaitChildSpool(t, spool, "the reply", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte(childReplyOne))
	})
}

func TestChildDeathGivesExitRecordWithStdoutEnd(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{})
	child := startFakeChild(t, spool, ChildConfig{})
	childPrompt(t, child, "DIE")
	awaitChildDone(t, child)
	exit := child.Exit(ReasonExited)
	if exit.Reason != ReasonExited {
		t.Errorf("Reason = %q, want %q", exit.Reason, ReasonExited)
	}
	if exit.Code != childDiedCode || exit.Signal != "" {
		t.Errorf("Code, Signal = %d, %q; want %d, empty", exit.Code, exit.Signal, childDiedCode)
	}
	if exit.Stderr != childDiedStderr {
		t.Errorf("Stderr = %q, want %q", exit.Stderr, childDiedStderr)
	}
	if exit.StdoutEnd != spool.End() {
		t.Errorf("StdoutEnd = %d, want the spool's End %d", exit.StdoutEnd, spool.End())
	}
	if !bytes.Contains(childSpooled(t, spool), []byte(childDyingOne)) {
		t.Errorf("spool does not hold the output the child wrote before it died")
	}
}

func TestChildExitStderrIsTheTailAsWritten(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{})
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: shPath(t),
		Args: []string{"-c", "printf 'first\\nsecond\\n' >&2"},
		Dir:  t.TempDir(),
	})
	awaitChildDone(t, child)
	exit := child.Exit(ReasonExited)
	if want := "first\nsecond\n"; exit.Stderr != want {
		t.Errorf("Stderr = %q, want %q", exit.Stderr, want)
	}
}

func TestStderrWithKeepsTheTailAndPutsAFaultOnItsOwnLine(t *testing.T) {
	t.Parallel()

	fault := errors.New("holder fault")
	for _, tc := range []struct {
		name string
		tail string
		err  error
		want string
	}{
		{name: "no fault keeps the tail", tail: "first\nsecond\n", want: "first\nsecond\n"},
		{name: "no fault keeps blank lines", tail: "first\n\n", want: "first\n\n"},
		{name: "no fault and no tail", tail: "", want: ""},
		{name: "fault with an empty tail", tail: "", err: fault, want: "holder fault"},
		{name: "fault after an unterminated tail", tail: "first", err: fault, want: "first\nholder fault"},
		{name: "fault after a terminated tail", tail: "first\n", err: fault, want: "first\nholder fault"},
		{name: "fault after blank lines", tail: "first\n\n", err: fault, want: "first\n\nholder fault"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := stderrWith(tc.tail, tc.err); got != tc.want {
				t.Errorf("stderrWith(%q, %v) = %q, want %q", tc.tail, tc.err, got, tc.want)
			}
		})
	}
}

func TestChildStopEndsItsProcessGroup(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	child := startFakeChild(t, spool, ChildConfig{Clock: clock})
	childPrompt(t, child, "STALL")
	awaitChildSpool(t, spool, "the stalled block", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte(childStallingOne))
	})
	child.Stop()
	child.Stop()
	// The fake claude ends on the stop's QUIT with status 0, so no grace is passed on the clock.
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Code != 0 || exit.Signal != "" {
		t.Errorf("Code, Signal = %d, %q; want 0 and no signal, as the fake ends on QUIT", exit.Code, exit.Signal)
	}
	requireChildGroupGone(t, child.Pid())
}

func TestChildStopSignalsWholeGroup(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	dir := t.TempDir()
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	// The shell backgrounds two sleeps in the child's group. The first keeps the default SIGTERM, so SIGTERM to the
	// group ends it. The second is forked after the shell ignores SIGTERM, so only SIGKILL to the group ends it. The
	// shell and the sleeps ignore SIGQUIT, so the stop's QUIT ends none of them, and the fake ignores SIGTERM too, so the
	// leader survives until the second grace passes.
	script := `sleep 1000 & echo $! > sleep.pid; trap '' QUIT TERM; (exec sleep 1000) & echo $! > proof.pid; exec "$0"`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path:  sh,
		Args:  []string{"-c", script, fakeClaudePath(t)},
		Dir:   dir,
		Grace: childTestGrace,
		Clock: clock,
	})
	childPrompt(t, child, "TERMPROOF")
	awaitChildSpool(t, spool, "the stalled block", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte(childStallingOne))
	})
	sleepPid := readChildPid(t, filepath.Join(dir, "sleep.pid"))
	proofPid := readChildPid(t, filepath.Join(dir, "proof.pid"))
	child.Stop()
	clock.waitArmed(t, 1)
	if !processLive(t, sleepPid) || !processLive(t, proofPid) {
		t.Fatalf("a process of the group ended on QUIT, want all alive until the first grace passes")
	}
	clock.Advance(childTestGrace)
	awaitPidGone(t, sleepPid, "background sleep in the child's group")
	assertOpen(t, child.Done(), "child whose SIGTERM-proof leader is still running")
	if !processLive(t, proofPid) {
		t.Fatalf("SIGTERM-proof sleep %d gone before the second grace passed", proofPid)
	}
	clock.waitArmed(t, 1)
	clock.Advance(childTestGrace)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Signal != childSignalKill || exit.Code != -1 {
		t.Errorf("Code, Signal = %d, %q; want -1, %q", exit.Code, exit.Signal, childSignalKill)
	}
}

func TestChildStopSurvivesSIGTERMUntilGraceThenKills(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	child := startQuitProofFake(t, spool, ChildConfig{Grace: childTestGrace, Clock: clock})
	childPrompt(t, child, "TERMPROOF")
	awaitChildSpool(t, spool, "the stalled block", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte(childStallingOne))
	})
	child.Stop()
	clock.waitArmed(t, 1)
	clock.Advance(childTestGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "child that ignores QUIT before its grace passes")
	clock.Advance(time.Nanosecond)
	// SIGTERM is sent once the first grace has passed, and the second grace is armed only after it is.
	clock.waitArmed(t, 1)
	clock.Advance(childTestGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "child that ignores SIGTERM before its second grace passes")
	clock.Advance(time.Nanosecond)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Signal != childSignalKill || exit.Code != -1 {
		t.Errorf("Code, Signal = %d, %q; want -1, %q", exit.Code, exit.Signal, childSignalKill)
	}
}

func TestChildDefaultGraceAndClockKillAfterDefaultGrace(t *testing.T) {
	t.Parallel()

	// A child started with no grace and no clock times its grace on the system clock and waits DefaultGrace.
	defaultSpool, _ := newTestSpool(t, SpoolConfig{})
	defaulted := startFakeChild(t, defaultSpool, ChildConfig{})
	if defaulted.grace != DefaultGrace {
		t.Errorf("grace with none set = %v, want DefaultGrace %v", defaulted.grace, DefaultGrace)
	}
	if _, ok := defaulted.clock.(SystemClock); !ok {
		t.Errorf("clock with none set = %T, want SystemClock", defaulted.clock)
	}

	// Each grace of the stop is the default one, on a fake clock so the test does not wait them out too: SIGTERM follows
	// the QUIT once DefaultGrace has passed, and SIGKILL follows the SIGTERM once DefaultGrace has passed again.
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	child := startQuitProofFake(t, spool, ChildConfig{Clock: clock})
	childPrompt(t, child, "TERMPROOF")
	awaitChildSpool(t, spool, "the stalled block", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte(childStallingOne))
	})
	child.Stop()
	clock.waitArmed(t, 1)
	clock.Advance(DefaultGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "child that ignores QUIT before DefaultGrace passes")
	clock.Advance(time.Nanosecond)
	clock.waitArmed(t, 1)
	clock.Advance(DefaultGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "child that ignores SIGTERM before the second DefaultGrace passes")
	clock.Advance(time.Nanosecond)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Signal != childSignalKill {
		t.Errorf("Signal = %q, want %q", exit.Signal, childSignalKill)
	}
}

func TestChildFloodStopsAtCapUntilAck(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{CapBytes: childTestCap})
	// Run through more than a typical pipeful, then release the pending block with one last ack.
	const caps = 32
	child, data := floodToCap(t, spool, caps)
	mustAck(t, spool, caps*childTestCap, 0)
	awaitChildSpool(t, spool, "the final block after the ack", func() bool {
		return spool.End() >= int64(len(data))
	})
	if got := childSpooled(t, spool); !bytes.Equal(got, data) {
		t.Fatalf("spool after ack holds %d bytes, want all %d bytes of the flood", len(got), len(data))
	}
	assertOpen(t, child.Done(), "child after the ack")
	child.Stop()
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.StdoutEnd != spool.End() {
		t.Errorf("StdoutEnd = %d, want the spool's End %d", exit.StdoutEnd, spool.End())
	}
}

func TestChildCappedDeathSpoolsWholeStdout(t *testing.T) {
	t.Parallel()

	// The cap is far below one DIE turn, so the child exits with most of its output still in the pipe.
	capped, _ := newTestSpool(t, SpoolConfig{CapBytes: childDrainCap})
	dying := startFakeChild(t, capped, ChildConfig{})
	childPrompt(t, dying, "DIE")
	awaitChildDone(t, dying)

	uncapped, _ := newTestSpool(t, SpoolConfig{})
	free := startFakeChild(t, uncapped, ChildConfig{})
	childPrompt(t, free, "DIE")
	awaitChildDone(t, free)

	got := childSpooled(t, capped)
	trimmed := bytes.TrimSuffix(got, []byte("\n"))
	lastLine := trimmed[bytes.LastIndexByte(trimmed, '\n')+1:]
	if !bytes.Contains(lastLine, []byte(childDyingOne)) {
		t.Fatalf("capped spool ends with %q, want the DIE turn's last stdout line holding %q", lastLine, childDyingOne)
	}
	if want := childSpooled(t, uncapped); !bytes.Equal(got, want) {
		t.Fatalf("capped spool holds %d bytes, want the %d bytes an uncapped run spools", len(got), len(want))
	}
}

func TestChildStdoutHolderOutlivingChildIsReadToEOF(t *testing.T) {
	t.Parallel()

	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	// The leader writes 4 KiB past a 1 KiB cap and exits. A setsid grandchild outside the group keeps the stdout pipe
	// open and writes once more after the leader is reaped. Only a read on to EOF spools that last write. The leader
	// writes only once the grandchild has made the marker file, which it does after setsid has moved it out of the
	// group, so the group's SIGKILL at the leader's reaping cannot end the grandchild before its write.
	spool, _ := newTestSpool(t, SpoolConfig{CapBytes: childDrainCap})
	script := "setsid sh -c ': > out-of-group; sleep 0.5; echo late' 2>/dev/null & " +
		"while [ ! -e out-of-group ]; do sleep 0.01; done; head -c 4096 /dev/zero"
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh,
		Args: []string{"-c", script},
		Dir:  t.TempDir(),
	})
	awaitChildDone(t, child)
	const late = "late\n"
	if end, want := spool.End(), int64(4096+len(late)); end != want {
		t.Fatalf("spool holds %d bytes once Done closes, want %d: the stdout holder's last write was lost", end, want)
	}
	if got := childSpooled(t, spool); !bytes.HasSuffix(got, []byte(late)) {
		t.Fatalf("spool ends with %q, want %q", got[max(0, len(got)-16):], late)
	}
}

func TestChildStopWhileCappedClosesDoneWithRestSpooled(t *testing.T) {
	t.Parallel()

	spool, _ := newTestSpool(t, SpoolConfig{CapBytes: childTestCap})
	child, data := floodToCap(t, spool, 1)
	// No ack and no grace: QUIT alone must end the child and release the pending block.
	child.Stop()
	awaitChildDone(t, child)
	if got := childSpooled(t, spool); !bytes.Equal(got, data) {
		t.Errorf("spool after Stop holds %d bytes, want all %d bytes including the pending block", len(got), len(data))
	}
	exit := child.Exit(ReasonStopped)
	if exit.Code != 0 || exit.Signal != "" || exit.Stderr != "" {
		t.Errorf("Code, Signal, Stderr = %d, %q, %q; want a clean QUIT trap exit", exit.Code, exit.Signal, exit.Stderr)
	}
	if exit.StdoutEnd != spool.End() {
		t.Errorf("StdoutEnd = %d, want the spool's End %d", exit.StdoutEnd, spool.End())
	}
}

// TestStopQuitReachesGroupFirst: a stop sends QUIT to the child's group first, and TERM comes only once one grace has
// passed on the clock. The child prints on each signal, so its output shows the order.
func TestStopQuitReachesGroupFirst(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	// The leader blocks in the wait builtin on a background sleep, so a trapped signal runs its trap at once. The sleep
	// ignores QUIT, as every background command does, and the TERM trap kills it before the leader exits.
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap 'echo quit seen' QUIT; trap 'echo term seen; kill $s; exit 0' TERM; echo ready; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh, Args: []string{"-c", script}, Dir: t.TempDir(), Grace: childTestGrace, Clock: clock,
	})
	awaitChildSpool(t, spool, "the ready line", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte("ready\n"))
	})
	child.Stop()
	awaitChildSpool(t, spool, "the line the QUIT trap prints", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte("quit seen\n"))
	})
	clock.waitArmed(t, 1)
	assertOpen(t, child.Done(), "child that got QUIT before its grace passes")
	clock.Advance(childTestGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "child before its grace passes")
	clock.Advance(time.Nanosecond)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Code != 0 || exit.Signal != "" {
		t.Errorf("Code, Signal = %d, %q; want 0, empty: the TERM trap exits 0", exit.Code, exit.Signal)
	}
	out := string(childSpooled(t, spool))
	quit, term := strings.Index(out, "quit seen\n"), strings.Index(out, "term seen\n")
	if quit < 0 || term < quit {
		t.Errorf("child's output = %q, want quit seen before term seen", out)
	}
}

// signalRecorder records each signal a stop sends to a child's group, in order, and then sends it as syscall.Kill does.
// It is the kill seam of a child in the tests.
type signalRecorder struct {
	mu   sync.Mutex
	sent []syscall.Signal
}

// kill records sig, then sends it to the process group pgid.
func (r *signalRecorder) kill(pgid int, sig syscall.Signal) error {
	r.mu.Lock()
	r.sent = append(r.sent, sig)
	r.mu.Unlock()
	return syscall.Kill(pgid, sig)
}

// signals returns the signals recorded so far, in the order they were sent.
func (r *signalRecorder) signals() []syscall.Signal {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

// TestStopQuitSkipsTermAndKillOnceChildIsReaped: a child that ends on QUIT is reaped by that signal alone, so the stop
// sends no TERM or KILL. The recorder shows exactly the signals sent, which must be QUIT only, and the graces the stop
// armed are passed on the clock until its escalation ends, so a TERM or KILL the stop wrongly sent would be recorded.
// The exit record is the one the QUIT trap made, with no signal and no fault. The leader's background sleep is ended by
// the holder's process layer once the leader is reaped, so the test does not look at it.
func TestStopQuitSkipsTermAndKillOnceChildIsReaped(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	rec := &signalRecorder{}
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap 'exit 0' QUIT; echo ready; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh, Args: []string{"-c", script}, Dir: t.TempDir(), Grace: childTestGrace, Clock: clock, kill: rec.kill,
	})
	awaitChildSpool(t, spool, "the ready line", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte("ready\n"))
	})
	child.Stop()
	awaitChildDone(t, child)
	passGraces(clock, child.escalated)
	if got := rec.signals(); !slices.Equal(got, []syscall.Signal{syscall.SIGQUIT}) {
		t.Errorf("signals sent = %v, want [SIGQUIT]: the QUIT trap reaps the child, so no TERM or KILL follows", got)
	}
	exit := child.Exit(ReasonStopped)
	if exit.Code != 0 || exit.Signal != "" || exit.Stderr != "" {
		t.Errorf(
			"Code, Signal, Stderr = %d, %q, %q; want 0, empty, empty: the QUIT trap exits 0 and nothing after it faults",
			exit.Code,
			exit.Signal,
			exit.Stderr,
		)
	}
}

// TestStopQuitSkipsKillOnceTermReaps: a child that ignores QUIT and ends on TERM is reaped by the TERM that follows one
// grace, so the stop sends no KILL. The recorder shows QUIT, then TERM once the grace has passed, and no further signal
// once the escalation has ended after more graces.
func TestStopQuitSkipsKillOnceTermReaps(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	rec := &signalRecorder{}
	// The shell ignores QUIT, and so does its background sleep, so the stop's QUIT ends neither. Nothing traps TERM, so
	// the group's TERM ends the shell, which is reaped by it.
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap '' QUIT; echo ready; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh, Args: []string{"-c", script}, Dir: t.TempDir(), Grace: childTestGrace, Clock: clock, kill: rec.kill,
	})
	awaitChildSpool(t, spool, "the ready line", func() bool {
		return bytes.Contains(childSpooled(t, spool), []byte("ready\n"))
	})
	child.Stop()
	clock.waitArmed(t, 1)
	if got := rec.signals(); !slices.Equal(got, []syscall.Signal{syscall.SIGQUIT}) {
		t.Fatalf("signals sent before the grace passes = %v, want [SIGQUIT]", got)
	}
	clock.Advance(childTestGrace)
	awaitChildDone(t, child)
	want := []syscall.Signal{syscall.SIGQUIT, syscall.SIGTERM}
	if got := rec.signals(); !slices.Equal(got, want) {
		t.Errorf("signals sent once the child is reaped = %v, want %v", got, want)
	}
	passGraces(clock, child.escalated)
	if got := rec.signals(); !slices.Equal(got, want) {
		t.Errorf(
			"signals sent after the escalation ends = %v, want %v: the TERM reaps the child, so no KILL follows",
			got,
			want,
		)
	}
	exit := child.Exit(ReasonStopped)
	if exit.Signal != childSignalTerm || exit.Code != -1 {
		t.Errorf("Code, Signal = %d, %q; want -1, %q", exit.Code, exit.Signal, childSignalTerm)
	}
}

// TestStopQuitLimitStopsInSameOrder: a gate that reaches its limit is stopped as Stop stops it, with QUIT first and TERM
// only once one grace has passed on the clock. The limit is reached when the child opens its limit FIFO for writing, and
// the child opens it only after it has set its traps.
func TestStopQuitLimitStopsInSameOrder(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	dir := t.TempDir()
	limit := mkFifo(t, filepath.Join(dir, "limit"))
	quitSeen := mkFifo(t, filepath.Join(dir, "quit"))
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	// The QUIT trap opens the quit FIFO after its print, so the test sends TERM only once the child has run that trap.
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap 'echo "quit seen"; : >"$2"' QUIT; trap 'echo term seen; kill $s; exit 0' TERM; : >"$1"; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path:            sh,
		Args:            []string{"-c", script, "sh", limit, quitSeen},
		Dir:             dir,
		GateLimit:       gateTestLimit,
		GateLimitSignal: limit,
		Grace:           childTestGrace,
		Clock:           clock,
	})
	clock.waitArmed(t, 1)
	awaitFifo(t, quitSeen)
	assertOpen(t, child.Done(), "gate child that reached its limit before its grace passes")
	clock.Advance(childTestGrace - time.Nanosecond)
	assertOpen(t, child.Done(), "gate child before its grace passes")
	clock.Advance(time.Nanosecond)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Reason != ReasonLimit || exit.Code != 0 || exit.Signal != "" {
		t.Errorf("Reason, Code, Signal = %q, %d, %q; want %q, 0, empty: the TERM trap exits 0",
			exit.Reason, exit.Code, exit.Signal, ReasonLimit)
	}
	quit, term := strings.Index(exit.Stdout, "quit seen\n"), strings.Index(exit.Stdout, "term seen\n")
	if quit < 0 || term < quit {
		t.Errorf("Stdout = %q, want quit seen before term seen", exit.Stdout)
	}
}

// TestQuitThenTermKeepsWhatTheChildWritesAfterQuit: a gate child that prints on QUIT and ends by itself keeps what it
// printed in its exit record's tail and key lines.
func TestQuitThenTermKeepsWhatTheChildWritesAfterQuit(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	dir := t.TempDir()
	ready := mkFifo(t, filepath.Join(dir, "ready"))
	spool, _ := newTestSpool(t, SpoolConfig{})
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap 'echo "--- FAIL: TestDumped (0.01s)"; echo dumped; kill $s; exit 3' QUIT; : >"$1"; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh, Args: []string{"-c", script, "sh", ready}, Dir: dir,
		GateLimit: gateTestLimit, Grace: childTestGrace, Clock: newFakeClock(),
	})
	awaitFifo(t, ready)
	child.Stop()
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Code != 3 || exit.Signal != "" {
		t.Errorf("Code, Signal = %d, %q; want 3, empty: the QUIT trap exits 3", exit.Code, exit.Signal)
	}
	if want := "--- FAIL: TestDumped (0.01s)\ndumped\n"; !strings.HasSuffix(exit.Stdout, want) {
		t.Errorf("Stdout = %q, want it to end with %q", exit.Stdout, want)
	}
	if want := "--- FAIL: TestDumped (0.01s)"; !slices.Contains(exit.KeyLines, want) {
		t.Errorf("KeyLines = %q, want it to hold %q", exit.KeyLines, want)
	}
}

// TestQuitThenTermKeepsWhatTheChildWritesBeforeTerm: a gate child that prints on QUIT and runs on keeps what it printed
// in its exit record's tail when TERM ends it once one grace has passed. The test sends TERM only after the child has
// opened its second FIFO, which it does after its print.
func TestQuitThenTermKeepsWhatTheChildWritesBeforeTerm(t *testing.T) {
	t.Parallel()

	sh := shPath(t)
	dir := t.TempDir()
	ready := mkFifo(t, filepath.Join(dir, "ready"))
	dumped := mkFifo(t, filepath.Join(dir, "dumped"))
	spool, _ := newTestSpool(t, SpoolConfig{})
	clock := newFakeClock()
	// The loop keeps the child running after QUIT, so only TERM ends it.
	script := `sleep 1000 >/dev/null 2>&1 & s=$!; trap 'echo dumped; : >"$2"' QUIT; : >"$1"; while :; do wait $s; done`
	child := startChildUnderCleanup(t, spool, ChildConfig{
		Path: sh, Args: []string{"-c", script, "sh", ready, dumped}, Dir: dir,
		GateLimit: gateTestLimit, Grace: childTestGrace, Clock: clock,
	})
	awaitFifo(t, ready)
	child.Stop()
	awaitFifo(t, dumped)
	// The gate limit's timer and the stop's grace are armed.
	clock.waitArmed(t, 2)
	clock.Advance(childTestGrace)
	awaitChildDone(t, child)
	exit := child.Exit(ReasonStopped)
	if exit.Signal != childSignalTerm || exit.Code != -1 {
		t.Errorf("Code, Signal = %d, %q; want -1, %q", exit.Code, exit.Signal, childSignalTerm)
	}
	if !strings.Contains(exit.Stdout, "dumped\n") {
		t.Errorf("Stdout = %q, want the dump written on QUIT", exit.Stdout)
	}
}

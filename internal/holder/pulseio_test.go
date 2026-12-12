package holder

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// ioPath returns the path of the io file of process pid under the holder's procfs.
func (h *pulseHolder) ioPath(pid int) string {
	return filepath.Join(h.procfs, strconv.Itoa(pid), "io")
}

// fakeIOFormat is the text of a fake io file, with rchar and wchar set and the other counts zero.
const fakeIOFormat = "rchar: %d\nwchar: %d\nsyscr: 0\nsyscw: 0\nread_bytes: 0\nwrite_bytes: 0\n" +
	"cancelled_write_bytes: 0\n"

// setIO writes the io file of process pid under the holder's procfs, with the bytes it has read and written.
func (h *pulseHolder) setIO(t *testing.T, pid int, rchar, wchar int64) {
	t.Helper()
	body := fmt.Sprintf(fakeIOFormat, rchar, wchar)
	if err := os.RemoveAll(h.ioPath(pid)); err != nil {
		t.Fatalf("clear the io file of process %d: %v", pid, err)
	}
	if err := os.WriteFile(h.ioPath(pid), []byte(body), 0o600); err != nil {
		t.Fatalf("write the fake io file of process %d: %v", pid, err)
	}
}

// setIOUnreadable makes the io file of process pid under the holder's procfs unreadable. The file is a directory, and a
// read of a directory fails.
func (h *pulseHolder) setIOUnreadable(t *testing.T, pid int) {
	t.Helper()
	if err := os.RemoveAll(h.ioPath(pid)); err != nil {
		t.Fatalf("clear the io file of process %d: %v", pid, err)
	}
	if err := os.Mkdir(h.ioPath(pid), 0o700); err != nil {
		t.Fatalf("make the unreadable io file of process %d: %v", pid, err)
	}
}

// TestPulseBytesSocketReadMakesProgress checks that a run which moves bytes makes progress with no CPU time and no
// output: its child reads 2 MiB between two samples, so its byte total rises by a MiB and the stall ends. rchar counts
// a socket read as it counts a disk read.
func TestPulseBytesSocketReadMakesProgress(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "fetch"})
	h.setIO(t, h.child, 0, 0)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	tickHolder(t, h.clock)
	requireStall(t, "a second with no bytes moved", h.pulse(t), time.Second, 0)

	h.setIO(t, h.child, 2*bytesPerMiB, 0)
	tickHolder(t, h.clock)
	requireStall(t, "2 MiB read from a socket", h.pulse(t), 0, 2*time.Second)
}

// TestPulseBytesUnderMiBStaysStalled checks that a run whose byte total has risen by less than a MiB since its last
// progress stays stalled, with the bytes split between reads and writes: the stall grows over each sample until the
// total reaches a MiB less a byte.
func TestPulseBytesUnderMiBStaysStalled(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setIO(t, h.child, 0, 0)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)

	h.setIO(t, h.child, bytesPerMiB/2, 0)
	tickHolder(t, h.clock)
	requireStall(t, "half a MiB read", h.pulse(t), time.Second, 0)

	h.setIO(t, h.child, bytesPerMiB/2, bytesPerMiB/4)
	tickHolder(t, h.clock)
	requireStall(t, "three quarters of a MiB read and written", h.pulse(t), 2*time.Second, 0)

	h.setIO(t, h.child, bytesPerMiB/2, bytesPerMiB/2-1)
	tickHolder(t, h.clock)
	requireStall(t, "a MiB less a byte read and written", h.pulse(t), 3*time.Second, 0)
}

// TestPulseBytesReapedChildInScopeCountedOnce checks that a child which moves 2 MiB, and is then reaped by its parent
// in the scope, adds its 2 MiB to the run's total once. The kernel adds the child's bytes to the parent's count when
// the parent reaps it, so the total must not count the child's bytes again as its own.
func TestPulseBytesReapedChildInScopeCountedOnce(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	const worker = 3001
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setIO(t, h.child, 0, 0)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)

	h.setProc(t, fakeProc{pid: worker, ppid: h.child, name: "fetch"})
	h.setIO(t, worker, 2*bytesPerMiB, 0)
	h.setScope(t, h.child, worker)
	tickHolder(t, h.clock)
	if got := h.pulse(t).IOMinuteBytes; got != 2*bytesPerMiB {
		t.Fatalf("IOMinuteBytes with the worker running = %d, want %d", got, 2*bytesPerMiB)
	}

	// The worker ends and the child reaps it, so the kernel adds the worker's 2 MiB to the child's count.
	h.removeProc(t, worker)
	h.setScope(t, h.child)
	h.setIO(t, h.child, 2*bytesPerMiB, 0)
	tickHolder(t, h.clock)
	if got := h.pulse(t).IOMinuteBytes; got != 2*bytesPerMiB {
		t.Errorf("IOMinuteBytes after the reap = %d, want %d: the worker's 2 MiB once", got, 2*bytesPerMiB)
	}
}

// TestPulseBytesReapedChildParentOutsideKept checks that a child whose parent is outside the scope keeps its 2 MiB when
// it departs: no process in the sample has taken those bytes up, so they stay in the run's total.
func TestPulseBytesReapedChildParentOutsideKept(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	const outside, worker = 5001, 3001
	h.setProc(t, fakeProc{pid: outside, ppid: 1, name: "make"})
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setIO(t, h.child, 0, 0)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)

	// A worker the process outside the scope started reads 2 MiB.
	h.setProc(t, fakeProc{pid: worker, ppid: outside, name: "fetch"})
	h.setIO(t, worker, 2*bytesPerMiB, 0)
	h.setScope(t, h.child, worker)
	tickHolder(t, h.clock)
	if got := h.pulse(t).IOMinuteBytes; got != 2*bytesPerMiB {
		t.Fatalf("IOMinuteBytes with the worker running = %d, want %d", got, 2*bytesPerMiB)
	}

	// The worker ends and its parent, outside the scope, reaps it. Its 2 MiB stay in the total.
	h.removeProc(t, worker)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	if got := h.pulse(t).IOMinuteBytes; got != 2*bytesPerMiB {
		t.Errorf("IOMinuteBytes after the worker ends = %d, want %d: its 2 MiB kept", got, 2*bytesPerMiB)
	}
}

// TestPulseBytesMinuteInLive checks that the live file carries the bytes the run moved over the last minute. The child
// reads a MiB each second, so at the 90th second the minute's bytes are the 60 MiB read since the sample a minute back,
// not the 90 MiB of the whole run.
func TestPulseBytesMinuteInLive(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setIO(t, h.child, 0, 0)
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	for sec := range int64(90) {
		h.setIO(t, h.child, (sec+1)*bytesPerMiB, 0)
		tickHolder(t, h.clock)
	}
	if got := h.pulse(t).IOMinuteBytes; got != 60*bytesPerMiB {
		t.Fatalf("IOMinuteBytes in %s at 90 s = %d, want %d: the last minute's bytes",
			LiveFileName, got, 60*bytesPerMiB)
	}
}

// TestPulseBytesUnreadableIOCounted checks that a process whose io file cannot be read counts no bytes, and that the
// pulse counts it. The worker's io file cannot be read, so the run's total is the child's 3 MiB alone. Once the
// worker's io file can be read, its 1 MiB counts and the unreadable count is gone.
func TestPulseBytesUnreadableIOCounted(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	const worker = 3001
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh"})
	h.setIO(t, h.child, 0, 0)
	h.setProc(t, fakeProc{pid: worker, ppid: h.child, name: "fetch"})
	h.setIOUnreadable(t, worker)
	h.setScope(t, h.child, worker)
	tickHolder(t, h.clock)

	h.setIO(t, h.child, 3*bytesPerMiB, 0)
	tickHolder(t, h.clock)
	if got := h.pulse(t); got.IOUnreadable != 1 || got.IOMinuteBytes != 3*bytesPerMiB {
		t.Fatalf("unreadable %d and IOMinuteBytes %d, want 1 and %d: the unreadable worker counts no bytes",
			got.IOUnreadable, got.IOMinuteBytes, 3*bytesPerMiB)
	}

	h.setIO(t, worker, bytesPerMiB, 0)
	tickHolder(t, h.clock)
	if got := h.pulse(t); got.IOUnreadable != 0 || got.IOMinuteBytes != 4*bytesPerMiB {
		t.Errorf("unreadable %d and IOMinuteBytes %d once readable, want 0 and %d", got.IOUnreadable,
			got.IOMinuteBytes, 4*bytesPerMiB)
	}
}

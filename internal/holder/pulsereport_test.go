package holder

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// writeReport replaces the holder's pulse file with body, as a runner does when it takes a sample.
func (h *pulseHolder) writeReport(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, PulseFileName), []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", PulseFileName, err)
	}
}

// reportTick replaces the holder's pulse file with body, then takes a tick, which reads the body's sample if it is
// new. It returns the tick's time on the fake clock, which is when a sample read on it arrives.
func (h *pulseHolder) reportTick(t *testing.T, body string) time.Time {
	t.Helper()
	h.writeReport(t, body)
	tickHolder(t, h.clock)
	return clockNow(h.clock)
}

// startedSample returns the body of a pulse file with a started sample of count n: its memory in bytes, then a proc
// line for each of procs.
func startedSample(n, memory int, procs ...string) string {
	body := fmt.Sprintf("n=%d\nmemory=%d\n", n, memory)
	for _, p := range procs {
		body += "proc=" + p + "\n"
	}
	return body
}

// childSample returns the body of a started sample of count n whose only process is the gate child, with no CPU time.
func (h *pulseHolder) childSample(n int) string {
	return startedSample(n, 1024, fmt.Sprintf("%d 1 0 sh", h.child))
}

// ioSample returns the body of a started sample of count n whose only process is the gate child, with an io line of
// total bytes and unreadable processes.
func (h *pulseHolder) ioSample(n int, total int64, unreadable int) string {
	return fmt.Sprintf("n=%d\nmemory=1024\nproc=%d 1 0 sh\nio=%d %d\n", n, h.child, total, unreadable)
}

// TestReportedPulseReadInPlaceOfScope checks that a holder with a scope of its own reads the samples its runner
// reports in place of that scope: once one is read, the pulse shows its processes, memory and arrival time, and the
// scope is not sampled again.
func TestReportedPulseReadInPlaceOfScope(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, true)
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: 100})
	h.setScope(t, h.child)
	tickHolder(t, h.clock)
	if got := processNames(h.pulse(t).Processes); !slices.Equal(got, []string{"sh"}) {
		t.Fatalf("before any report the processes are %q, want the scope's sh", got)
	}

	arrived := h.reportTick(t, startedSample(1, 2048, "7001 5 3000000 compile", "7002 2 500000 link"))
	got := h.pulse(t)
	if names := processNames(got.Processes); !slices.Equal(names, []string{"compile", "link"}) {
		t.Fatalf("processes = %q, want the reported ones, most CPU time first", names)
	}
	if got.ProcessCount != 2 || got.MemoryBytes != 2048 || got.Processes[0].AgeUsec != (5*time.Second).Microseconds() {
		t.Errorf("ProcessCount %d, MemoryBytes %d and the first process's age %d us, want 2, 2048 and 5 s",
			got.ProcessCount, got.MemoryBytes, got.Processes[0].AgeUsec)
	}
	if !got.SampledAt.Equal(arrived) {
		t.Errorf("SampledAt = %v, want the report's arrival %v", got.SampledAt, arrived)
	}

	// The scope changes, but the scope is no longer sampled, so the pulse keeps the report's sample.
	h.setProc(t, fakeProc{pid: h.child, ppid: h.self, name: "sh", cpuTicks: 900})
	tickHolder(t, h.clock)
	got = h.pulse(t)
	if names := processNames(got.Processes); !slices.Equal(names, []string{"compile", "link"}) ||
		!got.SampledAt.Equal(arrived) {
		t.Fatalf("after the scope changed, processes %q sampled at %v; want the report's, sampled at %v",
			names, got.SampledAt, arrived)
	}
}

// TestReportedPulseNoNewSampleHoldsStall checks that a tick with no new sample observes nothing: the stall stands where
// it stood at the newest sample, and SampledAt keeps that sample's arrival, so the sample's age grows with each tick. A
// sample whose count is not higher than the newest one read is not new, whatever it says.
func TestReportedPulseNoNewSampleHoldsStall(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	first := h.reportTick(t, h.childSample(1))
	tickHolder(t, h.clock)
	tickHolder(t, h.clock)
	got := h.pulse(t)
	if !got.SampledAt.Equal(first) {
		t.Fatalf("SampledAt = %v after two ticks with no new sample, want the first sample's arrival %v",
			got.SampledAt, first)
	}
	if age := clockNow(h.clock).Sub(got.SampledAt); age != 2*time.Second {
		t.Fatalf("the newest sample is %v old, want 2s", age)
	}

	second := h.reportTick(t, h.childSample(2))
	requireStall(t, "a second sample with no change", h.pulse(t), second.Sub(first), 0)

	// A sample with the count of the newest one read is not new, so its CPU time is not observed.
	h.writeReport(t, fmt.Sprintf("n=2\nmemory=1024\nproc=%d 1 5000000 sh\n", h.child))
	tickHolder(t, h.clock)
	tickHolder(t, h.clock)
	got = h.pulse(t)
	if !got.SampledAt.Equal(second) {
		t.Fatalf("SampledAt = %v, want the second sample's arrival %v", got.SampledAt, second)
	}
	requireStall(t, "two seconds after the second sample", got, second.Sub(first), 0)
}

// TestReportedPulseWaitingNotStalled checks that a waiting sample says the run's command has not started, so the run is
// not stalled, and that the pulse gives what the run waits for and since when: the arrival of the first waiting sample
// with that reason.
func TestReportedPulseWaitingNotStalled(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	since := h.reportTick(t, "n=1\nwaiting=lock: build\n")
	h.reportTick(t, "n=2\nwaiting=lock: build\n")
	tickHolder(t, h.clock)
	got := h.pulse(t)
	requireStall(t, "waiting for a lock for two seconds", got, 0, 0)
	if got.WaitingFor != "lock: build" || !got.WaitingSince.Equal(since) {
		t.Fatalf("waiting for %q since %v, want the lock since its first sample at %v", got.WaitingFor,
			got.WaitingSince, since)
	}

	box := h.reportTick(t, "n=3\nwaiting=box: sync\n")
	got = h.pulse(t)
	if got.WaitingFor != "box: sync" || !got.WaitingSince.Equal(box) {
		t.Fatalf("waiting for %q since %v, want the box since its first sample at %v", got.WaitingFor,
			got.WaitingSince, box)
	}

	h.reportTick(t, h.childSample(4))
	got = h.pulse(t)
	if got.WaitingFor != "" || !got.WaitingSince.IsZero() || got.StallUsec != 0 {
		t.Fatalf("after the command starts: waiting for %q since %v with stall %d us, want none and no stall",
			got.WaitingFor, got.WaitingSince, got.StallUsec)
	}
}

// TestReportedPulseMalformedFileReadsAsNone checks that a malformed pulse file reads as no sample. A holder with no
// scope then publishes no pulse, and a holder with a scope samples its scope as though no file were there. A sample
// read after the malformed file is read as usual.
func TestReportedPulseMalformedFileReadsAsNone(t *testing.T) {
	t.Parallel()
	bare := startSleepHolder(t.Context(), t, false)
	bare.writeReport(t, "n=1\nmemory=lots\n")
	tickHolder(t, bare.clock)
	if live, found := readLive(t, bare.dir); !found || live.Pulse != nil {
		t.Fatalf("a malformed file publishes the pulse %+v, want none for a holder with no scope", live.Pulse)
	}
	later := bare.reportTick(t, bare.childSample(2))
	if got := bare.pulse(t); !got.SampledAt.Equal(later) {
		t.Fatalf("SampledAt = %v after a good sample, want its arrival %v", got.SampledAt, later)
	}

	scoped := startSleepHolder(t.Context(), t, true)
	scoped.setProc(t, fakeProc{pid: scoped.child, ppid: scoped.self, name: "sh"})
	scoped.setScope(t, scoped.child)
	scoped.writeReport(t, "n=1\nmemory=lots\n")
	tickHolder(t, scoped.clock)
	if got := processNames(scoped.pulse(t).Processes); !slices.Equal(got, []string{"sh"}) {
		t.Fatalf("processes = %q, want the scope's sh: a malformed file reads as no sample", got)
	}
}

// TestPulseBytesReportedRiseMakesProgress checks that a run whose reported byte total has risen by 2 MiB since its last
// progress makes progress at that sample: its stall restarts, and the rise is the bytes the pulse gives over the
// minute.
func TestPulseBytesReportedRiseMakesProgress(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	first := h.reportTick(t, h.ioSample(1, 0, 0))
	second := h.reportTick(t, h.ioSample(2, 2*bytesPerMiB, 0))
	got := h.pulse(t)
	requireStall(t, "a rise of 2 MiB", got, 0, second.Sub(first))
	if got.IOMinuteBytes != 2*bytesPerMiB {
		t.Fatalf("IOMinuteBytes = %d, want %d: the rise over the minute", got.IOMinuteBytes, 2*bytesPerMiB)
	}
}

// TestPulseBytesReportedSmallRiseNoProgress checks that a rise of under a MiB in the reported byte total is no
// progress, and that a MiB since the last progress is.
func TestPulseBytesReportedSmallRiseNoProgress(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	first := h.reportTick(t, h.ioSample(1, 0, 0))
	second := h.reportTick(t, h.ioSample(2, bytesPerMiB-1, 0))
	requireStall(t, "a rise of a MiB less a byte", h.pulse(t), second.Sub(first), 0)
	third := h.reportTick(t, h.ioSample(3, bytesPerMiB, 0))
	requireStall(t, "a rise of a MiB since the last progress", h.pulse(t), 0, third.Sub(first))
}

// TestPulseBytesReportedWithoutKeyReadsAsBefore checks that a sample with no io line says nothing of bytes: it makes no
// progress by them, and the bytes the pulse gives over the minute are none, as they were before samples reported bytes.
func TestPulseBytesReportedWithoutKeyReadsAsBefore(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	first := h.reportTick(t, h.ioSample(1, 0, 0))
	second := h.reportTick(t, h.ioSample(2, 2*bytesPerMiB, 0))
	third := h.reportTick(t, h.childSample(3))
	got := h.pulse(t)
	requireStall(t, "a sample with no io line after a rise", got, third.Sub(second), second.Sub(first))
	if got.IOMinuteBytes != 0 || got.IOUnreadable != 0 {
		t.Fatalf("IOMinuteBytes %d and IOUnreadable %d, want none for a sample with no io line", got.IOMinuteBytes,
			got.IOUnreadable)
	}
}

// TestPulseBytesReportedUnreadableCount checks that the pulse's unreadable count is the newest sample's, read from its
// io line, and that the bytes over the minute are the difference of the reported totals.
func TestPulseBytesReportedUnreadableCount(t *testing.T) {
	t.Parallel()
	h := startSleepHolder(t.Context(), t, false)
	h.reportTick(t, h.ioSample(1, 0, 0))
	h.reportTick(t, h.ioSample(2, 4096, 2))
	if got := h.pulse(t); got.IOUnreadable != 2 || got.IOMinuteBytes != 4096 {
		t.Fatalf("IOUnreadable %d and IOMinuteBytes %d, want the newest sample's 2 and 4096", got.IOUnreadable,
			got.IOMinuteBytes)
	}
	h.reportTick(t, h.ioSample(3, 8192, 0))
	if got := h.pulse(t); got.IOUnreadable != 0 || got.IOMinuteBytes != 8192 {
		t.Fatalf("IOUnreadable %d and IOMinuteBytes %d, want the newest sample's 0 and 8192", got.IOUnreadable,
			got.IOMinuteBytes)
	}
}

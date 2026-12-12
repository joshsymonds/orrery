package enginehost

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// pulseTopProcesses is how many of a run's processes its pulse line names: the ones that used the most CPU time.
const pulseTopProcesses = 5

// pulseKiB is the step between byte units in the pulse text.
const pulseKiB = 1 << 10

// PulseLines returns the pulse of a run as a ruling reads it, at now: its pulse line, then its processes line. A run
// with no pulse gets one line that says so.
func PulseLines(pulse *hostexec.Pulse, now time.Time) []string {
	if pulse == nil {
		return []string{"Pulse: none; the run's live file holds no pulse."}
	}
	return []string{pulseLine(*pulse, now), pulseProcessesLine(*pulse)}
}

// LongestStallText returns the longest stall a past run measured, as a history row says it: longest stall 20m3s, or
// longest stall none recorded when the run measured none. usec is nil when it was not measured.
func LongestStallText(usec *int64) string {
	if usec == nil {
		return "longest stall none recorded"
	}
	return "longest stall " + pulseDuration(time.Duration(*usec)*time.Microsecond)
}

// pulseLine returns the pulse line of pulse at now: the stall or the wait, the CPU and the bytes over the last minute,
// the bytes of any processes that could not be read, the memory, how long since output came, and how old the newest
// sample is when the pulse carries one.
func pulseLine(pulse holder.Pulse, now time.Time) string {
	cpuMinute := time.Duration(pulse.CPUMinuteUsec) * time.Microsecond
	parts := []string{
		pulseStallText(pulse),
		fmt.Sprintf("%.2f CPUs over the last minute", cpuMinute.Seconds()/time.Minute.Seconds()),
		pulseBytesText(pulse.IOMinuteBytes) + " read or written over the last minute",
	}
	if pulse.IOUnreadable > 0 {
		parts = append(parts, "the bytes of "+pulseProcessesOf(pulse.IOUnreadable)+" could not be read")
	}
	parts = append(parts, pulseBytesText(pulse.MemoryBytes), pulseOutputText(pulse, now))
	if !pulse.SampledAt.IsZero() {
		parts = append(parts, "newest sample "+pulseDuration(now.Sub(pulse.SampledAt))+" old")
	}
	return "Pulse: " + strings.Join(parts, "; ")
}

// pulseStallText returns what the pulse says of progress: what the run waits for and since when while it waits, and
// otherwise how long it has gone with no progress and the longest stall of the run before it.
func pulseStallText(pulse holder.Pulse) string {
	if pulse.WaitingFor != "" {
		text := "waiting for " + pulse.WaitingFor
		if !pulse.WaitingSince.IsZero() {
			text += " since " + pulse.WaitingSince.UTC().Format(time.RFC3339)
		}
		return text
	}
	stall := time.Duration(pulse.StallUsec) * time.Microsecond
	longest := epicReasonNone
	if pulse.LongestEarlierStallUsec > 0 {
		longest = pulseDuration(time.Duration(pulse.LongestEarlierStallUsec) * time.Microsecond)
	}
	return fmt.Sprintf("no progress for %s (longest earlier stall of this run %s)", pulseDuration(stall), longest)
}

// pulseOutputText returns how long since the run last printed output, at now, or that it has printed none yet.
func pulseOutputText(pulse holder.Pulse, now time.Time) string {
	if pulse.OutputAt.IsZero() {
		return "no output yet"
	}
	return "no output for " + pulseDuration(now.Sub(pulse.OutputAt))
}

// pulseProcessesLine returns the processes line of pulse: the count of processes and the most CPU-using of them, at
// most pulseTopProcesses, each with its age and its CPU time. A pulse with no processes says so.
func pulseProcessesLine(pulse holder.Pulse) string {
	total := max(pulse.ProcessCount, len(pulse.Processes))
	if total == 0 {
		return "Processes: none."
	}
	procs := slices.Clone(pulse.Processes)
	slices.SortStableFunc(procs, func(a, b holder.PulseProcess) int { return cmp.Compare(b.CPUUsec, a.CPUUsec) })
	if len(procs) > pulseTopProcesses {
		procs = procs[:pulseTopProcesses]
	}
	if len(procs) == 0 {
		return fmt.Sprintf("Processes: %d, none listed.", total)
	}
	entries := make([]string, 0, len(procs))
	for _, proc := range procs {
		age := pulseDuration(time.Duration(proc.AgeUsec) * time.Microsecond)
		cpu := time.Duration(proc.CPUUsec) * time.Microsecond
		entries = append(entries, fmt.Sprintf("%s %s old, %.1f CPU-seconds", proc.Name, age, cpu.Seconds()))
	}
	return fmt.Sprintf("Processes (%d of %d, most CPU first): %s", len(procs), total, strings.Join(entries, " | "))
}

// pulseBytesText returns a byte count in B below one KiB, and above it in the first of KB, MB, GB and TB that keeps it
// below 1024, to one decimal place.
func pulseBytesText(bytes int64) string {
	if bytes < pulseKiB {
		return fmt.Sprintf("%d B", bytes)
	}
	size := float64(bytes)
	for _, unit := range [...]string{"KB", "MB", "GB"} {
		size /= pulseKiB
		if size < pulseKiB {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
	}
	return fmt.Sprintf("%.1f TB", size/pulseKiB)
}

// pulseProcessesOf returns a count of processes, with the noun in the singular for one.
func pulseProcessesOf(count int) string {
	if count == 1 {
		return "1 process"
	}
	return fmt.Sprintf("%d processes", count)
}

// pulseDuration returns d to the second, as a duration reads, with its zero seconds and zero minutes dropped: 4m10s,
// 9s, 21m. A negative d reads as 0s.
func pulseDuration(d time.Duration) string {
	text := max(d, 0).Round(time.Second).String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}

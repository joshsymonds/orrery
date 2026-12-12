package enginehost

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// pulseWardenAt returns the time the pulse tests read their warden text at.
func pulseWardenAt() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) }

// pulseWardenRun returns stallInRulingWarden with pulse as its pulse.
func pulseWardenRun(pulse *hostexec.Pulse) ExceptionalRun {
	run := stallInRulingWarden()
	run.Pulse = pulse
	return run
}

// pulseWardenPicture returns a pulse that reads as the contract's picture at pulseWardenAt: no progress for 4m10s
// after a longest earlier stall of 9s, no CPU or bytes over the last minute, 1.1 GB of memory, no output for 4m10s,
// and two processes.
func pulseWardenPicture() *hostexec.Pulse {
	return &hostexec.Pulse{
		StallUsec:               (4*time.Minute + 10*time.Second).Microseconds(),
		LongestEarlierStallUsec: (9 * time.Second).Microseconds(),
		SampledAt:               pulseWardenAt().Add(-2 * time.Second),
		MemoryBytes:             11 * (1 << 30) / 10,
		OutputAt:                pulseWardenAt().Add(-(4*time.Minute + 10*time.Second)),
		ProcessCount:            2,
		Processes: []holder.PulseProcess{
			{Name: "holder.test", AgeUsec: (21 * time.Minute).Microseconds(), CPUUsec: 6_200_000},
			{Name: "go", AgeUsec: (28 * time.Minute).Microseconds(), CPUUsec: 3_100_000},
		},
	}
}

// pulseWardenText returns the warden text of a run with pulse.
func pulseWardenText(pulse *hostexec.Pulse) string {
	return stallInRulingText(pulseWardenRun(pulse))
}

// TestPulseInRulingWardenShowsPulse: a run with a pulse has its pulse line and its processes line under its run,
// reading as the picture does, with the newest sample's age.
func TestPulseInRulingWardenShowsPulse(t *testing.T) {
	t.Parallel()
	text := pulseWardenText(pulseWardenPicture())
	want := "  Pulse: no progress for 4m10s (longest earlier stall of this run 9s); 0.00 CPUs over the last minute; " +
		"0 B read or written over the last minute; 1.1 GB; no output for 4m10s; newest sample 2s old\n" +
		"  Processes (2 of 2, most CPU first): holder.test 21m old, 6.2 CPU-seconds | go 28m old, 3.1 CPU-seconds\n"
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
}

// TestPulseInRulingWardenFiveOfMany: a run with nine processes names the five that used the most CPU time, most CPU
// first, with the count of all nine, and leaves the other four out.
func TestPulseInRulingWardenFiveOfMany(t *testing.T) {
	t.Parallel()
	pulse := pulseWardenPicture()
	pulse.ProcessCount = 9
	pulse.Processes = []holder.PulseProcess{
		{Name: "sh", AgeUsec: (1 * time.Minute).Microseconds(), CPUUsec: 1_000_000},
		{Name: "bash", AgeUsec: (2 * time.Minute).Microseconds(), CPUUsec: 9_000_000},
		{Name: "tee", AgeUsec: (3 * time.Minute).Microseconds(), CPUUsec: 500_000},
		{Name: "gcc", AgeUsec: (4 * time.Minute).Microseconds(), CPUUsec: 7_000_000},
		{Name: "ld", AgeUsec: (5 * time.Minute).Microseconds(), CPUUsec: 6_000_000},
		{Name: "make", AgeUsec: (6 * time.Minute).Microseconds(), CPUUsec: 5_000_000},
		{Name: "cat", AgeUsec: (7 * time.Minute).Microseconds(), CPUUsec: 100_000},
		{Name: "go", AgeUsec: (8 * time.Minute).Microseconds(), CPUUsec: 4_000_000},
		{Name: "gopls", AgeUsec: (9 * time.Minute).Microseconds(), CPUUsec: 3_000_000},
	}
	text := pulseWardenText(pulse)
	want := "  Processes (5 of 9, most CPU first): bash 2m old, 9.0 CPU-seconds | gcc 4m old, 7.0 CPU-seconds | " +
		"ld 5m old, 6.0 CPU-seconds | make 6m old, 5.0 CPU-seconds | go 8m old, 4.0 CPU-seconds\n"
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
	for _, left := range []string{"gopls 9m old", "sh 1m old", "tee 3m old", "cat 7m old"} {
		if strings.Contains(text, left) {
			t.Errorf("warden text names %q, which is not among the five most CPU-using processes:\n%s", left, text)
		}
	}
}

// TestPulseInRulingWardenWaiting: a run that waits shows what it waits for and since when, in place of the stall.
func TestPulseInRulingWardenWaiting(t *testing.T) {
	t.Parallel()
	pulse := pulseWardenPicture()
	pulse.WaitingFor = "memory on orrery-a-box"
	pulse.WaitingSince = pulseWardenAt().Add(-90 * time.Second)
	text := pulseWardenText(pulse)
	want := "  Pulse: waiting for memory on orrery-a-box since 2026-12-11T11:58:30Z; 0.00 CPUs over the last minute"
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
	if strings.Contains(text, "no progress for") {
		t.Errorf("warden text of a waiting run names a stall:\n%s", text)
	}
}

// TestPulseInRulingWardenNoPulse: a run with no pulse says so in one line under its run.
func TestPulseInRulingWardenNoPulse(t *testing.T) {
	t.Parallel()
	text := pulseWardenText(nil)
	want := "  Pulse: none; the run's live file holds no pulse.\n"
	if !strings.Contains(text, want) {
		t.Errorf("warden text does not hold %q:\n%s", want, text)
	}
	if strings.Contains(text, "  Processes") {
		t.Errorf("warden text of a run with no pulse names processes:\n%s", text)
	}
}

// TestPulseInRulingWardenHistoryLongestStall: each History row of the run's command names that run's longest stall, and
// says none was recorded when the store measured none.
func TestPulseInRulingWardenHistoryLongestStall(t *testing.T) {
	t.Parallel()
	exit0, exit1 := 0, 1
	killed := true
	stall := (20*time.Minute + 3*time.Second).Microseconds()
	run := stallInRulingWarden()
	run.History = []store.ProcessRun{
		{
			Started: time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC), Exit: &exit0,
			RunUsec: (4 * time.Minute).Microseconds(), Machine: "m1", LongestStallUsec: &stall,
		},
		{
			Started: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), Exit: &exit1,
			RunUsec: (1 * time.Minute).Microseconds(), Machine: "m1", Killed: &killed,
		},
	}
	text := stallInRulingText(run)
	for _, want := range []string{
		"  - started 2026-12-11T11:00:00Z, exit 0, ran 4m0s, machine m1, longest stall 20m3s\n",
		"  - started 2026-12-11T10:00:00Z, exit 1, ran 1m0s, machine m1, killed, longest stall none recorded\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("warden text does not hold %q:\n%s", want, text)
		}
	}
}

// TestPulseInRulingWardenRoleDaemonSentence: the warden's role text says that a client waiting on a daemon such as
// nix-daemon shows as idle while the daemon works, its bytes as well as its CPU, so a binary-cache download reads as
// idle.
func TestPulseInRulingWardenRoleDaemonSentence(t *testing.T) {
	t.Parallel()
	role := strings.Join(strings.Fields(fmt.Sprintf(wardenRole, "box")), " ")
	want := "A client waiting on a daemon such as nix-daemon shows as idle while the daemon works, its bytes as well " +
		"as its CPU, so a binary-cache download that nix-daemon makes reads as idle."
	if !strings.Contains(role, want) {
		t.Errorf("warden role text does not hold %q", want)
	}
}

// TestPulseBytesRulingWardenLine: the pulse line says the bytes the run read and wrote over the last minute, and how
// many processes' bytes could not be read when there are any.
func TestPulseBytesRulingWardenLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		bytes   int64
		unread  int
		want    string
		notWant string
	}{
		{name: "no bytes", want: "0 B read or written over the last minute"},
		{name: "mebibytes", bytes: 3 << 20, want: "3.0 MB read or written over the last minute"},
		{
			name: "two processes unread", unread: 2,
			want: "; the bytes of 2 processes could not be read;",
		},
		{
			name: "one process unread", unread: 1,
			want: "; the bytes of 1 process could not be read;",
		},
		{name: "every process read", notWant: "could not be read"},
	} {
		pulse := pulseWardenPicture()
		pulse.IOMinuteBytes = tc.bytes
		pulse.IOUnreadable = tc.unread
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			text := pulseWardenText(pulse)
			if tc.want != "" && !strings.Contains(text, tc.want) {
				t.Errorf("warden text does not hold %q:\n%s", tc.want, text)
			}
			if tc.notWant != "" && strings.Contains(text, tc.notWant) {
				t.Errorf("warden text holds %q:\n%s", tc.notWant, text)
			}
		})
	}
}

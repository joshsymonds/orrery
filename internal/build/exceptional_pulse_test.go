package build

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// pulseRunWith returns excRun, a run of task 3 that its mark did not wake, with pulse as its pulse.
func pulseRunWith(pulse *hostexec.Pulse) enginehost.ExceptionalRun {
	run := excRun(excAllChoices()...)
	run.Pulse = pulse
	return run
}

// pulsePicture returns a pulse that reads as the contract's picture at excNow: no progress for 4m10s after a longest
// earlier stall of 9s, no CPU or bytes over the last minute, 1.1 GB of memory, no output for 4m10s, and two processes.
func pulsePicture() *hostexec.Pulse {
	now := excNow()
	return &hostexec.Pulse{
		StallUsec:               (4*time.Minute + 10*time.Second).Microseconds(),
		LongestEarlierStallUsec: (9 * time.Second).Microseconds(),
		SampledAt:               now.Add(-2 * time.Second),
		MemoryBytes:             11 * (1 << 30) / 10,
		OutputAt:                now.Add(-(4*time.Minute + 10*time.Second)),
		ProcessCount:            2,
		Processes: []holder.PulseProcess{
			{Name: "holder.test", AgeUsec: (21 * time.Minute).Microseconds(), CPUUsec: 6_200_000},
			{Name: "go", AgeUsec: (28 * time.Minute).Microseconds(), CPUUsec: 3_100_000},
		},
	}
}

// pulseLinesOf returns the Pulse section of the prompt of the ruling on run.
func pulseLinesOf(t *testing.T, run enginehost.ExceptionalRun) string {
	t.Helper()
	prompt := stallInRulingPrompt(t, run)
	start := strings.Index(prompt, "\n## Pulse\n")
	if start < 0 {
		t.Fatalf("prompt holds no Pulse section:\n%s", prompt)
	}
	section := prompt[start+len("\n## Pulse\n"):]
	end := strings.Index(section, "\n## ")
	if end < 0 {
		t.Fatalf("Pulse section is not followed by another section:\n%s", section)
	}
	return section[:end]
}

// TestPulseInRulingTaskPromptShowsPulse: a run with a pulse has a Pulse section that reads as the picture does, its
// pulse line and its processes line, with the newest sample's age.
func TestPulseInRulingTaskPromptShowsPulse(t *testing.T) {
	t.Parallel()
	section := pulseLinesOf(t, pulseRunWith(pulsePicture()))
	want := "Pulse: no progress for 4m10s (longest earlier stall of this run 9s); 0.00 CPUs over the last minute; " +
		"0 B read or written over the last minute; 1.1 GB; no output for 4m10s; newest sample 2s old\n" +
		"Processes (2 of 2, most CPU first): holder.test 21m old, 6.2 CPU-seconds | go 28m old, 3.1 CPU-seconds\n"
	if section != want {
		t.Errorf("Pulse section = %q, want %q", section, want)
	}
}

// TestPulseInRulingTaskPromptFiveOfMany: a run with nine processes names the five that used the most CPU time, most CPU
// first, with the count of all nine, and leaves the other four out.
func TestPulseInRulingTaskPromptFiveOfMany(t *testing.T) {
	t.Parallel()
	pulse := pulsePicture()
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
	section := pulseLinesOf(t, pulseRunWith(pulse))
	want := "Processes (5 of 9, most CPU first): bash 2m old, 9.0 CPU-seconds | gcc 4m old, 7.0 CPU-seconds | " +
		"ld 5m old, 6.0 CPU-seconds | make 6m old, 5.0 CPU-seconds | go 8m old, 4.0 CPU-seconds"
	if !strings.Contains(section, want) {
		t.Errorf("Pulse section does not hold %q:\n%s", want, section)
	}
	for _, left := range []string{"gopls 9m old", "sh 1m old", "tee 3m old", "cat 7m old"} {
		if strings.Contains(section, left) {
			t.Errorf("Pulse section names %q, which is not among the five most CPU-using processes:\n%s", left, section)
		}
	}
}

// TestPulseInRulingTaskPromptWaiting: a run that waits shows what it waits for and since when, in place of the stall.
func TestPulseInRulingTaskPromptWaiting(t *testing.T) {
	t.Parallel()
	pulse := pulsePicture()
	pulse.WaitingFor = "memory on orrery-a-box"
	pulse.WaitingSince = excNow().Add(-90 * time.Second)
	section := pulseLinesOf(t, pulseRunWith(pulse))
	want := "Pulse: waiting for memory on orrery-a-box since 2026-12-06T14:58:30Z; 0.00 CPUs over the last minute"
	if !strings.Contains(section, want) {
		t.Errorf("Pulse section does not hold %q:\n%s", want, section)
	}
	if strings.Contains(section, "no progress for") {
		t.Errorf("Pulse section of a waiting run names a stall:\n%s", section)
	}
}

// TestPulseInRulingTaskPromptNoPulse: a run with no pulse says so in one line of its Pulse section.
func TestPulseInRulingTaskPromptNoPulse(t *testing.T) {
	t.Parallel()
	section := pulseLinesOf(t, pulseRunWith(nil))
	want := "Pulse: none; the run's live file holds no pulse.\n"
	if section != want {
		t.Errorf("Pulse section = %q, want %q", section, want)
	}
}

// TestPulseInRulingTaskPromptHistoryLongestStall: each History row of the run's command names that run's longest stall,
// and says none was recorded when the store measured none.
func TestPulseInRulingTaskPromptHistoryLongestStall(t *testing.T) {
	t.Parallel()
	exit0, exit1 := 0, 1
	stall := (20*time.Minute + 3*time.Second).Microseconds()
	run := excRun(excAllChoices()...)
	run.History = []store.ProcessRun{
		{
			Host: "orrery-a", Started: time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC),
			RunUsec: (2 * time.Minute).Microseconds(), Exit: &exit0, LongestStallUsec: &stall,
		},
		{
			Host: "orrery-a", Started: time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC),
			RunUsec: (1 * time.Minute).Microseconds(), Exit: &exit1,
		},
	}
	prompt := stallInRulingPrompt(t, run)
	for _, want := range []string{
		"- started 2026-12-06T14:00:00Z on orrery-a, ran 2m0s, exit 0, longest stall 20m3s\n",
		"- started 2026-12-06T13:00:00Z on orrery-a, ran 1m0s, exit 1, longest stall none recorded\n",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt does not hold %q:\n%s", want, prompt)
		}
	}
}

// TestPulseInRulingTaskRoleDaemonSentence: the ruling's role text says that a client waiting on a daemon such as
// nix-daemon shows as idle while the daemon works, its bytes as well as its CPU, so a binary-cache download reads as
// idle.
func TestPulseInRulingTaskRoleDaemonSentence(t *testing.T) {
	t.Parallel()
	role := strings.Join(strings.Fields(exceptionalRole), " ")
	want := "A client waiting on a daemon such as nix-daemon shows as idle while the daemon works, its bytes as well " +
		"as its CPU, so a binary-cache download that nix-daemon makes reads as idle."
	if !strings.Contains(role, want) {
		t.Errorf("role text does not hold %q", want)
	}
}

// TestPulseBytesRulingTaskLine: the pulse line says the bytes the run read and wrote over the last minute, and how many
// processes' bytes could not be read when there are any.
func TestPulseBytesRulingTaskLine(t *testing.T) {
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
		pulse := pulsePicture()
		pulse.IOMinuteBytes = tc.bytes
		pulse.IOUnreadable = tc.unread
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			section := pulseLinesOf(t, pulseRunWith(pulse))
			if tc.want != "" && !strings.Contains(section, tc.want) {
				t.Errorf("Pulse section does not hold %q:\n%s", tc.want, section)
			}
			if tc.notWant != "" && strings.Contains(section, tc.notWant) {
				t.Errorf("Pulse section holds %q:\n%s", tc.notWant, section)
			}
		})
	}
}

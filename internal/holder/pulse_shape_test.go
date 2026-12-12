package holder

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// TestPulseShapeRoundTrip writes a LiveOutput whose pulse has every field set, as writeLive writes it, and checks that
// ParseLive reads back the same output, pulse and processes included.
func TestPulseShapeRoundTrip(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 11, 9, 0, 0, 0, time.UTC)
	live := LiveOutput{
		Stdout:   "out one\n--- FAIL: TestKnown (0.01s)\n",
		Stderr:   "err one\n",
		KeyLines: []string{"--- FAIL: TestKnown (0.01s)"},
		At:       at,
		Pulse: &Pulse{
			StallUsec:               4_000_000,
			LongestEarlierStallUsec: 9_000_000,
			SampledAt:               at.Add(-time.Second),
			WaitingFor:              "lock: build",
			WaitingSince:            at.Add(-time.Minute),
			CPUMinuteUsec:           30_000_000,
			MemoryBytes:             1 << 30,
			OutputBytes:             2048,
			OutputAt:                at.Add(-2 * time.Second),
			ProcessCount:            2,
			Processes: []PulseProcess{
				{Name: "go", AgeUsec: 60_000_000, CPUUsec: 12_000_000},
				{Name: "compile", AgeUsec: 5_000_000, CPUUsec: 1_500_000},
			},
		},
	}
	dir := t.TempDir()
	if err := writeLive(dir, live); err != nil {
		t.Fatalf("writeLive: %v", err)
	}
	got, found := readLive(t, dir)
	if !found {
		t.Fatalf("%s is missing after writeLive", LiveFileName)
	}
	if !reflect.DeepEqual(got, live) {
		t.Fatalf("live output read back = %+v, want %+v", got, live)
	}
}

// TestPulseShapeFileWithoutPulseParsesWithNone checks that a live.json with no pulse key parses with no pulse, and keeps
// the rest of the output.
func TestPulseShapeFileWithoutPulseParsesWithNone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	body := `{"stdout":"out one\n","stderr":"err one\n","keyLines":["--- FAIL: TestKnown"],"at":"2026-12-11T09:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, LiveFileName), []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", LiveFileName, err)
	}
	got, found := readLive(t, dir)
	if !found {
		t.Fatalf("%s is missing", LiveFileName)
	}
	if got.Pulse != nil {
		t.Fatalf("Pulse = %+v, want none for a file with no pulse key", got.Pulse)
	}
	if got.Stdout != "out one\n" || got.Stderr != "err one\n" || len(got.KeyLines) != 1 {
		t.Fatalf("live output read back = %+v, want its stdout, stderr and key line", got)
	}
}

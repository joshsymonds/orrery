package holder

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestPulseBytesShapeRoundTrip writes a LiveOutput whose pulse has IOMinuteBytes and IOUnreadable set, as writeLive
// writes it, and checks that ParseLive reads back the same output, with both fields under their JSON names.
func TestPulseBytesShapeRoundTrip(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 11, 9, 0, 0, 0, time.UTC)
	live := LiveOutput{
		Stdout: "out one\n",
		At:     at,
		Pulse: &Pulse{
			SampledAt:     at.Add(-time.Second),
			CPUMinuteUsec: 30_000_000,
			IOMinuteBytes: 7_340_032,
			IOUnreadable:  2,
			MemoryBytes:   1 << 30,
			ProcessCount:  2,
		},
	}
	dir := t.TempDir()
	if err := writeLive(dir, live); err != nil {
		t.Fatalf("writeLive: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, LiveFileName))
	if err != nil {
		t.Fatalf("read %s: %v", LiveFileName, err)
	}
	for _, key := range []string{`"ioMinuteBytes":7340032`, `"ioUnreadable":2`} {
		if !strings.Contains(string(data), key) {
			t.Fatalf("%s = %s, want it to hold %s", LiveFileName, data, key)
		}
	}
	got, err := ParseLive(data)
	if err != nil {
		t.Fatalf("ParseLive: %v", err)
	}
	if !reflect.DeepEqual(got, live) {
		t.Fatalf("ParseLive = %+v, want %+v", got, live)
	}
}

package enginehost

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
)

// TestPulseInRulingLiveRunCarriesPulse registers two gates whose live files hold a pulse and none. Live returns the run
// with the pulse its live file holds, equal to it, and the run whose live file holds no pulse with a nil Pulse.
func TestPulseInRulingLiveRunCarriesPulse(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, time.December, 11, 9, 0, 0, 0, time.UTC)
	pulse := holder.Pulse{
		StallUsec:     2_000_000,
		SampledAt:     at.Add(-time.Second),
		CPUMinuteUsec: 45_000_000,
		IOMinuteBytes: 1 << 20,
		IOUnreadable:  1,
		MemoryBytes:   512 << 20,
		ProcessCount:  1,
		Processes:     []holder.PulseProcess{{Name: "compile", AgeUsec: 9_000_000, CPUUsec: 4_000_000}},
	}
	withPulse, err := json.Marshal(holder.LiveOutput{Stdout: "building", At: at, Pulse: &pulse})
	if err != nil {
		t.Fatalf("encode live output with a pulse: %v", err)
	}
	withoutPulse, err := json.Marshal(holder.LiveOutput{Stdout: "building", At: at})
	if err != nil {
		t.Fatalf("encode live output without a pulse: %v", err)
	}
	dirWith := filepath.Join("holders", "grant-pulse")
	dirWithout := filepath.Join("holders", "grant-plain")
	host := liveFakeHost{files: map[string][]byte{
		filepath.Join(dirWith, holder.LiveFileName):    withPulse,
		filepath.Join(dirWithout, holder.LiveFileName): withoutPulse,
	}}
	live := NewLiveRuns(func(string, string) {})
	liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-pulse", Host: "host-1", Dir: dirWith},
		exec:    host,
	})
	liveRegister(t, live, liveRunEntry{
		LiveRun: LiveRun{Grant: "grant-plain", Host: "host-1", Dir: dirWithout},
		exec:    host,
	})

	got, ok := live.Live(t.Context(), "grant-pulse")
	if !ok {
		t.Fatal("Live(grant-pulse) = not live, want the registered gate live")
	}
	if got.Pulse == nil || !reflect.DeepEqual(*got.Pulse, pulse) {
		t.Fatalf("Live(grant-pulse).Pulse = %+v, want %+v", got.Pulse, pulse)
	}

	got, ok = live.Live(t.Context(), "grant-plain")
	if !ok {
		t.Fatal("Live(grant-plain) = not live, want the registered gate live")
	}
	if got.Pulse != nil {
		t.Fatalf("Live(grant-plain).Pulse = %+v, want nil for a live file with no pulse", got.Pulse)
	}
}

package grants

import (
	"context"
	"log/slog"
	"testing"
)

// roomyHost is a fleet host the broker follows that has room, where an earlier run of the request's command went.
const roomyHost = "roomy"

// TestUnroutedRequestIsJudgedOnItsOwnHost checks that a request with no routes, whose command's newest run went to
// another fleet host, is judged on its own host: its host has no room for its peak and the other host has plenty, so it
// waits for memory and is not granted on the other host's room.
func TestUnroutedRequestIsJudgedOnItsOwnHost(t *testing.T) {
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitPeak/2, 0))
	hosts.set(roomyHost, admitState(admitMemory*10, 0))
	timers := &retryTimers{}
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{roomyHost: &silentHost{}}, Store: openStore(t),
		Environ: commandEnv(), Now: fixedNow, Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm,
		Sample: hosts.sample,
		Expect: func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
			return Expectation{PeakBytes: admitPeak, Measured: true, Machine: roomyHost}, nil
		},
	})
	t.Cleanup(b.Close)
	ends := endSignals(b)
	def := awakePool(t, "fleet", 1, "m1")
	c := start(t.Context(), b, admitRequest(def, "r1"))
	if e := c.next(t); e.Grant != nil {
		t.Fatalf("request got grant %+v before it was judged", e.Grant)
	}
	awaitQuiet(b, ends)
	if got := runNames(b); len(got) != 0 {
		t.Fatalf("runs granted = %v, want none: the request runs on %s, which has no room", got, testHost)
	}
	if reason := waitReasonOf(t, b); reason != WaitMemory {
		t.Fatalf("wait reason = %q, want %q", reason, WaitMemory)
	}
}

// waitReasonOf returns the reason of the one waiting request of b.
func waitReasonOf(t *testing.T, b *Broker) WaitReason {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.waiting) != 1 {
		t.Fatalf("%d requests wait, want 1", len(b.waiting))
	}
	return b.waiting[0].reason
}

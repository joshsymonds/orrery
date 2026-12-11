package main

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestPassMakesNoHostCallShutdownEndsDrives checks that orreryd's shutdown finishes while an epic has a host drive
// under way on a host that never answers. The heard host's epic has no open Take, so its drive's git waits on the
// Keeper, and the silent host's epic has a Take that never answers a git, so its drive waits there too. Both calls are
// under way when the session host stops. The stop returns, the flow and writer shutdown phases end, each call ends
// failed, and the Takes are still open when it returns.
func TestPassMakesNoHostCallShutdownEndsDrives(t *testing.T) {
	t.Parallel()
	rig := startPassRig(t)
	awaitPassWiring(t, rig, "each controller epic to park and each remote epic to wait on its host call",
		func() bool { return rig.waiting(t) })
	under := map[string]store.HostCall{
		passWiringHeard:  rig.openCall(t, passWiringHeard),
		passWiringSilent: rig.openCall(t, passWiringSilent),
	}

	if err := rig.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}

	for host, call := range under {
		if outcome := rig.callOutcome(t, rig.remotes[host], call.Seq); outcome != store.HostCallFailed {
			t.Errorf("host call %d of %s ended %q at shutdown, want failed", call.Seq, rig.remotes[host], outcome)
		}
	}
	for name, take := range rig.takes {
		select {
		case <-take.done:
			t.Errorf("the Take of %s ended at shutdown, want it still open", name)
		default:
		}
	}
	logs := rig.logs.String()
	for _, want := range []string{"phase=flow step=done", "phase=writer step=done"} {
		if !strings.Contains(logs, want) {
			t.Errorf("shutdown log does not show %q, want the phase to end", want)
		}
	}
}

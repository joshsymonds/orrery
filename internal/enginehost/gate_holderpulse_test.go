package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestHolderPulseStoredOnProcessRun checks that a gate which ended at its limit, killed in a stall, enters its process run
// with the longest stall its exit record measured, and with the cost the record gave with it. A gate killed at its limit
// ended on its own, so its record is kept.
func TestHolderPulseStoredOnProcessRun(t *testing.T) {
	t.Parallel()
	stall := (12 * time.Second).Microseconds()
	cost := gateCostKeptHolderCost()
	cost.LongestStallUsec = stallUsec(stall)
	exit := hostexec.Exit{Reason: hostexec.ReasonLimit, Code: -1, Signal: "killed", Cost: cost}

	ledger := &costLedgerFake{}
	ended := time.Unix(1_700_000_100, 0)
	l := gateLedger{ledger: ledger, now: func() time.Time { return ended }}
	run := gateRun{Argv: []string{"/bin/sh", "-c", "exit 0"}, Dir: t.TempDir()}
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	req.Host = "engine-a"
	l.record(t.Context(), run, req, gateCostKeptResult(exit))

	if len(ledger.runs) != 1 {
		t.Fatalf("process runs entered = %d, want 1", len(ledger.runs))
	}
	got := ledger.runs[0]
	if got.LongestStallUsec == nil || *got.LongestStallUsec != stall {
		t.Fatalf("process run's longest stall = %v, want %d us", got.LongestStallUsec, stall)
	}
	requireGateCostKept(t, "process run", got.Cost, gateCostKeptWant())
}

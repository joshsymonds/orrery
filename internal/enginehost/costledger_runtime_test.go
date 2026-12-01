package enginehost

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
)

// TestGateLedgerRecordsRunTime checks that a gate that ends on its own enters its run in the ledger with the run time from
// its launch under its grant to its end. The clock is injected: it reads the queue's time until the grant holds, so the
// time before the grant is not counted, then the launch's time as the gate launches, then the end's time as the gate
// ends. The entry's run time is the difference between the launch and the end, and its end is the end's time. A gate
// re-adopted after a restart is measured from its grant's stored start instead.
func TestGateLedgerRecordsRunTime(t *testing.T) {
	t.Parallel()
	queued := time.Unix(1700000000, 0)
	launchedAt := queued.Add(10 * time.Second)
	endedAt := launchedAt.Add(2*time.Second + 500*time.Millisecond)
	now := queued
	host := costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost()}
	run := costLedgerHeldGate(t, host)
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	ledger := &costLedgerFake{}
	run.Ledger = gateLedger{ledger: ledger, now: func() time.Time { return now }}
	run.Started = func(context.Context, string, string) error {
		now = launchedAt
		return nil
	}
	launched := run.launched
	run.launched = func() {
		launched()
		now = endedAt
	}
	result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
	if err != nil {
		t.Fatalf("runGrantedGate: %v", err)
	}
	if result.Exit != 0 {
		t.Fatalf("Exit = %d, want the gate's exit 0", result.Exit)
	}
	if len(ledger.runs) != 1 {
		t.Fatalf("ledger entries = %d, want 1", len(ledger.runs))
	}
	got := ledger.runs[0]
	if want := int64(2_500_000); got.RunUsec != want {
		t.Errorf("ledger run time = %d usec, want %d usec, from the launch to the end", got.RunUsec, want)
	}
	if !got.Ended.Equal(endedAt) {
		t.Errorf("ledger end = %v, want %v", got.Ended, endedAt)
	}

	// A gate re-adopted under grant-1 after its holder ended is measured from the grant's stored start to its end. A
	// start the ledger cannot read is unmeasured, and the gate is still entered.
	grantedAt := time.Unix(1700000100, 0)
	readoptEndedAt := grantedAt.Add(90 * time.Second)
	for _, tc := range []struct {
		name    string
		granted map[string]time.Time
		wantRun int64
	}{
		{
			name:    "re-adopted gate measured from its grant's stored start",
			granted: map[string]time.Time{"grant-1": grantedAt},
			wantRun: 90_000_000,
		},
		{name: "re-adopted gate whose start cannot be read is unmeasured", wantRun: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stateDir := gateShortStateDir(t)
			costLedgerEndedHolder(t, stateDir, "run-time", holder.Exit{
				Reason: holder.ReasonExited, Code: 0, Cost: gateCostKeptHolderCost(),
			})
			argv := []string{"/bin/sh", "-c", "exit 0"}
			req := costLedgerRequest(grants.KindCapture, argv)
			ledger := &costLedgerFake{granted: tc.granted}
			run := gateRun{
				Host: gateTestHost(), Argv: argv, Dir: t.TempDir(), Limit: time.Minute, Name: "run-time",
				StateDir: stateDir, Environ: gateEnv(),
				Ledger: gateLedger{ledger: ledger, now: func() time.Time { return readoptEndedAt }},
			}
			if _, err := readoptGrantedGate(t.Context(), &fakeGatePools{}, req, run, "grant-1"); err != nil {
				t.Fatalf("readoptGrantedGate: %v", err)
			}
			if len(ledger.runs) != 1 {
				t.Fatalf("ledger entries = %d, want 1", len(ledger.runs))
			}
			got := ledger.runs[0]
			if got.RunUsec != tc.wantRun {
				t.Errorf("ledger run time = %d usec, want %d usec", got.RunUsec, tc.wantRun)
			}
			if !got.Ended.Equal(readoptEndedAt) {
				t.Errorf("ledger end = %v, want %v", got.Ended, readoptEndedAt)
			}
		})
	}
}

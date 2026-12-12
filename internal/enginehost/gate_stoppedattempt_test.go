package enginehost

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stoppedAttemptDump is the line the stopped-attempt child prints once QUIT reaches it.
const stoppedAttemptDump = "dump after quit"

// stoppedAttemptScript is the child of the stopped-attempt tests. It traps QUIT, which a stop sends first, so the child
// prints its dump line and exits 0 once it is stopped. Its first attempt waits on nothing but
// signals, so a ruling ends it. An attempt that finds the first one's mark in $MARKER has been
// rerun, and ends at once with done.
const stoppedAttemptScript = `trap 'echo "` + stoppedAttemptDump + `"; exit 0' QUIT; ` +
	`if [ -e "$MARKER" ]; then echo done; exit 0; fi; ` +
	`echo running > "$MARKER"; sleep 3600 >/dev/null 2>&1 & wait`

// stoppedAttemptSeconds is the Unix time the stopped-attempt tests read the ledger's clock at, so no test reads a real
// clock.
const stoppedAttemptSeconds = 1700000000

// unrecordedHost is a host whose holders leave no readable exit record, as a holder killed before it wrote one leaves
// none. It launches and stops its holders as the local host does.
type unrecordedHost struct {
	*hostexec.Local
}

// ExitRecord reports that the holder of dir left no record.
func (unrecordedHost) ExitRecord(string) (hostexec.Exit, bool) {
	return hostexec.Exit{}, false
}

// stoppedAttemptLedger returns the gate ledger the stopped-attempt tests enter runs in: ledger, at
// stoppedAttemptSeconds.
func stoppedAttemptLedger(ledger *costLedgerFake) gateLedger {
	return gateLedger{ledger: ledger, now: func() time.Time { return time.Unix(stoppedAttemptSeconds, 0) }}
}

// stoppedAttemptGate returns the gate the stopped-attempt tests run: stoppedAttemptScript on host in dir, with
// marker in its environment. Each attempt's grant id is sent to starts as the attempt starts.
func stoppedAttemptGate(t *testing.T, host hostexec.Host, dir, marker string, starts chan<- string) gateRun {
	t.Helper()
	return gateRun{
		Host:     host,
		Argv:     []string{"/bin/sh", "-c", stoppedAttemptScript},
		Dir:      dir,
		Limit:    time.Minute,
		Environ:  gateEnv("MARKER=" + marker),
		StateDir: gateShortStateDir(t),
		Started: func(_ context.Context, grantID, _ string) error {
			starts <- grantID
			return nil
		},
	}
}

// requireStoppedRun fails unless run is the entry of an attempt a ruling stopped with choice and reason, which kept
// its output: its stop names the choice and the reason, and its stdout and key lines hold the dump its child wrote
// after QUIT.
func requireStoppedRun(t *testing.T, run store.ProcessRun, choice, reason string) {
	t.Helper()
	if run.Killed == nil || !*run.Killed {
		t.Errorf("stopped run killed = %v, want killed: a ruling's stop kills its attempt", run.Killed)
	}
	if run.StopChoice != choice || run.StopReason != reason || run.NoOutput {
		t.Errorf("stopped run names choice %q and reason %q, no output %t; want %q, %q and output kept",
			run.StopChoice, run.StopReason, run.NoOutput, choice, reason)
	}
	dumped := strings.Contains(run.Stdout, stoppedAttemptDump) && slices.Contains(run.KeyLines, stoppedAttemptDump)
	if !dumped {
		t.Errorf("stopped run keeps stdout %q and key lines %q, want the dump line %q in both",
			run.Stdout, run.KeyLines, stoppedAttemptDump)
	}
}

// TestStoppedAttemptRerunLeavesOneRunForEachAttempt: a ruling that reruns a gate leaves one process run for the
// attempt it stopped and one for the rerun. The stopped attempt's run names the rerun and the ruling's reason, keeps
// the dump its child wrote after QUIT, and has the exit its record gave. The rerun's run ends on its own, with no
// choice, and is the gate's result.
func TestStoppedAttemptRerunLeavesOneRunForEachAttempt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	ledger := &costLedgerFake{}
	run := stoppedAttemptGate(t, hostexec.NewLocal(), dir, marker, starts)
	run.Ledger = stoppedAttemptLedger(ledger)
	done := exceptionalRun(t, pools, gateGrantRequest(), run)

	first := exceptionalNextStart(t, starts, done)
	gateWaitFile(t, marker, nil)
	pools.rulings <- grants.RunStop{Grant: first, Reason: "past its failure point"}
	if got := exceptionalNextStart(t, starts, done); got != first {
		t.Fatalf("the rerun started on grant %q, want the grant the stop reclaimed, %q", got, first)
	}
	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if len(ledger.runs) != 2 {
		t.Fatalf("process runs entered = %d, want 2: the stopped attempt and the rerun", len(ledger.runs))
	}
	stopped := ledger.runs[0]
	requireStoppedRun(t, stopped, "rerun", "past its failure point")
	if stopped.Exit == nil || *stopped.Exit != 0 {
		t.Errorf("stopped run exit = %v, want the 0 its record gave", stopped.Exit)
	}
	if rerun := ledger.runs[1]; rerun.StopChoice != "" || rerun.StopReason != "" {
		t.Errorf("rerun's run names choice %q and reason %q, want none: it ended on its own",
			rerun.StopChoice, rerun.StopReason)
	}
	if out.result.Exit != 0 || out.result.Reason != "" || !strings.Contains(out.result.Stdout, "done") {
		t.Errorf("result = exit %d, reason %q, stdout %q; want the rerun's exit 0 with no reason and its output",
			out.result.Exit, out.result.Reason, out.result.Stdout)
	}
	if out.result.Run != 2 {
		t.Errorf("result Run = %d, want the rerun's run, 2", out.result.Run)
	}
}

// TestStoppedAttemptMoveNamesItsChoice: a ruling that moves a gate leaves the attempt it stopped in the ledger as a
// move with the ruling's reason, entered from the place it ran before the move, with its output kept. The moved
// attempt is a run of its own, on the host the gate moved to.
func TestStoppedAttemptMoveNamesItsChoice(t *testing.T) {
	t.Parallel()
	dirA := t.TempDir()
	dirB := t.TempDir()
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gpu"))
	marker := filepath.Join(t.TempDir(), "marker")
	hostA := newExceptionalHost()
	hostB := newExceptionalHost()
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	ledger := &costLedgerFake{}
	run := stoppedAttemptGate(t, hostA, dirA, marker, starts)
	run.Environ = append(run.Environ, "XDG_CONFIG_HOME="+home)
	run.Ledger = stoppedAttemptLedger(ledger)
	run.Move = func(_ context.Context, host string) (gateMoved, error) {
		return gateMoved{Name: host, Host: hostB, Dir: dirB}, nil
	}
	done := exceptionalRun(t, pools, gateGrantRequest(), run)

	first := exceptionalNextStart(t, starts, done)
	gateWaitFile(t, marker, nil)
	pools.rulings <- grants.RunStop{Grant: first, Host: "b", Reason: "past its disaster point"}
	exceptionalNextStart(t, starts, done)
	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if len(ledger.runs) != 2 {
		t.Fatalf("process runs entered = %d, want 2: the stopped attempt and the moved attempt", len(ledger.runs))
	}
	stopped := ledger.runs[0]
	requireStoppedRun(t, stopped, "move", "past its disaster point")
	if stopped.Workspace != dirA {
		t.Errorf("stopped run's workspace = %q, want the place it ran in before the move, %q", stopped.Workspace, dirA)
	}
	if rerun := ledger.runs[1]; rerun.StopChoice != "" {
		t.Errorf("moved attempt's run names choice %q, want none: it ended on its own", rerun.StopChoice)
	}
	if out.result.Exit != 0 || !strings.Contains(out.result.Stdout, "done") {
		t.Errorf("result = exit %d, stdout %q; want the moved attempt's exit 0 and its output",
			out.result.Exit, out.result.Stdout)
	}
	if got := <-hostB.launched; got != dirB {
		t.Errorf("the moved attempt launched in %q, want the directory Move returned, %q", got, dirB)
	}
}

// TestStoppedAttemptEndedByRulingHoldsItsOutput: a ruling that ends a gate gives the gate a result built from its
// stopped attempt's exit record, so the result and the run the attempt is entered as hold the same key lines and the
// dump its child wrote after QUIT. The attempt is entered once, as a stop, with the ruling's reason, and the result
// reads as a kill.
func TestStoppedAttemptEndedByRulingHoldsItsOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	ledger := &costLedgerFake{}
	run := stoppedAttemptGate(t, hostexec.NewLocal(), dir, marker, starts)
	run.Ledger = stoppedAttemptLedger(ledger)
	done := exceptionalRun(t, pools, gateGrantRequest(), run)

	first := exceptionalNextStart(t, starts, done)
	gateWaitFile(t, marker, nil)
	pools.rulings <- grants.RunStop{Grant: first, End: true, Reason: "over its budget"}
	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if !out.result.TimedOut || out.result.Exit != -1 {
		t.Errorf("result = timed out %t, exit %d; want a kill, timed out with exit -1",
			out.result.TimedOut, out.result.Exit)
	}
	if want := "stopped by a ruling: over its budget"; out.result.Reason != want {
		t.Errorf("Reason = %q, want %q", out.result.Reason, want)
	}
	dumped := strings.Contains(out.result.Stdout, stoppedAttemptDump) &&
		slices.Contains(out.result.KeyLines, stoppedAttemptDump)
	if !dumped {
		t.Errorf("result stdout %q and key lines %q, want the dump line in both",
			out.result.Stdout, out.result.KeyLines)
	}
	if !out.result.outputKept || out.result.stopReason != "over its budget" {
		t.Errorf("result outputKept %t and stop reason %q, want the output kept and the ruling's reason",
			out.result.outputKept, out.result.stopReason)
	}
	if len(ledger.runs) != 1 {
		t.Fatalf("process runs entered = %d, want 1: the stopped attempt alone", len(ledger.runs))
	}
	entered := ledger.runs[0]
	requireStoppedRun(t, entered, "stop", "over its budget")
	if entered.Stdout != out.result.Stdout || !slices.Equal(entered.KeyLines, out.result.KeyLines) {
		t.Errorf("run keeps stdout %q and key lines %q, want the result's %q and %q",
			entered.Stdout, entered.KeyLines, out.result.Stdout, out.result.KeyLines)
	}
	if out.result.Run != 1 {
		t.Errorf("result Run = %d, want the stopped attempt's run, 1", out.result.Run)
	}
	if n := len(pools.requested()); n != 1 {
		t.Errorf("Acquire was called %d times, want 1: the ruling ends the gate with no rerun", n)
	}
}

// TestStoppedAttemptWithoutRecordIsEnteredWithNoOutput: an attempt a ruling stops whose holder left no readable exit
// record is entered with its choice and its reason, and no output: its exit is -1, and its row says none was kept.
// The gate the ruling ended reads with no output too.
func TestStoppedAttemptWithoutRecordIsEnteredWithNoOutput(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "marker")
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	starts := make(chan string, 4)
	ledger := &costLedgerFake{}
	run := stoppedAttemptGate(t, unrecordedHost{Local: hostexec.NewLocal()}, dir, marker, starts)
	run.Ledger = stoppedAttemptLedger(ledger)
	done := exceptionalRun(t, pools, gateGrantRequest(), run)

	first := exceptionalNextStart(t, starts, done)
	gateWaitFile(t, marker, nil)
	pools.rulings <- grants.RunStop{Grant: first, End: true, Reason: "its holder went quiet"}
	out := <-done
	if out.err != nil {
		t.Fatalf("runGrantedGate: %v", out.err)
	}
	if out.result.outputKept || out.result.Stdout != "" || len(out.result.KeyLines) != 0 {
		t.Errorf("result keeps stdout %q and key lines %q with output kept %t, want none",
			out.result.Stdout, out.result.KeyLines, out.result.outputKept)
	}
	if out.result.Exit != -1 || !out.result.TimedOut ||
		out.result.Reason != "stopped by a ruling: its holder went quiet" {
		t.Errorf("result = exit %d, timed out %t, reason %q; want a kill, exit -1, stopped by its ruling",
			out.result.Exit, out.result.TimedOut, out.result.Reason)
	}
	if len(ledger.runs) != 1 {
		t.Fatalf("process runs entered = %d, want 1", len(ledger.runs))
	}
	entered := ledger.runs[0]
	if entered.StopChoice != "stop" || entered.StopReason != "its holder went quiet" || !entered.NoOutput {
		t.Errorf("run names choice %q and reason %q, no output %t; want stop, its reason and none kept",
			entered.StopChoice, entered.StopReason, entered.NoOutput)
	}
	if entered.Exit == nil || *entered.Exit != -1 {
		t.Errorf("run exit = %v, want -1: no record gave one", entered.Exit)
	}
	if entered.Stdout != "" || entered.Stderr != "" || len(entered.KeyLines) != 0 || entered.Cost != nil {
		t.Errorf("run keeps stdout %q, stderr %q, key lines %q and cost %v, want none",
			entered.Stdout, entered.Stderr, entered.KeyLines, entered.Cost)
	}
	if out.result.Run != 1 {
		t.Errorf("result Run = %d, want the stopped attempt's run, 1", out.result.Run)
	}
}

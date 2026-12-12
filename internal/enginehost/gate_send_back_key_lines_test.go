package enginehost

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// gateSendBackPreamble is how many lines the hung gate prints before its timeout dump, so the hung test's name is not
// among the head lines a stream keeps.
const gateSendBackPreamble = 20

// gateSendBackDump is how many lines of goroutine dump the hung gate prints after its running-tests list: more than 8 KiB,
// so the stdout tail a check keeps holds none of the list.
const gateSendBackDump = 200

// TestGateSendBackKeyLinesNameTheHungTest runs a writing step whose gate prints a go test timeout dump: a panic block whose
// running-tests list names the hung test, then more than 8 KiB of goroutine dump. The check keeps the list as key lines of
// the gate's whole output, which its tails cut off, so the send-back names the hung test, the round log the whole output
// is kept in, and the step check command that reads that log.
func TestGateSendBackKeyLinesNameTheHungTest(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, fmt.Sprintf(
		`i=1; while [ $i -le %d ]; do echo "=== RUN   TestBefore$i"; i=$((i + 1)); done; `+
			`printf 'panic: test timed out after 10m0s\nrunning tests:\n\tTestHungGate (10m0s)\n\n'; `+
			`i=1; while [ $i -le %d ]; do echo "goroutine $i [chan receive]: testing.(*T).Run filler filler"; `+
			`i=$((i + 1)); done; exit 1`,
		gateSendBackPreamble, gateSendBackDump))
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)
	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	gateCheck := stepDoneCheck(t, stepDoneRoundChecks(f.row(t).Checks, 1), stepLoopGateName)
	if strings.Contains(gateCheck.Stdout, "TestHungGate") || !strings.Contains(
		strings.Join(gateCheck.KeyLines, "\n"), "TestHungGate",
	) {
		t.Fatalf("gate check stdout %q, key lines %q: want the tail to cut the hung test and its key lines to name it",
			gateCheck.Stdout, gateCheck.KeyLines)
	}
	logPath := filepath.Join(f.run.stateDir, gateLogsName, stepLoopID, "round-1.log")
	if gateCheck.Log != logPath {
		t.Fatalf("gate check log = %q, want %q", gateCheck.Log, logPath)
	}

	continued := f.sessions.continuedTexts()
	if len(continued) == 0 {
		t.Fatal("Continue was never called, want the failed gate sent back")
	}
	for _, want := range []string{
		"TestHungGate",
		logPath,
		"the orrery MCP tool step_check",
		"`orrery tool step_check` and " + fmt.Sprintf(`{"id":%q,"check":%q,"round":1}`, stepLoopID, stepLoopGateName),
	} {
		if !strings.Contains(continued[0], want) {
			t.Errorf("send-back %q does not name %q", continued[0], want)
		}
	}
}

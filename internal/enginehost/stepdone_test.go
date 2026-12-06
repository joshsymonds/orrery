package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepDoneOwned is the one repo-relative path a writing step in these tests owns.
const stepDoneOwned = "pkg/owned.txt"

// stepDoneScript writes a gate script whose body follows a shebang and returns its path.
func stepDoneScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gate.sh")
	exectest.WriteFile(t, path, []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	return path
}

// stepDoneWriting returns a configure func that makes the fixture's step a writing step in dir, starting at start,
// that owns stepDoneOwned and runs gate with limit, holding the grant of its needs from pools.
func stepDoneWriting(dir, start string, gate []string, limit time.Duration, pools *fakeGatePools) func(*stepRunConfig) {
	return func(cfg *stepRunConfig) {
		cfg.writing = true
		cfg.dir = dir
		cfg.start = start
		cfg.owned = []string{stepDoneOwned}
		cfg.gate = gate
		cfg.gateLimit = limit
		cfg.pools = pools
		cfg.grant = gateGrantRequest()
		cfg.environ = gateEnv("TMUX=/tmp/unused,1,0", "TMUX_PANE=%1")
	}
}

// newStepDoneFixture returns a step loop fixture whose step is configured by configure before its run starts.
func newStepDoneFixture(t *testing.T, configure func(*stepRunConfig)) *stepLoopFixture {
	t.Helper()
	f := newStepLoopFixture(t, nil)
	cfg := f.run.stepRunConfig
	configure(&cfg)
	f.run = newStepRun(cfg)
	return f
}

// stepDoneRepo returns a repo under t.TempDir() with its base commit as the start revision.
func stepDoneRepo(t *testing.T) (dir, start string) {
	t.Helper()
	dir = stepGitTestRepo(t)
	start = stepGitTestRun(t, dir, "rev-parse", "HEAD")
	return dir, start
}

// stepDoneReturn is a done return that names commit as its top-level commit.
func stepDoneReturn(commit string) session.TurnEnded {
	raw := fmt.Sprintf(`{"status":%q,"commit":%q}`, stepLoopDone, commit)
	return session.TurnEnded{StructuredOutput: json.RawMessage(raw)}
}

// stepDoneRoundChecks returns the checks stored for round, in the order they were stored.
func stepDoneRoundChecks(checks []store.StepCheck, round int) []store.StepCheck {
	var out []store.StepCheck
	for _, c := range checks {
		if c.Round == round {
			out = append(out, c)
		}
	}
	return out
}

// stepDoneNames returns the names of checks in order.
func stepDoneNames(checks []store.StepCheck) []string {
	names := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
	}
	return names
}

// stepDoneCheck returns the check named name among checks and fails the test if it is absent.
func stepDoneCheck(t *testing.T, checks []store.StepCheck, name string) store.StepCheck {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check named %q in %+v", name, checks)
	return store.StepCheck{}
}

func TestStepDoneCleanOwnedCommitAndGreenGateEndDone(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	marker := filepath.Join(t.TempDir(), "environ")
	gate := stepDoneScript(t, fmt.Sprintf(`printf '%%s\n' "${TMUX-unset}" > %q; echo green`, marker))
	pools := &fakeGatePools{}
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, pools))
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	wantNames := []string{
		stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepGitOwnedName, stepLoopGateName,
	}
	if got := stepDoneNames(row.Checks); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("checks = %v, want %v", got, wantNames)
	}
	for _, c := range row.Checks {
		if c.Round != 1 || !c.OK {
			t.Errorf("check %+v, want round 1 passing", c)
		}
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a green done return, want 0", len(got))
	}
	environ, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("gate did not run: %v", err)
	}
	if strings.TrimSpace(string(environ)) != "unset" {
		t.Errorf("gate saw TMUX = %q, want it removed", environ)
	}
	requests := pools.requested()
	if len(requests) != 1 {
		t.Fatalf("Acquire called %d times for the gate, want 1", len(requests))
	}
	if want := gateGrantRequest().Needs; !reflect.DeepEqual(requests[0].Needs, want) {
		t.Errorf("gate requested Needs %v, want %v", requests[0].Needs, want)
	}
}

func TestStepDoneGateRedThenGreenContinuesOnceNamingGate(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	marker := filepath.Join(t.TempDir(), "ran-once")
	gate := stepDoneScript(t, fmt.Sprintf(`if [ -e %[1]q ]; then echo green; exit 0; fi
touch %[1]q; echo red; exit 1`, marker))
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 {
		t.Fatalf("Continue called %d times, want 1", len(continued))
	}
	if !strings.Contains(continued[0], stepLoopGateName) {
		t.Errorf("Continue text %q does not name the gate check", continued[0])
	}
	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
	gateRed := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopGateName)
	if gateRed.OK || !strings.Contains(gateRed.Detail, "gate exited 1") || gateRed.Stdout != "red\n" {
		t.Errorf("round 1 gate check = %+v, want a failing exit 1 with the stdout tail red", gateRed)
	}
	for _, c := range stepDoneRoundChecks(row.Checks, 2) {
		if !c.OK {
			t.Errorf("round 2 check %+v, want passing", c)
		}
	}
	if got := len(stepDoneRoundChecks(row.Checks, 2)); got != 6 {
		t.Errorf("round 2 stored %d checks, want 6", got)
	}
}

// TestStepDoneGateKeepsStdoutAndStderrApart runs a writing step whose gate prints distinct stdout and stderr and fails. The
// gate check stores the two tails apart with no tail in its detail, and the send-back and the checks_failed reason name
// each tail with its label.
func TestStepDoneGateKeepsStdoutAndStderrApart(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, `printf 'out-%s\n' tail; printf 'err-%s\n' tail >&2; exit 1`)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	gateCheck := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopGateName)
	if gateCheck.Stdout != "out-tail\n" || gateCheck.Stderr != "err-tail\n" {
		t.Errorf("gate check stdout %q stderr %q, want the two tails kept apart", gateCheck.Stdout, gateCheck.Stderr)
	}
	if !strings.HasSuffix(gateCheck.Detail, "; gate exited 1") {
		t.Errorf("gate check detail = %q, want the exit and no tail", gateCheck.Detail)
	}
	continued := f.sessions.continuedTexts()
	if len(continued) == 0 {
		t.Fatal("Continue was never called, want the failed gate sent back")
	}
	for _, want := range []string{"stdout tail: out-tail", "stderr tail: err-tail"} {
		if !strings.Contains(continued[0], want) {
			t.Errorf("Continue text %q does not carry %q", continued[0], want)
		}
		if !strings.Contains(row.Reason, want) {
			t.Errorf("reason %q does not carry %q", row.Reason, want)
		}
	}
}

func TestStepDoneUnownedPathSendsBackOwnedAndRunsNoGate(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	sentinel := filepath.Join(t.TempDir(), "gate-ran")
	gate := stepDoneScript(t, fmt.Sprintf("touch %q", sentinel))
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("gate ran for a return with an unowned path, want no gate run")
	}
	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	if !strings.Contains(row.Reason, stepGitOwnedName) {
		t.Errorf("reason %q does not name the owned check", row.Reason)
	}
	for _, text := range f.sessions.continuedTexts() {
		if !strings.Contains(text, stepGitOwnedName) {
			t.Errorf("Continue text %q does not name the owned check", text)
		}
	}
	for round := 1; round <= stepLoopRepeatRounds; round++ {
		checks := stepDoneRoundChecks(row.Checks, round)
		if got := len(checks); got != 5 {
			t.Errorf("round %d stored %d checks, want 5 with no gate: %+v", round, got, checks)
		}
		owned := stepDoneCheck(t, checks, stepGitOwnedName)
		if owned.OK || !strings.Contains(owned.Detail, "other/outside.txt") {
			t.Errorf("round %d owned check = %+v, want a failure naming the path", round, owned)
		}
	}
}

func TestStepDoneGateOverLimitFailsGateNamingLimit(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, "sleep 30")
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, 200*time.Millisecond, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	gateCheck := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepLoopGateName)
	if gateCheck.OK || !strings.Contains(gateCheck.Detail, "200ms") {
		t.Errorf("gate check = %+v, want a failure naming the 200ms limit", gateCheck)
	}
	if !strings.Contains(row.Reason, stepLoopGateName) {
		t.Errorf("reason %q does not name the gate check", row.Reason)
	}
}

func TestStepDoneReadOnlyDoneReturnEndsDoneWithSchemaCheckOnly(t *testing.T) {
	t.Parallel()
	gate := stepDoneScript(t, "exit 1")
	pools := &fakeGatePools{}
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.writing = false
		cfg.dir = "/nonexistent/not-a-repo"
		cfg.start = "HEAD"
		cfg.owned = []string{stepDoneOwned}
		cfg.gate = []string{gate}
		cfg.gateLimit = time.Minute
		cfg.pools = pools
		cfg.grant = gateGrantRequest()
	})
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
	want := []store.StepCheck{{Round: 1, Name: stepLoopSchemaName, OK: true}}
	if !reflect.DeepEqual(row.Checks, want) {
		t.Errorf("checks = %+v, want only the schema check %+v", row.Checks, want)
	}
	if got := pools.requested(); len(got) != 0 {
		t.Errorf("read-only done return requested %d grants, want no gate run", len(got))
	}
}

func TestStepDoneGateWithoutPoolsEndsFailedBeforeRunning(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	sentinel := filepath.Join(t.TempDir(), "gate-ran")
	gate := stepDoneScript(t, fmt.Sprintf("touch %q", sentinel))
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.writing = true
		cfg.dir = dir
		cfg.start = start
		cfg.owned = []string{stepDoneOwned}
		cfg.gate = []string{gate}
		cfg.gateLimit = time.Minute
	})
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("gate ran with no pools, want it refused")
	}
	row := f.row(t)
	if row.End != stepLoopEndFailed {
		t.Fatalf("end = %q, want failed", row.End)
	}
	if !strings.Contains(row.Reason, errGateNoPools.Error()) {
		t.Errorf("reason %q does not name the missing pools %q", row.Reason, errGateNoPools)
	}
}

func TestStepDoneGateErrorFromEndedCtxStoresNoEnd(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	started := filepath.Join(t.TempDir(), "started")
	gate := stepDoneScript(t, fmt.Sprintf("echo started > %q; sleep 30", started))
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := f.runOn(ctx)

	f.run.Return(stepDoneReturn(commit))
	gateWaitFile(t, started, done)
	cancel()
	waitRunEnd(t, done)

	f.assertNoEndAfterCancel(t)
}

func TestStepDoneNonStringCommitSendsBackHeadAndReadOnlyIgnoresIt(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	bad := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE","commit":123}`)}
	f.run.Return(bad)
	waitUntil(
		t,
		engineOf(f.run),
		"the bad commit is sent back",
		func() bool { return len(f.sessions.continuedTexts()) == 1 },
	)
	if text := f.sessions.continuedTexts()[0]; !strings.Contains(text, stepGitHeadName) {
		t.Errorf("Continue text %q does not name the head check", text)
	}
	f.run.Return(stepDoneReturn(start))
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("writing end = %q, want done after the good return", row.End)
	}
	if head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName); head.OK {
		t.Errorf("round 1 head check = %+v, want a failure for a non-string commit", head)
	}

	ro := newStepDoneFixture(t, func(cfg *stepRunConfig) { cfg.writing = false })
	_, roDone := ro.start(t)
	ro.run.Return(bad)
	waitRunEnd(t, roDone)
	if got := ro.row(t); got.End != stepLoopEndDone {
		t.Fatalf("read-only end = %q, want done for a non-string commit", got.End)
	}
}

func TestStepDoneFallbackEndsDone(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName)
	if !head.OK || head.Detail != "HEAD is "+commit {
		t.Errorf("round 1 head check = %+v, want passing at HEAD %s", head, commit)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a green fallback return, want 0", len(got))
	}
}

func TestStepDoneFallbackAtStart(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	checks := stepDoneRoundChecks(row.Checks, 1)
	for _, name := range []string{stepGitHeadName, stepGitOwnedName} {
		c := stepDoneCheck(t, checks, name)
		if c.OK || !strings.Contains(c.Detail, `commit "" does not resolve`) {
			t.Errorf("round 1 %s check = %+v, want a failure for commit \"\"", name, c)
		}
	}
}

func TestStepDoneNamedGoverns(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(start))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName)
	if want := fmt.Sprintf("HEAD is %s, want %s", commit, start); head.OK || head.Detail != want {
		t.Errorf("round 1 head check = %+v, want failure %q", head, want)
	}
}

func TestStepDoneFallbackOwned(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	owned := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitOwnedName)
	want := "changed paths outside owned: other/outside.txt; " +
		"take those files out of the commit or declare each in declared_files with its reason, " +
		"and the work in the worktree is kept"
	if owned.OK || owned.Detail != want {
		t.Errorf("round 1 owned check = %+v, want failure %q", owned, want)
	}
}

// stepGateLogLines is how many numbered lines the log test's gate prints to stdout: more than its check's tail holds.
const stepGateLogLines = 2000

// TestStepDoneFailedGateKeepsItsOutputInALog runs a writing step whose gate prints more stdout than a check keeps,
// writes a synthetic credential to stderr, and exits 1. The gate check keeps the newest lines of stdout as its tail,
// from the start of a line, and names the log under the gate state directory that keeps the whole of both streams,
// each redacted, once the gate's holder is gone.
func TestStepDoneFailedGateKeepsItsOutputInALog(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, fmt.Sprintf(
		`i=1; while [ $i -le %d ]; do echo "line $i"; i=$((i + 1)); done; `+
			`echo 'Authorization: synthetic-secret-value' >&2; echo err-tail >&2; exit 1`, stepGateLogLines))
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)
	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	gateCheck := stepDoneCheck(t, stepDoneRoundChecks(f.row(t).Checks, 1), stepLoopGateName)
	if gateCheck.OK || !strings.HasSuffix(gateCheck.Detail, "; gate exited 1") {
		t.Fatalf("gate check = %+v, want a failure that exited 1", gateCheck)
	}
	var stdout strings.Builder
	for i := 1; i <= stepGateLogLines; i++ {
		fmt.Fprintf(&stdout, "line %d\n", i)
	}
	if len(gateCheck.Stdout) > stepGateCheckTail || !strings.HasPrefix(gateCheck.Stdout, "line ") ||
		!strings.HasSuffix(stdout.String(), "\n"+gateCheck.Stdout) {
		t.Errorf("gate check stdout = %d bytes from %q, want the newest whole lines, at most %d bytes",
			len(gateCheck.Stdout), gateCheck.Stdout[:min(len(gateCheck.Stdout), 16)], stepGateCheckTail)
	}
	if want := "Authorization: [redacted]\nerr-tail\n"; gateCheck.Stderr != want {
		t.Errorf("gate check stderr = %q, want %q", gateCheck.Stderr, want)
	}

	if want := filepath.Join(f.run.stateDir, gateLogsName, stepLoopID, "round-1.log"); gateCheck.Log != want {
		t.Fatalf("gate check log = %q, want %q", gateCheck.Log, want)
	}
	logged, err := os.ReadFile(gateCheck.Log)
	if err != nil {
		t.Fatalf("read the gate log: %v", err)
	}
	if want := "== stdout ==\n" + stdout.String() + "== stderr ==\nAuthorization: [redacted]\nerr-tail\n"; string(
		logged,
	) != want {
		t.Errorf("gate log = %d bytes, want both streams whole and redacted, %d bytes", len(logged), len(want))
	}
}

// TestStepDonePassingGateKeepsNoLog runs a writing step whose gate prints and passes. Its check names no log, and no
// log is written.
func TestStepDonePassingGateKeepsNoLog(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := stepDoneScript(t, "echo passing; exit 0")
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)
	f.run.Return(stepDoneReturn(commit))
	waitRunEnd(t, done)

	gateCheck := stepDoneCheck(t, stepDoneRoundChecks(f.row(t).Checks, 1), stepLoopGateName)
	if !gateCheck.OK || gateCheck.Log != "" {
		t.Fatalf("gate check = %+v, want a pass that names no log", gateCheck)
	}
	if _, err := os.Stat(filepath.Join(f.run.stateDir, gateLogsName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("gate logs directory after a passing gate: %v, want none", err)
	}
}

// stepDoneUnownedWriting returns a configure func that makes the fixture's step an Unowned writing step in dir, starting at
// start, that runs gate and owns no path. Its done returns skip the owned check and run gate as an owned step's do.
func stepDoneUnownedWriting(dir, start string, gate []string, pools *fakeGatePools) func(*stepRunConfig) {
	configure := stepDoneWriting(dir, start, gate, time.Minute, pools)
	return func(cfg *stepRunConfig) {
		configure(cfg)
		cfg.owned = nil
		cfg.unowned = true
	}
}

func TestStepUnownedDoneReturnSkipsOwnedCheckAndRunsGate(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	sentinel := filepath.Join(t.TempDir(), "gate-ran")
	gate := stepDoneScript(t, fmt.Sprintf("touch %q", sentinel))
	f := newStepDoneFixture(t, stepDoneUnownedWriting(dir, start, []string{gate}, &fakeGatePools{}))
	_, done := f.start(t)

	// Returns after the run ends are no-ops, so a run that still fails its owned check ends checks_failed here and the
	// assertions below fail, rather than the run waiting on a return that never comes.
	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done %s", row.End, row.Status, stepLoopDone)
	}
	wantNames := []string{stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepLoopGateName}
	if got := stepDoneNames(row.Checks); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("checks = %v, want %v with no owned check", got, wantNames)
	}
	for _, c := range row.Checks {
		if !c.OK {
			t.Errorf("check %+v failed, want every check passing for an Unowned done return", c)
		}
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("gate did not run for an Unowned done return: %v", err)
	}
}

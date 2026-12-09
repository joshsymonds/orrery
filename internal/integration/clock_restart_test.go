package integration_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// clearWaitLog is the text a clear of a stopped holder carries when the host it clears on holds no open take any more,
// so no Result of the session's stop can come (see fleetctl's AwaitStops). orreryd logs the clear with it.
const clearWaitLog = "the host holds no take, so no Result comes"

// clearDeadlineLog is the text the same clear carries when it ends on its bound, clearTimeout, instead.
const clearDeadlineLog = "context deadline exceeded"

// TestClockOrrerydRestart proves that orreryd stops and restarts as the kill tests stop and restart it without waiting
// out a bound on the real clock. The first orreryd runs on the wall clock, as the kill tests' first orreryd does, and
// runs a step to done. Its stop clears the step's holder, and that clear ends on the host's take closing, not on
// clearTimeout. The restart runs on the test's driven clock and restores a grant of the controller's host, whose node
// cannot answer before the session socket listens. Its first host call, the restore's ask, stays open while the test
// holds the clock still, and ends once the test advances the clock past the ask's bound.
func TestClockOrrerydRestart(t *testing.T) {
	t.Parallel()
	r := newStepReadoptRig(t)
	// The turn returns at once and the gate is the next thing the step runs, as in the gate test.
	stepReadoptTouch(t, r.turnRelease)
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	id := r.startStep(t)
	t.Cleanup(func() { clearHolder(t, filepath.Join(r.stateDir, "holders", id)) })
	t.Cleanup(func() { clearHolder(t, r.gateHolder(t, id)) })
	waitUntil(t, func() bool { return gateRunCount(t, r.gateRuns) > 0 })
	stepReadoptTouch(t, r.gateRelease)
	r.requireDone(t, r.awaitEnd(t, daemon, id))

	wantExit(t, daemon.stop(t), 0)
	cleared := clearLine(daemon.stderr.String(), id)
	if cleared == "" {
		t.Fatalf("orreryd's stop logged no clear of step %s's holder; stderr %q", id, daemon.stderr.String())
	}
	if !strings.Contains(cleared, clearWaitLog) || strings.Contains(cleared, clearDeadlineLog) {
		t.Fatalf("the clear of step %s's holder did not end on the host's take closing, want %q: %s",
			id, clearWaitLog, cleared)
	}
	t.Logf("orreryd stopped; the clear of step %s's holder ended on the host's take closing, not on clearTimeout: %s",
		id, cleared)

	// The restart restores a grant of the controller's host, so its first host call is that grant's ask.
	seedControllerGrant(t, r.f)
	driver := newClockDriver(t)
	args := []string{
		"-L",
		r.f.server,
		"--socket",
		r.f.socket,
		"--claude",
		r.f.fakeClaude,
		"--sessions",
		"--session-shell",
		r.f.shell,
		"--holder-scope",
		r.scope,
	}
	restarted := startBinary(t, "orreryd", clockEnv(r.f.env, driver), args...)
	// The wait ends once orreryd has armed the ask, or at once when orreryd exits.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-restarted.done
		cancel()
	}()
	held := driver.Now()
	length, err := driver.AwaitWait(ctx, hostAskBound)
	if err != nil {
		t.Fatalf("restarted orreryd armed no ask of %v on the test clock: %v; stderr %q",
			hostAskBound, err, restarted.stderr.String())
	}
	if strings.Contains(restarted.stderr.String(), hostNoAnswerLog) {
		t.Fatalf("restarted orreryd's ask ended while the test held its clock at %v; stderr %q",
			held, restarted.stderr.String())
	}
	t.Logf("restarted orreryd's first host call, the restore's ask, is armed as a wait of %v and still open "+
		"while the test holds its clock at %v", length, held)
	if err = driver.Advance(length); err != nil {
		t.Fatalf("advance the test clock past the ask: %v", err)
	}
	waitUntil(t, func() bool { return strings.Contains(restarted.stderr.String(), hostNoAnswerLog) })
	t.Logf("restarted orreryd's first host call ended once the test advanced its clock to %v: %s",
		driver.Now(), logLineWith(restarted.stderr.String(), hostNoAnswerLog))

	restarted.waitForListener(t, r.f.socket)
	restarted.waitForStoreOpen(t)
	restarted.waitForListener(t, r.f.sessions)
	wantExit(t, restarted.stop(t), 0)
}

// clearLine returns the line of log that reports the clear of session id's holder, or "" when there is none.
func clearLine(log, id string) string {
	for line := range strings.Lines(log) {
		if strings.Contains(line, `msg="clear holder"`) && strings.Contains(line, id) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// logLineWith returns the first line of log that holds text, or "" when none does.
func logLineWith(log, text string) string {
	for line := range strings.Lines(log) {
		if strings.Contains(line, text) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

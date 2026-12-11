package integration_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The marks that tell the one-shot runs the test holds apart, by the argv each carries: a step judge's schema names
// verdict, a done judge's names needed, and a summary run passes --max-turns 1, which no other run passes. Haiku's
// runs, a session's title and headline among them, pass --system-prompt too, with --max-turns 3 and a schema of their
// own, so they are not held.
const (
	stepJudgeMark = `"verdict"`
	doneJudgeMark = `"needed"`
	summaryMark   = "--max-turns 1"
)

// printHeldScript is a claude whose step judge, done judge and summary runs, one-shot runs that save no session,
// append a line with their pid and argv, its newlines made spaces, to print.pids beside it and then become a sleep that
// only a signal ends, as a slow real run is when systemd stops orreryd. Every other run, a session's, a session
// title's or headline's, and the step's purpose run among them, is the engine's fake claude, which the script's one
// argument names: haiku's runs hold --system-prompt too, so matching that flag would hold them all.
const printHeldScript = `#!/bin/sh
D=$(dirname "$0")
case " $* " in
*" --no-session-persistence "*)
	case " $* " in
	*'"verdict"'*|*'"needed"'*|*" --max-turns 1 "*)
		printf '%%s\n' "$$ $(printf '%%s' "$*" | tr '\n' ' ')" >> "$D/print.pids"
		cat > /dev/null
		exec sleep 1000
		;;
	esac
	;;
esac
exec %s "$@"
`

// TestOrrerydStopEndsWithJudgesAndSummaryInFlight stops orreryd as systemd does, with a step's judge run, a pane's
// summary run and that pane's done judge all in flight: SIGTERM to orreryd and to every process of its unit, which
// takes the runs, while the step's session runs on under its holder's scope. The forced order: the step's turn returns
// done, so its loop calls the judge, which holds; a prompt starts the pane's summary run, which holds; the pane's
// Stop routes a done notice whose judge holds; only then does the stop come. orreryd must exit 0, having logged every
// shutdown phase it started done.
func TestOrrerydStopEndsWithJudgesAndSummaryInFlight(t *testing.T) {
	t.Parallel()
	r := newStepReadoptRig(t)
	claude := filepath.Join(r.f.root, "claude-held")
	writeFile(t, claude, fmt.Sprintf(printHeldScript, shellQuote(r.f.fakeClaude)), 0o700)
	r.f.fakeClaude = claude
	pids := filepath.Join(r.f.root, "print.pids")
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope, "--judge-delay", judgeDelay)
	t.Cleanup(func() { clearHolders(t, r.stateDir) })

	resp, err := r.steps().StartStep(t.Context(), r.startRequest(t, &v1.StartStepRequest{
		Agent: stepReadoptAgent, Prompt: stepReadoptPrompt, Schema: stepReadoptSchema, Workspace: r.worktree,
		OwnedPaths: []string{stepReadoptOwned},
	}))
	if err != nil {
		t.Fatalf("start step: %v", err)
	}
	id := resp.Msg.GetId()
	stepReadoptTouch(t, r.turnRelease)
	waittest.Until(t, daemon.done, "the step's judge run", func() bool {
		return r.step(t, id).GetStage() == store.StepStageJudge && heldRun(t, pids, stepJudgeMark)
	})

	client, err := tmuxctl.New(tmuxctl.Server{Name: r.f.server})
	if err != nil {
		t.Fatalf("tmux client: %v", err)
	}
	out, err := client.Run(t.Context(), "list-panes", "-t", "s1", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	pane := strings.TrimSpace(out)
	// The session's home is the rig's HOME, which the daemon reads its session registry under.
	// The pane's directory lies under the rig's root, which the controller's node admits, as a pane's repository does on the
	// controller: a directory outside it is refused when the pane's context is stamped, so its done judge never runs.
	paneDir := filepath.Join(r.f.root, "pane")
	if err = os.MkdirAll(paneDir, 0o700); err != nil {
		t.Fatalf("make the pane's directory: %v", err)
	}
	session := startClaudeSession(t, client, filepath.Join(r.f.root, "home"), pane, paneDir)
	session.submitPrompt(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	waittest.Until(t, daemon.done, "the pane's summary run", func() bool { return heldRun(t, pids, summaryMark) })
	// The pane's turn ends and routes a done notice. That notice's done judge waits for the pane's Stop summary, which
	// waits for the summary run in flight, so the test ends each summary run by a signal in turn: the working run, then
	// the Stop summary it starts. Only then does the done judge run, and it holds.
	session.finishTurn(t, "the pane's turn ended")
	signalHeldRun(t, daemon, pids, summaryMark, 1)
	signalHeldRun(t, daemon, pids, summaryMark, 2)
	waittest.Until(t, daemon.done, "the pane's done judge run", func() bool { return heldRun(t, pids, doneJudgeMark) })

	daemon.asked.Store(true)
	if err = daemon.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM orreryd: %v", err)
	}
	// systemd signals every process of the unit that still runs; a one-shot run, such as a step watch's, may have
	// ended on its own by now.
	for _, run := range heldRuns(t, pids) {
		if err = syscall.Kill(run, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("SIGTERM run %d: %v", run, err)
		}
	}
	wantExit(t, daemon.exitOutcome(t), 0)
	logged := daemon.stderr.String()
	if starts, dones := strings.Count(logged, "step=start"), strings.Count(logged, "step=done"); starts == 0 ||
		starts != dones {
		t.Errorf("shutdown phases started %d, done %d, want every phase that started done; log %s",
			starts, dones, daemon.logPath)
	}
}

// heldLines returns the lines print.pids at path holds, one per held one-shot run, in the order the runs started: the
// run's pid, then its argv.
func heldLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// heldRuns returns the pid of every held one-shot run print.pids at path records.
func heldRuns(t *testing.T, path string) []int {
	t.Helper()
	lines := heldLines(t, path)
	runs := make([]int, 0, len(lines))
	for _, line := range lines {
		field, _, _ := strings.Cut(line, " ")
		pid, convErr := strconv.Atoi(field)
		if convErr != nil {
			t.Fatalf("held run line %q: %v", line, convErr)
		}
		runs = append(runs, pid)
	}
	return runs
}

// heldRun reports whether print.pids at path records a held run whose argv holds mark: stepJudgeMark, doneJudgeMark
// or summaryMark.
func heldRun(t *testing.T, path, mark string) bool {
	t.Helper()
	for _, line := range heldLines(t, path) {
		if strings.Contains(line, mark) {
			return true
		}
	}
	return false
}

// signalHeldRun waits until print.pids at path records the n-th held run whose argv holds mark, then sends that run
// SIGTERM. A run ended this way fails, and its request settles, as a run that ends on its own does.
func signalHeldRun(t *testing.T, daemon *orreryProcess, path, mark string, n int) {
	t.Helper()
	var run int
	waittest.Until(t, daemon.done, fmt.Sprintf("held run %d with %s", n, mark), func() bool {
		runs := heldRunsWith(t, path, mark)
		if len(runs) < n {
			return false
		}
		run = runs[n-1]
		return true
	})
	if err := syscall.Kill(run, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("SIGTERM held run %d: %v", run, err)
	}
}

// heldRunsWith returns the pid of every held run print.pids at path records whose argv holds mark, in the order the
// runs started.
func heldRunsWith(t *testing.T, path, mark string) []int {
	t.Helper()
	var runs []int
	for _, line := range heldLines(t, path) {
		if !strings.Contains(line, mark) {
			continue
		}
		field, _, _ := strings.Cut(line, " ")
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("held run line %q: %v", line, err)
		}
		runs = append(runs, pid)
	}
	return runs
}

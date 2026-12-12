package enginehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// runnerStateLimit is how long a runner's state argv may run before it is stopped. The Gatherers' NewTimer times it.
const runnerStateLimit = 30 * time.Second

// commandAnswer is what a state argv's run answered: its stdout, and the error Command returned.
type commandAnswer struct {
	out []byte
	err error
}

// runnerStates returns the state of each runner of runners that names a state argv, by runner name, as the runner's line
// gives it. The state argvs run one after another on host, in the worktree of the epic's base that g.cfg.Worktree gives,
// which is released once they have all run. A runner that names none has no entry. A worktree that cannot be had is the
// state of each runner that names one, so the gatherer is told why no state is shown.
func (g *Gatherers) runnerStates(
	ctx context.Context, host hostexec.Host, row store.ChangeRow, runners []ProjectRunner,
) map[string]string {
	states := map[string]string{}
	var stateful []ProjectRunner
	for _, runner := range runners {
		if len(runner.State) > 0 {
			stateful = append(stateful, runner)
		}
	}
	if len(stateful) == 0 {
		return states
	}
	dir, release, err := g.worktreeAt(ctx, row.ID, row.Base)
	if err != nil {
		for _, runner := range stateful {
			states[runner.Name] = "could not probe: " + err.Error()
		}
		return states
	}
	defer release()
	for _, runner := range stateful {
		states[runner.Name] = g.probeState(ctx, host, dir, runner.State)
	}
	return states
}

// worktreeAt returns the path of the worktree of epic's repository at commit and the func that releases it, from the
// Worktree of the Gatherers' config. A Gatherers with none has no worktree to give.
func (g *Gatherers) worktreeAt(ctx context.Context, epic, commit string) (string, func(), error) {
	if g.cfg.Worktree == nil {
		return "", nil, fmt.Errorf("no worktree source for epic %s at %s", epic, commit)
	}
	return g.cfg.Worktree(ctx, epic, commit)
}

// probeState runs the state argv on host in dir and returns the state its runner's line gives: the first line of its stdout.
// A state argv that exits non-zero, runs past runnerStateLimit or cannot start gives a line that says so, with its exit or
// its error. The limit is timed by the Gatherers' NewTimer, and the run is stopped when it passes.
func (g *Gatherers) probeState(ctx context.Context, host hostexec.Host, dir string, argv []string) string {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ticks, stop := g.cfg.NewTimer(runnerStateLimit)
	defer stop()
	answered := make(chan commandAnswer, 1)
	go func() {
		out, err := host.Command(runCtx, hostexec.CommandCall{Dir: dir, Argv: argv})
		answered <- commandAnswer{out: out, err: err}
	}()
	timedOut := false
	var got commandAnswer
	select {
	case got = <-answered:
	case <-ticks:
		timedOut = true
		cancel()
		got = <-answered
	}
	if got.err == nil {
		return stateLine(got.out)
	}
	if timedOut {
		return fmt.Sprintf("timed out after %s", runnerStateLimit)
	}
	var cmdErr *hostexec.CommandError
	if errors.As(got.err, &cmdErr) {
		if reason := firstLine(cmdErr.Stderr); reason != "" {
			return fmt.Sprintf("exited %d: %s", cmdErr.ExitCode, reason)
		}
		return fmt.Sprintf("exited %d", cmdErr.ExitCode)
	}
	return "could not start: " + got.err.Error()
}

// stateLine returns the state a state argv's stdout gives: its first line, trimmed. Output with no line says so.
func stateLine(out []byte) string {
	if line := firstLine(out); line != "" {
		return line
	}
	return "no output"
}

// firstLine returns the first line of text, with its surrounding space trimmed, or "" when the line is blank.
func firstLine(text []byte) string {
	line, _, _ := bytes.Cut(text, []byte("\n"))
	return strings.TrimSpace(string(line))
}

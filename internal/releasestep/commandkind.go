package releasestep

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// carryCommand carries out a command step from candidate, the commit's full id, in the working directory, a worktree at
// the candidate. Its check runs first: an exit 0 means the postcondition holds, and run is not run. Otherwise run runs,
// the check runs once more, and the step is met only when that check exits 0. Nothing is retried. A command that cannot
// start, or one that ends because the step was stopped, is an error, not a check that does not hold.
func (s *step) carryCommand(ctx context.Context, candidate string, params Params) error {
	check := commandArgv(params.Check, candidate)
	run := commandArgv(params.Run, candidate)
	status, err := s.commandStatus(ctx, check)
	if err != nil {
		return err
	}
	if status == 0 {
		s.say(fmt.Sprintf("check %s exited 0: the postcondition held, so run was not run", commandText(check)))
		return nil
	}
	s.say(fmt.Sprintf("check %s exited %d: the postcondition does not hold, so run runs", commandText(check), status))
	status, err = s.commandStatus(ctx, run)
	if err != nil {
		return err
	}
	if status != 0 {
		return fmt.Errorf("run %s exited %d", commandText(run), status)
	}
	s.say(fmt.Sprintf("run %s exited 0, so check runs again", commandText(run)))
	status, err = s.commandStatus(ctx, check)
	if err != nil {
		return err
	}
	if status != 0 {
		return fmt.Errorf("check %s exited %d after run: the postcondition does not hold", commandText(check), status)
	}
	s.say(fmt.Sprintf("check %s exited 0 after run: the postcondition holds", commandText(check)))
	return nil
}

// commandStatus runs argv in the working directory, with its stdout and stderr written to the step's, and returns its
// exit status. A command that runs and exits is answered by its status, zero or not. One that cannot start is an error,
// and so is one that ends because the step's context is done: the step was stopped, which is not an answer about the
// postcondition.
func (s *step) commandStatus(ctx context.Context, argv []string) (int, error) {
	err := s.machine.Run(ctx, s.repo, argv, s.stdout, s.stderr)
	if err == nil {
		return 0, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return 0, fmt.Errorf("%s stopped: %w", commandText(argv), ctxErr)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, fmt.Errorf("cannot run: %w", err)
}

// commandArgv returns argv with every CandidateSlot in each element replaced by candidate.
func commandArgv(argv []string, candidate string) []string {
	out := make([]string, 0, len(argv))
	for _, element := range argv {
		out = append(out, strings.ReplaceAll(element, CandidateSlot, candidate))
	}
	return out
}

// commandText is argv as one line, each element separated by a space, as a failure names it.
func commandText(argv []string) string {
	return strings.Join(argv, " ")
}

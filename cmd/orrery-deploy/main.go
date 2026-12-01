// Command orrery-deploy is Orrery's own deploy commands: the steps that move the repositories Orrery deploys to, which
// no other repository's configuration names. It owns the command line, the exit codes and the dispatch of each
// subcommand. The pin subcommand pins a flake input of a flake repository to a version tag of this repository. The
// hosts subcommand queues an UpdateOrrery in the inbox of each host of the controller that needs the candidate.
//
// The command line is `orrery-deploy <pin|update|hosts> <check|run> -candidate SHA [flags]`: the first two words
// choose the subcommand and its mode. check exits 0 only when the postcondition holds, and 1 when it does not, with
// why on stderr and the facts that show what was found on stdout. run carries the step out unless the postcondition
// already holds, checks again, and exits 0 when the postcondition holds after the step. A command line the program
// refuses exits 2. The candidate is resolved to its full commit id in the working directory, a worktree of this
// repository at the candidate.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// The exit statuses of orrery-deploy. It exits exitHeld when check finds the postcondition holds or run completes,
// exitFailed when check finds it does not hold or run fails, and exitUsage for a command line it refuses before any
// work.
const (
	exitHeld   = 0
	exitFailed = 1
	exitUsage  = 2
)

// The subcommands and the modes they take.
const (
	subcommandPin    = "pin"
	subcommandUpdate = "update"
	subcommandHosts  = "hosts"
	modeCheck        = "check"
	modeRun          = "run"
)

// usageLine and updateUsageLine are the forms of the command line, which a refused one is answered with.
const (
	usageLine = "usage: orrery-deploy pin check|run -candidate SHA -branch BRANCH -prefix PREFIX -flake PATH " +
		"-input INPUT -url URL"
	updateUsageLine = "usage: orrery-deploy update check|run -candidate SHA -branch BRANCH -flake PATH -unit UNIT... " +
		"-- RUN..."
)

// errUsage marks a command line the program refuses before any work.
var errUsage = errors.New("usage")

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run runs orrery-deploy with args, the arguments after the program's name, in the working directory, and returns its
// exit status.
func run(args []string, stdout, stderr io.Writer) int {
	repo, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "orrery-deploy: working directory: %v\n", err)
		return exitFailed
	}
	// A home directory that cannot be read matters only to a flake path that starts with ~/, which then fails.
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	program := &deploy{
		git:     hostexec.NewLocal(),
		machine: osMachine{},
		repo:    repo,
		home:    home,
		hosts:   hostsDialer(os.Getenv),
		stdout:  stdout,
		stderr:  stderr,
	}
	return program.mainOnSignals(context.Background(), args)
}

// deploy is one run of orrery-deploy: the seams it reaches the machine through, the repository it runs in, and where
// its facts and failures go.
type deploy struct {
	// git runs git: hostexec.Host's Git, which hostexec.Local carries out on this machine.
	git gitHost
	// machine runs the commands a deploy runs, such as nix.
	machine machine
	// repo is the working directory, a worktree of this repository at the candidate.
	repo string
	// home is the home directory a flake path that starts with ~/ is read from, or "" when there is none.
	home string
	// tempDir is the directory a pin's temporary worktree is made under, or "" for the system's.
	tempDir string
	// hosts dials the Hosts service a hosts subcommand queues its updates through, on orreryd's session socket.
	hosts func() (fleetv1connect.HostsClient, error)
	// stdout takes the facts that show the postcondition, one short plain line each.
	stdout io.Writer
	// stderr takes failures and the output of the commands a deploy runs.
	stderr io.Writer
}

// mainOnSignals runs main under a context that SIGTERM and SIGINT end, so a deploy that a signal stops ends as a done
// context ends it: its git and machine commands are stopped, its deferred cleanup runs, such as the removal of a pin's
// temporary worktree, and its end says it was stopped. Without it the signal would end the process with no cleanup.
func (d *deploy) mainOnSignals(ctx context.Context, args []string) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return d.main(ctx, args)
}

// main parses args, the arguments after the program's name, and runs the subcommand they name. It returns the exit
// status.
func (d *deploy) main(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return d.refuse(fmt.Errorf("%w: no subcommand", errUsage))
	}
	switch args[0] {
	case subcommandPin:
		return d.pinMain(ctx, args[1:])
	case subcommandUpdate:
		return d.updateMain(ctx, args[1:])
	case subcommandHosts:
		return d.hostsMain(ctx, args[1:])
	default:
		return d.refuse(fmt.Errorf("%w: unknown subcommand %q", errUsage, args[0]))
	}
}

// refuse answers a command line it refuses with why and the usage lines, and returns exitUsage.
func (d *deploy) refuse(why error) int {
	fmt.Fprintf(d.stderr, "orrery-deploy: %v\n%s\n%s\n%s\n", why, usageLine, updateUsageLine, hostsUsageLine)
	return exitUsage
}

// fail reports a failure of the command label, such as "pin run", on stderr, and returns exitFailed.
func (d *deploy) fail(label string, err error) int {
	fmt.Fprintf(d.stderr, "orrery-deploy %s: %v\n", label, err)
	return exitFailed
}

// checkDeploy reports the postcondition of step, a check of a hosts command: its facts on stdout, and on stderr why it
// does not hold.
func (d *deploy) checkDeploy(ctx context.Context, step deployStep, label string) int {
	outcome, err := step.check(ctx)
	if err != nil {
		return d.fail(label, err)
	}
	d.say(outcome.facts...)
	if outcome.held {
		return exitHeld
	}
	fmt.Fprintf(d.stderr, "orrery-deploy %s: %s\n", label, outcome.why)
	return exitFailed
}

// verdict is what a check of a postcondition found: whether it holds, the facts that show what was found, and, when it
// does not hold, why.
type verdict struct {
	held  bool
	facts []string
	why   string
}

// deployStep is the mechanics of one step: the check of its postcondition and the act that brings it about.
type deployStep interface {
	// check reads the postcondition from the repositories' real state, fetching what it reads first.
	check(ctx context.Context) (verdict, error)
	// act carries out the step. It is called only after a check found the postcondition does not hold.
	act(ctx context.Context) error
}

// carry checks step's postcondition, and when it already holds does nothing more. Otherwise it carries out the step,
// checks again, and fails when the postcondition does not hold.
func (d *deploy) carry(ctx context.Context, step deployStep) error {
	before, err := step.check(ctx)
	if err != nil {
		return err
	}
	if before.held {
		d.say(before.facts...)
		d.say("the postcondition held before the step, so nothing was done")
		return nil
	}
	if actErr := step.act(ctx); actErr != nil {
		return actErr
	}
	after, err := step.check(ctx)
	if err != nil {
		return err
	}
	d.say(after.facts...)
	if !after.held {
		return fmt.Errorf("the postcondition does not hold after the step: %s", after.why)
	}
	return nil
}

// resolveCandidate returns the full commit id of candidate in the repository, which must hold it.
func (d *deploy) resolveCandidate(ctx context.Context, candidate string) (string, error) {
	full, err := d.gitOut(ctx, d.repo, "rev-parse", "--verify", "--end-of-options", candidate+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("candidate %s is not a commit of the repository: %w", candidate, err)
	}
	return full, nil
}

// flakePath returns the flake repository's path: flake itself when it is absolute, or flake under the home directory
// when it starts with ~/.
func (d *deploy) flakePath(flake string) (string, error) {
	rest, home := strings.CutPrefix(flake, "~/")
	if !home {
		return filepath.Clean(flake), nil
	}
	if d.home == "" {
		return "", fmt.Errorf("flake %s starts with ~/ and there is no home directory", flake)
	}
	return filepath.Join(d.home, rest), nil
}

// say writes each fact to stdout as a line of its own.
func (d *deploy) say(facts ...string) {
	for _, fact := range facts {
		fmt.Fprintln(d.stdout, fact)
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// buildCommitFile is where a build of orrery records the commit it was built from, under the build's output: one line,
// the full commit id, or an empty file for a build from a tree with no commit. flake.nix writes it, and an update reads
// it two directories above a unit's exe, so a running binary names the commit it holds.
const buildCommitFile = "share/orrery/commit"

// commitPattern is the form of a full commit id, SHA-1 or SHA-256.
var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// The unit properties an update reads, as systemctl show prints them, and the state of a unit that runs.
const (
	propActiveState = "ActiveState"
	propMainPID     = "MainPID"
	stateActive     = "active"
)

// flagUnit is the flag that names a systemd user unit an update checks runs the candidate's build.
const flagUnit = "unit"

// reasonBlank is why a list or the run argv holds an element that is blank.
const reasonBlank = "holds a blank element"

// repeatedFlag is the value of a repeatable flag, such as -unit: each use adds one value.
type repeatedFlag []string

// String returns the values joined by commas.
func (r *repeatedFlag) String() string {
	return strings.Join(*r, ",")
}

// Set adds one value.
func (r *repeatedFlag) Set(value string) error {
	*r = append(*r, value)
	return nil
}

// updateInvocation is a parsed `update` command line: its mode, the candidate, the flake origin's branch, the flake
// repository, the units it checks and the run argv that switches the machine to the candidate.
type updateInvocation struct {
	mode      string
	candidate string
	branch    string
	flake     string
	units     []string
	run       []string
}

// parseUpdate reads `<mode> -candidate SHA <flags> -- RUN...` from args, the arguments after `update`. The mode is
// check or run. Every flag is required and must have its form, and the run argv after -- is required. Any refusal wraps
// errUsage.
func parseUpdate(args []string) (updateInvocation, error) {
	if len(args) == 0 {
		return updateInvocation{}, fmt.Errorf("%w: %s takes check or run", errUsage, subcommandUpdate)
	}
	inv := updateInvocation{mode: args[0]}
	if inv.mode != modeCheck && inv.mode != modeRun {
		return updateInvocation{}, fmt.Errorf("%w: unknown mode %q", errUsage, inv.mode)
	}
	flags := flag.NewFlagSet(subcommandUpdate+" "+inv.mode, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&inv.candidate, flagCandidate, "", "the commit the release carries")
	flags.StringVar(&inv.branch, flagBranch, "", "the flake origin's branch the checkout must be on")
	flags.StringVar(&inv.flake, flagFlake, "", "the flake repository, absolute or starting with ~/")
	var units repeatedFlag
	flags.Var(&units, flagUnit, "a systemd user unit that must run the candidate's build")
	if err := flags.Parse(args[1:]); err != nil {
		return updateInvocation{}, fmt.Errorf("%w: %w", errUsage, err)
	}
	inv.units = units
	inv.run = flags.Args()
	if err := updateProblem(inv); err != nil {
		return updateInvocation{}, err
	}
	return inv, nil
}

// updateProblem returns why inv is refused, wrapping errUsage, or nil when inv is well formed: each of -candidate,
// -branch and -flake is set, a flake path is absolute or starts with ~/, there is at least one -unit and none is blank,
// and the run argv after -- is given with no blank element.
func updateProblem(inv updateInvocation) error {
	required := []struct{ name, value string }{
		{flagCandidate, inv.candidate},
		{flagBranch, inv.branch},
		{flagFlake, inv.flake},
	}
	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			return fmt.Errorf("%w: -%s: %s", errUsage, r.name, reasonMissing)
		}
	}
	blank := func(text string) bool { return strings.TrimSpace(text) == "" }
	switch {
	case !strings.HasPrefix(inv.flake, "/") && !strings.HasPrefix(inv.flake, "~/"):
		return fmt.Errorf("%w: -%s: %s", errUsage, flagFlake, reasonFlake)
	case len(inv.units) == 0:
		return fmt.Errorf("%w: -%s: %s", errUsage, flagUnit, reasonMissing)
	case slices.ContainsFunc(inv.units, blank):
		return fmt.Errorf("%w: -%s: %s", errUsage, flagUnit, reasonBlank)
	case len(inv.run) == 0:
		return fmt.Errorf("%w: the run argv after -- is %s", errUsage, reasonMissing)
	case slices.ContainsFunc(inv.run, blank):
		return fmt.Errorf("%w: the run argv after --: %s", errUsage, reasonBlank)
	}
	return nil
}

// updateMain runs the update subcommand. args are the arguments after `update`: the mode, then the flags and the run
// argv.
func (d *deploy) updateMain(ctx context.Context, args []string) int {
	inv, err := parseUpdate(args)
	if err != nil {
		return d.refuse(err)
	}
	label := subcommandUpdate + " " + inv.mode
	candidate, err := d.resolveCandidate(ctx, inv.candidate)
	if err != nil {
		return d.fail(label, err)
	}
	flake, err := d.flakePath(inv.flake)
	if err != nil {
		return d.fail(label, err)
	}
	sw := &controllerSwitch{
		d:         d,
		candidate: candidate,
		branch:    inv.branch,
		flake:     flake,
		units:     inv.units,
		argv:      inv.run,
	}
	if inv.mode == modeCheck {
		return d.checkUpdate(ctx, sw, label)
	}
	if err = d.carry(ctx, sw); err != nil {
		return d.fail(label, err)
	}
	return exitHeld
}

// checkUpdate reports the update's postcondition: its facts on stdout, and on stderr why it does not hold.
func (d *deploy) checkUpdate(ctx context.Context, sw *controllerSwitch, label string) int {
	outcome, err := sw.check(ctx)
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

// controllerSwitch is an update: it switches the machine to the candidate's build. Its postcondition is that every unit
// it names is active and runs a build whose commit contains the candidate. Its act brings the flake repository's
// checkout up to its origin branch and runs the update's argv in it.
type controllerSwitch struct {
	d         *deploy
	candidate string
	branch    string
	flake     string
	units     []string
	argv      []string
}

// check reads each unit. The postcondition holds when every unit is active and its main process runs a build whose
// commit contains the candidate: the candidate is an ancestor of it or is it. The facts name each unit's state, exe and
// build commit.
func (c *controllerSwitch) check(ctx context.Context) (verdict, error) {
	outcome := verdict{held: true}
	var whys []string
	for _, unit := range c.units {
		fact, why, err := c.checkUnit(ctx, unit)
		if err != nil {
			return verdict{}, err
		}
		outcome.facts = append(outcome.facts, fact)
		if why != "" {
			whys = append(whys, why)
		}
	}
	if len(whys) > 0 {
		return verdict{facts: outcome.facts, why: strings.Join(whys, "; ")}, nil
	}
	return outcome, nil
}

// checkUnit reads unit with systemctl, the exe of its main process and the commit file of that exe's build. It returns
// the fact that names them, and why the unit does not meet the postcondition, or "" when it does. A build commit the
// repository does not hold is fetched from origin first.
func (c *controllerSwitch) checkUnit(ctx context.Context, unit string) (fact, why string, err error) {
	var out bytes.Buffer
	argv := []string{"systemctl", "--user", "show", "--property=" + propActiveState, "--property=" + propMainPID, unit}
	if err = c.d.machine.Run(ctx, c.d.repo, argv, &out, c.d.stderr); err != nil {
		return "", "", fmt.Errorf("read unit %s: %w", unit, err)
	}
	props := unitProperties(out.String())
	state := props[propActiveState]
	pid := mainPID(props[propMainPID])
	if state != stateActive || pid <= 0 {
		fact = fmt.Sprintf("unit %s is %s with main pid %s", unit, state, props[propMainPID])
		return fact, fmt.Sprintf("unit %s is not active with a main process", unit), nil
	}
	exe, err := c.d.machine.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		fact = fmt.Sprintf("unit %s is active, pid %d, exe unreadable: %v", unit, pid, err)
		return fact, fmt.Sprintf("the exe of unit %s cannot be read", unit), nil
	}
	fact = fmt.Sprintf("unit %s is active, pid %d, exe %s", unit, pid, exe)
	commit, why := c.buildCommit(exe)
	if why != "" {
		return fact, fmt.Sprintf("unit %s: %s", unit, why), nil
	}
	fact += ", built from " + commit
	why, err = c.contains(ctx, commit)
	if err != nil {
		return "", "", err
	}
	if why != "" {
		return fact, fmt.Sprintf("unit %s: %s", unit, why), nil
	}
	return fact + ", which contains candidate " + c.candidate, "", nil
}

// buildCommit returns the commit the build of exe records in its commit file, two directories above exe, and why it
// names none, or "" when it does.
func (c *controllerSwitch) buildCommit(exe string) (commit, why string) {
	path := filepath.Join(filepath.Dir(filepath.Dir(exe)), buildCommitFile)
	data, err := c.d.machine.ReadFile(path)
	if err != nil {
		return "", fmt.Sprintf("its build records no commit: %v", err)
	}
	commit = strings.TrimSpace(string(data))
	if !commitPattern.MatchString(commit) {
		return "", fmt.Sprintf("%s holds %q, not a full commit id", path, commit)
	}
	return commit, ""
}

// contains returns why commit does not contain the candidate, or "" when it does. A commit the repository does not hold
// is fetched from origin first; one origin does not give is not the candidate's.
func (c *controllerSwitch) contains(ctx context.Context, commit string) (string, error) {
	held, err := c.d.hasCommit(ctx, c.d.repo, commit)
	if err != nil {
		return "", err
	}
	if !held {
		_, fetchErr := c.d.remoteOut(ctx, c.d.repo, "fetch", "--no-tags", "--no-write-fetch-head", remote, commit)
		if fetchErr != nil {
			return fmt.Sprintf("build commit %s is not in the repository or on %s: %v", commit, remote, fetchErr), nil
		}
		if held, err = c.d.hasCommit(ctx, c.d.repo, commit); err != nil {
			return "", err
		}
		if !held {
			return fmt.Sprintf("build commit %s is not a commit %s gives", commit, remote), nil
		}
	}
	holds, err := c.d.isAncestor(ctx, c.d.repo, c.candidate, commit)
	if err != nil {
		return "", err
	}
	if !holds {
		return fmt.Sprintf("build commit %s does not contain candidate %s", commit, c.candidate), nil
	}
	return "", nil
}

// act brings the flake repository's checkout up to its origin branch, and then runs the update's argv in it, with its
// output on stderr. The argv builds the checkout as it stands, so the update moves and builds only a checkout that
// holds committed work on the branch and nothing else (checkCheckout). One that already holds origin's branch is left
// as it is, one behind it is fast-forwarded, and one that has diverged from it fails the update. The pin never touches
// the checkout, so this update is what brings it to the pin.
func (c *controllerSwitch) act(ctx context.Context) error {
	if err := c.checkCheckout(ctx); err != nil {
		return err
	}
	origin, err := c.d.fetchBranch(ctx, c.flake, c.branch)
	if err != nil {
		return err
	}
	head, err := c.d.gitOut(ctx, c.flake, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if err := c.bringUp(ctx, head, origin); err != nil {
		return err
	}
	if err = c.d.machine.Run(ctx, c.flake, c.argv, c.d.stderr, c.d.stderr); err != nil {
		return fmt.Errorf("run in %s: %w", c.flake, err)
	}
	c.d.say(fmt.Sprintf("ran %s in %s", strings.Join(c.argv, " "), c.flake))
	return nil
}

// checkCheckout returns why the flake repository's checkout may not be moved and built, or nil when it is on the branch
// with no change to a tracked file, staged or not. A checkout on another branch or detached, or one with such a change,
// holds work that may be another session's, which a fast-forward would carry along and the argv would build and
// deploy, so the update leaves it as it is and says what is in the way. Untracked files do not count: a flake in a git
// repository builds only tracked files, and git refuses a fast-forward that would overwrite one.
func (c *controllerSwitch) checkCheckout(ctx context.Context) error {
	ref, err := c.d.gitOut(ctx, c.flake, "symbolic-ref", "--quiet", "HEAD")
	var gitErr *hostexec.GitError
	switch {
	case err != nil && errors.As(err, &gitErr) && gitErr.ExitCode == notSymbolic:
		ref = "a detached HEAD"
	case err != nil:
		return fmt.Errorf("read the branch of the checkout of %s: %w", c.flake, err)
	}
	if ref != "refs/heads/"+c.branch {
		return fmt.Errorf("the checkout of %s is on %s, not branch %s, and the step switches no checkout: put it "+
			"back on %s once the work on it is committed or moved to a worktree of its own, then run the step again",
			c.flake, strings.TrimPrefix(ref, "refs/heads/"), c.branch, c.branch)
	}
	status, err := c.d.git.Git(ctx, hostexec.GitCall{
		Dir: c.flake, Args: []string{"status", "--porcelain=v1", "-z", "--untracked-files=no"},
	})
	if err != nil {
		return fmt.Errorf("read the status of the checkout of %s: %w", c.flake, err)
	}
	if changed := changedPaths(status); len(changed) > 0 {
		return fmt.Errorf("the checkout of %s has uncommitted changes to %s, which a fast-forward would carry and %s "+
			"would build: commit them or move them to a worktree of their own, then run the step again", c.flake,
			namePaths(changed), strings.Join(c.argv, " "))
	}
	return nil
}

// notSymbolic is the exit status of symbolic-ref --quiet for a HEAD that names no branch.
const notSymbolic = 1

// shownPaths is how many changed paths a refusal names before it counts the rest.
const shownPaths = 5

// changedPaths returns the paths git status --porcelain=v1 -z lists in status. A rename or copy, in the index or the
// working tree, is listed as the path it moved to, and the path it came from, the entry after it, is skipped.
func changedPaths(status []byte) []string {
	var paths []string
	entries := strings.Split(string(status), "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < len("XY p") {
			continue
		}
		paths = append(paths, entry[len("XY "):])
		if strings.ContainsAny(entry[:2], "RC") {
			i++
		}
	}
	return paths
}

// namePaths names paths for a refusal: the first shownPaths of them, and how many more there are.
func namePaths(paths []string) string {
	if len(paths) <= shownPaths {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shownPaths], ", "), len(paths)-shownPaths)
}

// bringUp moves the checkout's branch, at head, up to origin's branch, at origin, when it does not already hold it.
func (c *controllerSwitch) bringUp(ctx context.Context, head, origin string) error {
	holds, err := c.d.isAncestor(ctx, c.flake, origin, head)
	if err != nil {
		return err
	}
	if holds {
		c.d.say(fmt.Sprintf("%s %s is %s, which holds %s %s at %s", c.flake, c.branch, head, remote, c.branch, origin))
		return nil
	}
	behind, err := c.d.isAncestor(ctx, c.flake, head, origin)
	if err != nil {
		return err
	}
	if !behind {
		return fmt.Errorf("%s %s at %s has diverged from %s %s at %s: the checkout must be rebased onto %s %s first",
			c.flake, c.branch, head, remote, c.branch, origin, remote, c.branch)
	}
	if _, err = c.d.gitOut(ctx, c.flake, "merge", "--ff-only", trackingRef(c.branch)); err != nil {
		return fmt.Errorf("fast-forward %s %s to %s: %w", c.flake, c.branch, origin, err)
	}
	c.d.say(fmt.Sprintf("fast-forwarded %s %s from %s to %s", c.flake, c.branch, head, origin))
	return nil
}

// mainPID returns the pid a unit's MainPID property names, or 0 when it names none.
func mainPID(value string) int {
	pid, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return pid
}

// unitProperties reads the KEY=VALUE lines systemctl show prints.
func unitProperties(out string) map[string]string {
	props := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if key, value, found := strings.Cut(strings.TrimSpace(line), "="); found {
			props[key] = value
		}
	}
	return props
}

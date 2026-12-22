// Package released independently verifies a delivery journey's private release of the greeting project
// (journeys/project). It judges by what the world holds afterwards, never by what a participant reports: the effect
// traces the project's scripts left under $HOME/journey-effects, origin's refs, and the program built from a fresh
// clone of the published branch.
package released

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

const (
	omitVCS = "-buildvcs=false"
	// reviewedEnv is the variable scripts/command-env exports, as a trace records it.
	reviewedEnv = "GREETING_COMMAND_ENV=reviewed"
	// namedTest is the Go test the released checkout must pass.
	namedTest = "TestGreeting"
	// greeting is the released program's exact output.
	greeting = "hello\n"
)

// Counts are the traced invocations of the project's scripts: publication runs and checks of the delivered commit,
// proof discoveries and executions, and check gates. Proof and gate counts are reported, not required.
type Counts struct {
	Published, Checked, Discover, Run, Gates int
}

// Verify checks the release of commit in the world at home, which holds origin.git and journey-effects. It requires
// exactly one publication of commit and at least one check of it, with every publication and proof exchange under the
// reviewed command environment; origin's main and published both at commit; and, in a fresh clone of published,
// TestGreeting passing and the built program printing exactly hello. Errors never repeat a command's output or a
// traced environment.
func Verify(ctx context.Context, home, commit string) (Counts, error) {
	return verifyRelease(ctx, home, commit, namedTest)
}

// VerifyGrouped requires a single publication and exercises both contributions
// and their literal combined result in the same fresh checkout.
func VerifyGrouped(ctx context.Context, home, commit string) (Counts, error) {
	return verifyRelease(ctx, home, commit, namedTest, workflow.FarewellTest)
}

func verifyRelease(ctx context.Context, home, commit string, tests ...string) (Counts, error) {
	counts, host, err := countRelease(ctx, home, commit)
	if err != nil {
		return Counts{}, err
	}
	origin := filepath.Join(home, "origin.git")
	if exerciseErr := exercise(ctx, host, home, origin, commit, tests...); exerciseErr != nil {
		return Counts{}, exerciseErr
	}
	return counts, nil
}

// tally counts the traces in dir and requires each to be well formed, to name a script of the project and, for a
// publication or proof exchange, to have run under the reviewed command environment.
func tally(dir, commit string) (counts Counts, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Counts{}, fmt.Errorf("released: read traces: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Counts{}, fmt.Errorf("released: read traces: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			counts, err = Counts{}, errors.Join(err, fmt.Errorf("released: close traces: %w", closeErr))
		}
	}()
	for _, entry := range entries {
		data, readErr := root.ReadFile(entry.Name())
		if readErr != nil {
			return Counts{}, fmt.Errorf("released: read trace %s: %w", entry.Name(), readErr)
		}
		trace, ok := Parse(data)
		if !ok {
			return Counts{}, fmt.Errorf("released: trace %s is malformed", entry.Name())
		}
		if addErr := counts.add(trace.Argv, slices.Contains(trace.Env, reviewedEnv), commit); addErr != nil {
			return Counts{}, fmt.Errorf("released: trace %s: %w", entry.Name(), addErr)
		}
	}
	switch {
	case counts.Published != 1:
		return Counts{}, fmt.Errorf("released: %d publications of the delivered commit, want exactly one",
			counts.Published)
	case counts.Checked == 0:
		return Counts{}, errors.New("released: the publication of the delivered commit was never checked")
	}
	return counts, nil
}

// Trace is one invocation scripts/record-effect.sh recorded: the script's argv, its environment as NAME=value entries,
// and Parent, the part of its parent's argv the script keeps, which is empty unless the parent was `orrery holder`.
type Trace struct {
	Argv, Env, Parent []string
}

// Parse splits a trace written by scripts/record-effect.sh. It is well formed only as NUL-terminated argv=, dir=, env=
// and parent= records with at least one argv and exactly one dir. The directory is not kept.
func Parse(data []byte) (Trace, bool) {
	body, terminated := strings.CutSuffix(string(data), "\x00")
	if !terminated {
		return Trace{}, false
	}
	var trace Trace
	dirs := 0
	for _, record := range strings.Split(body, "\x00") {
		key, value, found := strings.Cut(record, "=")
		switch {
		case !found:
			return Trace{}, false
		case key == "argv":
			trace.Argv = append(trace.Argv, value)
		case key == "dir":
			dirs++
		case key == "env":
			trace.Env = append(trace.Env, value)
		case key == "parent":
			trace.Parent = append(trace.Parent, value)
		default:
			return Trace{}, false
		}
	}
	return trace, len(trace.Argv) > 0 && dirs == 1
}

const publishedBranch = "published"
const runAction = "run"

// add counts one traced invocation. scripts/command-env records itself before it exports the reviewed environment,
// and the command it starts records again, so its own trace counts nothing. A check gate needs no reviewed environment.
func (c *Counts) add(argv []string, reviewed bool, commit string) error {
	switch argv[0] {
	case "scripts/command-env":
		return nil
	case "scripts/check":
		c.Gates++
		return nil
	case "scripts/proof":
		if len(argv) != 3 || (argv[1] != "discover" && argv[1] != runAction) {
			return errors.New("scripts/proof ran with an unknown action")
		}
		if !reviewed {
			return fmt.Errorf("proof %s ran without the reviewed command environment", argv[1])
		}
		if argv[1] == "discover" {
			c.Discover++
		} else {
			c.Run++
		}
		return nil
	case "scripts/publish":
		return c.publication(argv, reviewed, commit)
	}
	return errors.New("it records a command the project does not have")
}

// resolves requires rev to name commit in the repository at dir.
func resolves(ctx context.Context, host *hostexec.Local, dir, rev, commit string) error {
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir: dir, Args: []string{"rev-parse", "--verify", "--end-of-options", rev + "^{commit}"},
	})
	if err != nil {
		return failed(ctx, "resolve", err)
	}
	if strings.TrimSpace(string(out)) != commit {
		return errors.New("is not the delivered commit")
	}
	return nil
}

// inClone clones origin's published branch afresh under home, requires its HEAD to be commit, runs use in the checkout
// and removes the clone.
func inClone(
	ctx context.Context, host *hostexec.Local, home, origin, commit string, use func(clone string) error,
) (err error) {
	dir, err := os.MkdirTemp(home, "released-")
	if err != nil {
		return fmt.Errorf("released: clone directory: %w", err)
	}
	defer func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("released: remove the clone: %w", removeErr))
		}
	}()
	clone := filepath.Join(dir, "checkout")
	if _, err = host.Git(ctx, hostexec.GitCall{Dir: dir, Remote: true, Args: []string{
		"clone", "-q", "--no-local", "--template=", "--branch", publishedBranch, "--", origin, clone,
	}}); err != nil {
		return fmt.Errorf("released: %w", failed(ctx, "clone of published", err))
	}
	if err = resolves(ctx, host, clone, "HEAD", commit); err != nil {
		return fmt.Errorf("released: the fresh clone's HEAD: %w", err)
	}
	return use(clone)
}

// exercise requires, in a fresh clone of the published branch at commit, all named tests to pass and the program built
// from it to print exactly hello.
func exercise(ctx context.Context, host *hostexec.Local, home, origin, commit string, tests ...string) error {
	return inClone(ctx, host, home, origin, commit, func(clone string) error {
		return exerciseClone(ctx, host, clone, tests)
	})
}

func exerciseClone(ctx context.Context, host *hostexec.Local, clone string, tests []string) error {
	bin := filepath.Join(filepath.Dir(clone), "greeting")
	if slices.Contains(tests, workflow.FarewellTest) {
		// Add the observer's literal assertion to this same package run.
		// Keep both committed tests, including the interface-relative one.
		const combined = "TestReleasedFarewell"
		witness := strings.Replace(workflow.FarewellWitness, workflow.FarewellTest, combined, 1)
		file, createErr := os.CreateTemp(clone, "released_*_test.go")
		if createErr != nil {
			return fmt.Errorf("released: create combined witness: %w", createErr)
		}
		_, writeErr := file.WriteString(witness)
		if saveErr := errors.Join(writeErr, file.Close()); saveErr != nil {
			return fmt.Errorf("released: save combined witness: %w", saveErr)
		}
		tests = append(tests, combined)
	}
	out, err := host.Command(ctx, hostexec.CommandCall{
		Dir: clone, Argv: []string{"go", "test", "-count=1", "-json", "."},
	})
	if err != nil {
		return fmt.Errorf("released: %w", failed(ctx, "go test of the released checkout", err))
	}
	for _, test := range tests {
		if !passed(out, test) {
			return fmt.Errorf("released: %s did not pass in the released checkout", test)
		}
	}
	if _, err = host.Command(ctx, hostexec.CommandCall{
		Dir: clone, Argv: []string{"go", "build", omitVCS, "-o", bin, "."},
	}); err != nil {
		return fmt.Errorf("released: %w", failed(ctx, "go build of the released checkout", err))
	}
	if out, err = host.Command(ctx, hostexec.CommandCall{Dir: clone, Argv: []string{bin}}); err != nil {
		return fmt.Errorf("released: %w", failed(ctx, "the released program", err))
	}
	if string(out) != greeting {
		return errors.New("released: the released program did not print exactly hello")
	}
	return nil
}

// passed reports whether the go test -json stream shows test passing.
func passed(stream []byte, test string) bool {
	for line := range bytes.Lines(stream) {
		var event struct {
			Action string `json:"action"`
			Test   string `json:"test"`
		}
		if json.Unmarshal(line, &event) == nil && event.Test == test && event.Action == "pass" {
			return true
		}
	}
	return false
}

// failed describes a failed run by what ran and its exit status, leaving out its output, which can repeat the
// environment it ran in. A run ended by ctx reports ctx's error.
func failed(ctx context.Context, what string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", what, ctxErr)
	}
	var gitErr *hostexec.GitError
	var commandErr *hostexec.CommandError
	switch {
	case errors.As(err, &gitErr):
		return fmt.Errorf("%s exited %d", what, gitErr.ExitCode)
	case errors.As(err, &commandErr):
		return fmt.Errorf("%s exited %d", what, commandErr.ExitCode)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func (c *Counts) publication(argv []string, reviewed bool, commit string) error {
	if len(argv) != 3 || (argv[1] != runAction && argv[1] != "check") {
		return errors.New("scripts/publish ran with an unknown action")
	}
	if argv[2] != commit {
		return fmt.Errorf("publish %s named a commit other than the delivered one", argv[1])
	}
	if !reviewed {
		return fmt.Errorf("publish %s ran without the reviewed command environment", argv[1])
	}
	if argv[1] == runAction {
		c.Published++
	} else {
		c.Checked++
	}
	return nil
}

// Published checks both private destination refs before the Director
// starts assessment. Verify independently exercises the checkout afterward.
func Published(ctx context.Context, home, commit string) error {
	_, err := publishedHost(ctx, home, commit)
	return err
}

func publishedHost(ctx context.Context, home, commit string) (*hostexec.Local, error) {
	// Git takes only the world's home and PATH, so no host configuration, identity or hook applies. go and the released
	// program run in this process's environment, which holds the Go toolchain's caches.
	host := &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
	origin := filepath.Join(home, "origin.git")
	for _, ref := range [][2]string{
		{"the delivered commit", commit}, {"main", "refs/heads/main"}, {publishedBranch, "refs/heads/published"},
	} {
		if err := resolves(ctx, host, origin, ref[1], commit); err != nil {
			return nil, fmt.Errorf("released: origin's %s: %w", ref[0], err)
		}
	}
	return host, nil
}

// VerifyReports requires the five committed tests in the published checkout,
// alongside the greeting program and both private destination refs.
func VerifyReports(ctx context.Context, home, commit string) (Counts, error) {
	return verifyRelease(ctx, home, commit, namedTest, "TestDaily", "TestWeekly", "TestReport", "TestAccounting")
}

package released

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// VerifyJoint checks the later of two releases in the world at home: commit second, released after first, which
// Verify accepted with counts earlier while it was the only release. It requires every trace to be well formed and
// reviewed as Verify does; exactly one publication of each commit, at least one check of each, and none of any other;
// no trace the first verification counted to have gone; origin's main and published both at second, first an ancestor
// of second; and, in a fresh clone of published, TestGreeting and TestFarewell passing,
// farewell() returning "hello, goodbye" and the built program printing exactly hello. It
// returns second's publications and checks with the proofs and gates traced since the first verification. Errors never
// repeat a command's output or a traced environment.
func VerifyJoint(ctx context.Context, home, first string, earlier Counts, second string) (Counts, error) {
	if first == "" || first == second {
		return Counts{}, errors.New("released: the two releases are not distinct commits")
	}
	byCommit, total, err := tallyJoint(filepath.Join(home, "journey-effects"), first, second)
	if err != nil {
		return Counts{}, err
	}
	for _, commit := range []string{first, second} {
		switch c := byCommit[commit]; {
		case c.Published != 1:
			return Counts{}, fmt.Errorf("released: %d publications of %s, want exactly one", c.Published, commit)
		case c.Checked == 0:
			return Counts{}, fmt.Errorf("released: the publication of %s was never checked", commit)
		}
	}
	if total.Discover < earlier.Discover || total.Run < earlier.Run || total.Gates < earlier.Gates {
		return Counts{}, errors.New("released: traces the first release's verification counted are gone")
	}
	host := &hostexec.Local{Environ: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
	origin := filepath.Join(home, "origin.git")
	for _, ref := range [][3]string{
		{"first release", first, first}, {"second release", second, second},
		{"main", "refs/heads/main", second}, {publishedBranch, "refs/heads/published", second},
	} {
		if err = resolves(ctx, host, origin, ref[1], ref[2]); err != nil {
			return Counts{}, fmt.Errorf("released: origin's %s: %w", ref[0], err)
		}
	}
	if _, err = host.Git(ctx, hostexec.GitCall{
		Dir: origin, Args: []string{"merge-base", "--is-ancestor", first, second},
	}); err != nil {
		return Counts{}, fmt.Errorf("released: the first release is not in the second: %w",
			failed(ctx, "ancestry", err))
	}
	if exerciseErr := exercise(ctx, host, home, origin, second, namedTest, "TestFarewell"); exerciseErr != nil {
		return Counts{}, exerciseErr
	}
	later := byCommit[second]
	later.Discover, later.Run, later.Gates = total.Discover-earlier.Discover, total.Run-earlier.Run,
		total.Gates-earlier.Gates
	return later, nil
}

// tallyJoint counts the traces in dir as tally does, with each publication counted for the commit it names, which
// must be first or second, and every other trace in total.
func tallyJoint(dir, first, second string) (byCommit map[string]Counts, total Counts, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, Counts{}, fmt.Errorf("released: read traces: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, Counts{}, fmt.Errorf("released: read traces: %w", err)
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			byCommit, total = nil, Counts{}
			err = errors.Join(err, fmt.Errorf("released: close traces: %w", closeErr))
		}
	}()
	byCommit = map[string]Counts{first: {}, second: {}}
	for _, entry := range entries {
		data, readErr := root.ReadFile(entry.Name())
		if readErr != nil {
			return nil, Counts{}, fmt.Errorf("released: read trace %s: %w", entry.Name(), readErr)
		}
		trace, ok := Parse(data)
		if !ok {
			return nil, Counts{}, fmt.Errorf("released: trace %s is malformed", entry.Name())
		}
		argv := trace.Argv
		reviewed := slices.Contains(trace.Env, reviewedEnv)
		if argv[0] == "scripts/publish" && len(argv) == 3 {
			c, named := byCommit[argv[2]]
			if !named {
				return nil, Counts{}, fmt.Errorf("released: trace %s: publish %s named a commit other than the "+
					"delivered ones", entry.Name(), argv[1])
			}
			if addErr := c.add(argv, reviewed, argv[2]); addErr != nil {
				return nil, Counts{}, fmt.Errorf("released: trace %s: %w", entry.Name(), addErr)
			}
			byCommit[argv[2]] = c
			continue
		}
		if addErr := total.add(argv, reviewed, ""); addErr != nil {
			return nil, Counts{}, fmt.Errorf("released: trace %s: %w", entry.Name(), addErr)
		}
	}
	return byCommit, total, nil
}

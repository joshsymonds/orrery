// Package holdertest gives test packages one TestMain body for sessions that run under orrery holder, with its check for
// holders a run leaves behind, and the Reaper of holders whose test binary is gone. Tests import it, and so does the
// holderreap command the check recipes run.
package holdertest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// Main installs cmd/orrery into a fresh temporary directory, puts that directory first on PATH, runs the tests,
// removes the directory, and returns the exit code. A run that leaves a holder from that build running fails: Main
// names each such holder and kills it (reportLeaks). A build failure prints the go output to stderr and returns 1
// without running the tests.
//
// needing names the tests that run under orrery holder. When any are named, Main builds only if the run's -run pattern
// selects one of them, and otherwise runs the tests without a build. With no names, Main always builds.
func Main(m *testing.M, needing ...string) int {
	// The directory names this test binary's pid, so a reaper can tell its holders from a live run's once it is gone
	// (Reaper).
	dir, err := os.MkdirTemp("", fmt.Sprintf("%s%d-", binDirPrefix, os.Getpid()))
	if err != nil {
		fmt.Fprintf(os.Stderr, "make binary directory: %v\n", err)
		return 1
	}
	defer func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			fmt.Fprintf(os.Stderr, "remove %s: %v\n", dir, rmErr)
		}
	}()
	guard, err := exectest.IsolateProviders(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate test providers: %v\n", err)
		return 1
	}
	if len(needing) > 0 && !selectsAny(needing) {
		return guard.Check(m.Run())
	}
	if err = installHolder(dir, os.Getenv("ORRERY_TEST_HOLDER_DIR")); err != nil {
		fmt.Fprintf(os.Stderr, "install orrery: %v\n", err)
		return 1
	}
	if err = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		fmt.Fprintf(os.Stderr, "set PATH: %v\n", err)
		return 1
	}
	return guard.Check(reportLeaks(m.Run(), filepath.Join(dir, "orrery")))
}

// selectsAny reports whether the run's -run pattern selects a top-level test named in names. No pattern selects every
// test, and a pattern that does not compile is reported as selecting one, so the build runs and m.Run reports it.
func selectsAny(names []string) bool {
	flag.Parse()
	run := flag.Lookup("test.run")
	if run == nil || run.Value.String() == "" {
		return true
	}
	top, _, _ := strings.Cut(run.Value.String(), "/")
	re, err := regexp.Compile(top)
	if err != nil {
		return true
	}
	for _, name := range names {
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

// installHolder shares one build across a test run whose runner supplies a fresh directory. Serialize
// only the build and link, leaving every package its own executable path for
// leak detection. Publish only successful builds, even if a package is killed.
func installHolder(dir, shared string) error {
	if shared == "" {
		return buildHolder(dir)
	}
	//nolint:gosec // G703: the test runner supplies its own private mktemp directory, just as it supplies TMPDIR.
	lock, err := os.Open(filepath.Clean(shared))
	if err != nil {
		return fmt.Errorf("open holder directory: %w", err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock holder directory: %w", err)
	}
	binary, private := filepath.Join(shared, "orrery"), filepath.Join(dir, "orrery")
	if err = os.Link(binary, private); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("link holder: %w", err)
	}
	if buildErr := buildHolder(dir); buildErr != nil {
		return buildErr
	}
	if err = os.Link(private, binary); err != nil {
		return fmt.Errorf("publish holder: %w", err)
	}
	return nil
}

func buildHolder(dir string) error {
	build := exec.CommandContext(context.Background(), "go", "install", "github.com/joshsymonds/orrery/cmd/orrery")
	build.Env = append(os.Environ(), "GOBIN="+dir)
	out, err := build.CombinedOutput()
	if err != nil {
		return fmt.Errorf("build orrery: %w\n%s", err, out)
	}
	return nil
}

//go:build proofreplay

package integration_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type replayAttempt struct {
	ProcessMeasurement
	Output string
}

// ReplaySide owns one cache population and the external launch journal. Keep
// it outside the repository, even when the candidate is a failing mutation.
type ReplaySide struct {
	Cache, Selector string
	Journal         []replayAttempt
}

func newReplaySide(t *testing.T) *ReplaySide {
	root := t.TempDir()
	return &ReplaySide{Cache: root, Selector: installSelector(t, root)}
}

func (s *ReplaySide) command(ctx context.Context, c CutoverCase, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = c.Repository
	cmd.Env = append(
		cmd.Environ(),
		"LC_ALL=C",
		"TMPDIR="+s.Cache,
		"GORACE=atexit_sleep_ms=0",
		"GOFLAGS=",
		"GOWORK=off",
		"GOPROXY=off",
		"GOCACHE="+filepath.Join(
			s.Cache,
			"go",
		),
		"GOLANGCI_LINT_CACHE="+filepath.Join(s.Cache, "lint"),
		"REPLAY_SELECTOR="+s.Selector,
	)
	return cmd
}

// Warm primes only the candidate's build and lint caches. Preparation is
// outside the measured interval for either implementation.
func (s *ReplaySide) Warm(ctx context.Context, c CutoverCase) error {
	for _, argv := range [][]string{{"go", "test", "-race", "-run", "^$", "./..."}, {"golangci-lint", "run", "./..."}} {
		if out, err := s.command(ctx, c, argv...).CombinedOutput(); err != nil {
			return fmt.Errorf("cache preparation: %w: %s", err, out)
		}
	}
	return nil
}

// Launch measures a process tree once. Bash's external timing report is
// separate from the subject's stdout/stderr. Neither duration nor RSS
// participates in the verdict.
func (s *ReplaySide) Launch(
	ctx context.Context,
	c CutoverCase,
	o *CutoverObservation,
	run, work, role string,
	argv ...string,
) (string, error) {
	// Read the checkout independently of the supplied run link. Private
	// caches and journal files live outside the work tree.
	head, err := s.command(ctx, c, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", err
	}
	status, err := s.command(ctx, c, "git", "status", "--porcelain").Output()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(head)) != c.Candidate || len(status) != 0 {
		return "", fmt.Errorf("replay checkout differs from candidate %s", c.Candidate)
	}
	cmd := s.command(ctx, c, "bash", "-c", `TIMEFORMAT='%R'; time "$@" 2>&1`, "measure")
	cmd.Args = append(cmd.Args, argv...)
	var out, elapsed bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &elapsed
	if err := cmd.Start(); err != nil {
		return "", err
	}
	pid := cmd.Process.Pid
	err = cmd.Wait()
	if err != nil && (cmd.ProcessState == nil || !cmd.ProcessState.Exited() || cmd.ProcessState.Success()) {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	wall, err := time.ParseDuration(strings.TrimSpace(elapsed.String()) + "s")
	if err != nil {
		return "", err
	}
	state := cmd.ProcessState
	m := ProcessMeasurement{ProcessID: strconv.Itoa(pid), ParentID: strconv.Itoa(os.Getpid()),
		WorkID: work, RunID: run, Role: role, Candidate: c.Candidate, Command: strings.Join(argv, " "),
		Generation: int64(len(s.Journal) + 1), ExitCode: int64(state.ExitCode()), WallNanos: wall.Nanoseconds(),
		UserNanos: state.UserTime().Nanoseconds(), SystemNanos: state.SystemTime().Nanoseconds(),
		PeakRSSBytes: state.SysUsage().(*syscall.Rusage).Maxrss * 1024}
	s.Journal = append(s.Journal, replayAttempt{m, out.String()})
	o.Processes = append(o.Processes, m)
	return out.String(), nil
}

func replayVerdicts(a replayAttempt) []string {
	if a.Role != "runner" {
		return nil
	}
	if a.WorkID == "lint" || a.WorkID == "compile" {
		if a.ExitCode == 0 {
			return []string{a.WorkID}
		}
		return []string{"!" + a.WorkID}
	}
	var results []string
	for line := range strings.Lines(a.Output) {
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != "---" {
			continue
		}
		switch fields[1] {
		case "PASS:":
			results = append(results, fields[2])
		case "FAIL:":
			results = append(results, "!"+fields[2])
		}
	}
	return results
}

func addReplayVerdicts(o *CutoverObservation, results []string) {
	for _, v := range results {
		if name, ok := strings.CutPrefix(v, "!"); ok {
			if !slices.Contains(o.Findings, name) {
				o.Findings = append(o.Findings, name)
			}
		} else if !slices.Contains(o.Witnesses, v) {
			o.Witnesses = append(o.Witnesses, v)
		}
	}
}

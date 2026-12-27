package rollout

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
)

const (
	// maxOutput bounds the output of a check that is kept in a State.
	maxOutput = 2000
	// startField is the place of a process's start time in /proc/pid/stat, counted after the command name.
	startField = 19
)

func (v Verification) limit() time.Duration {
	return time.Duration(v.DeadlineSeconds) * time.Second
}

// verify looks once at what runs at the destination and how it does. The deadline is recorded before the first look.
func (r *run) verify(ctx context.Context, e *Effect) error {
	criteria := r.verification(e)
	if n := len(e.Verifications); n == 0 || e.Verifications[n-1].Outcome != Pending {
		now := r.now()
		e.Verifications = append(e.Verifications,
			Result{StartedAt: now, Deadline: now.Add(criteria.limit()), Outcome: Pending})
		if err := r.save(ctx); err != nil {
			return err
		}
	}
	result := &e.Verifications[len(e.Verifications)-1]
	left := result.Deadline.Sub(r.now())
	if left <= 0 {
		outcome := Unknown
		for _, check := range result.Checks {
			outcome = Worse(outcome, check.Outcome)
		}
		return r.conclude(ctx, e, outcome, join("the deadline passed before health was established", result.Detail))
	}
	if r.now().Before(result.Next) {
		r.wait(e, result.Detail, result.Next)
		return r.record(ctx)
	}
	limited, cancel := clock.WithTimeout(ctx, r.Clock, left)
	defer cancel()
	result.Tries++
	var outcome Outcome
	var detail string
	if err := r.outside(ctx, func() { outcome, detail = r.look(limited, e, criteria, result) }); err != nil {
		return err
	}
	if ctx.Err() != nil {
		// The call was ended, which says nothing about the destination. The look does not count.
		result.Tries--
		return fmt.Errorf("rollout: %w", context.Cause(ctx))
	}
	now := r.now()
	if outcome == Healthy && now.After(result.Deadline) {
		outcome, detail = Unknown, "health was established only after the deadline"
	}
	next := now.Add(time.Duration(criteria.RetrySeconds) * time.Second)
	if outcome != Healthy && criteria.RetrySeconds > 0 && next.Before(result.Deadline) {
		result.Detail, result.Next = detail, next
		r.wait(e, detail, next)
		return r.record(ctx)
	}
	return r.conclude(ctx, e, outcome, detail)
}

func join(parts ...string) string {
	return strings.TrimSuffix(strings.Join(parts, ": "), ": ")
}

// conclude ends a verification, and the rollout with it unless the destination is healthy.
func (r *run) conclude(ctx context.Context, e *Effect, outcome Outcome, detail string) error {
	now := r.now()
	result := &e.Verifications[len(e.Verifications)-1]
	result.Outcome, result.Detail, result.Next, result.EndedAt = outcome, detail, time.Time{}, now
	r.event(e, HealthEvent, strconv.Itoa(len(e.Verifications)), Event{Outcome: outcome, Detail: detail, At: now})
	if outcome != Healthy {
		return r.stop(ctx, e, outcome, detail)
	}
	return r.record(ctx)
}

// look identifies the running software, applies the checks, and identifies it again.
func (r *run) look(ctx context.Context, e *Effect, criteria Verification, result *Result) (Outcome, string) {
	result.Running, result.Checks = RunningIdentity{}, nil
	seen, outcome, detail := r.identity(ctx, e, criteria.Running)
	result.Running = seen
	if outcome != Healthy {
		return outcome, detail
	}
	for _, check := range criteria.Checks {
		checked, why := r.check(ctx, e, check)
		result.Checks = append(result.Checks, checked)
		if Worse(outcome, checked.Outcome) != outcome {
			outcome, detail = checked.Outcome, "health check "+check.Name+" "+why
		}
	}
	if outcome != Healthy || criteria.Running.PIDFile == "" {
		return outcome, detail
	}
	after, err := identify(criteria.Running.PIDFile)
	if err != nil || after.PID != seen.PID || after.Start != seen.Start {
		return Failed, join("the running process ended or was replaced during its health checks", text(err))
	}
	return Healthy, ""
}

func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// identity establishes which software is in use now.
func (r *run) identity(ctx context.Context, e *Effect, running Running) (RunningIdentity, Outcome, string) {
	if running.PIDFile == "" {
		ran, err := r.target(e).Capture(ctx, running.Command)
		switch {
		case err != nil:
			return RunningIdentity{At: r.now()}, Unknown, "the running software could not be identified: " + err.Error()
		case ran.ExitCode != 0:
			return RunningIdentity{Digest: e.Digest, At: r.now()}, Failed,
				fmt.Sprintf("running the installed program exited with %d:\n%s", ran.ExitCode, brief(ran.Text))
		}
		return RunningIdentity{Digest: e.Digest, At: r.now()}, Healthy, ""
	}
	seen, err := identify(running.PIDFile)
	seen.At = r.now()
	if err != nil {
		return seen, Unknown, "the running process could not be identified: " + err.Error()
	}
	if seen.Digest != e.Digest {
		return seen, Failed, fmt.Sprintf("process %d is running %s, not %s", seen.PID, seen.Digest, e.Digest)
	}
	return seen, Healthy, ""
}

func (r *run) target(e *Effect) publication.Target {
	return publication.Target{
		Package: r.Store.Package(e.Digest), Digest: e.Digest, Destination: r.state.destination(e.Destination).Path,
	}
}

// check applies one health criterion and says why it did not pass. A check that runs the destination is tied to the
// installed content.
func (r *run) check(ctx context.Context, e *Effect, check Check) (CheckResult, string) {
	path := r.state.destination(e.Destination).Path
	var ran capture.Result
	var err error
	if check.Argv[0] == path {
		ran, err = r.target(e).Capture(ctx, check.Argv)
	} else {
		ran, err = capture.Run(ctx, filepath.Dir(path), check.Argv)
	}
	outcome, reason := Judge(check.Expect, ran, err)
	return CheckResult{
		Name: check.Name, Outcome: outcome, ExitCode: ran.ExitCode, Output: brief(ran.Text), At: r.now(),
	}, reason
}

// Judge applies one criterion to the result of a command, and says why it did not pass.
func Judge(expect string, ran capture.Result, err error) (Outcome, string) {
	switch {
	case err != nil:
		return Unknown, "gave no result: " + err.Error()
	case ran.ExitCode < 0:
		return Unknown, "gave no result"
	case ran.ExitCode != 0:
		return Failed, fmt.Sprintf("exited with %d", ran.ExitCode)
	case strings.Contains(ran.Text, expect):
		return Healthy, ""
	case strings.TrimSpace(ran.Text) == "" || ran.Truncated:
		return Unknown, fmt.Sprintf("did not report %q", expect)
	default:
		return Failed, fmt.Sprintf("reported something other than %q", expect)
	}
}

// brief shortens output for a State, keeping its end.
func brief(output string) string {
	output = strings.TrimSpace(output)
	if len(output) <= maxOutput {
		return output
	}
	return "[earlier output omitted]\n" + strings.ToValidUTF8(output[len(output)-maxOutput:], "")
}

// identify reads which program the process in pidFile is executing, from the kernel. The path of the program is not
// used, so a process that kept running across a replacement is seen for what it is.
func identify(pidFile string) (RunningIdentity, error) {
	data, err := os.ReadFile(filepath.Clean(pidFile))
	if err != nil {
		return RunningIdentity{}, fmt.Errorf("read the process id: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return RunningIdentity{}, fmt.Errorf("%s does not hold a process id", pidFile)
	}
	seen := RunningIdentity{PID: pid}
	if seen.Start, err = started(pid); err != nil {
		return seen, err
	}
	program, err := os.Open(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return seen, fmt.Errorf("open the program of process %d: %w", pid, err)
	}
	defer program.Close()
	content := sha256.New()
	if _, err = io.Copy(content, program); err != nil {
		return seen, fmt.Errorf("read the program of process %d: %w", pid, err)
	}
	// The same start time after the read means that the process ID was not reused meanwhile.
	again, err := started(pid)
	if err != nil {
		return seen, err
	}
	if again != seen.Start {
		return seen, errors.New("the process ended while it was identified")
	}
	seen.Digest = "sha256:" + hex.EncodeToString(content.Sum(nil))
	return seen, nil
}

// started returns the kernel's start time of a process, which tells it from a later one with the same ID.
func started(pid int) (string, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", fmt.Errorf("find process %d: %w", pid, err)
	}
	// The command name is in parentheses and can hold any character.
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) <= startField {
		return "", fmt.Errorf("process %d has no start time", pid)
	}
	if state := string(fields[0]); state == "Z" || state == "X" {
		return "", fmt.Errorf("process %d has ended", pid)
	}
	return string(fields[startField]), nil
}

package main

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// runEvidenceAsClock runs `orrery evidence` with args as the session named session, the ORRERY_SESSION a step's shell
// carries, on clock against the daemon socket, as runEvidenceWith does. It writes its stdout to stdout and returns the
// exit code main would report and what was written to stderr.
func runEvidenceAsClock(
	t *testing.T,
	clock rpcretry.Clock,
	session string,
	daemon string,
	stdout io.Writer,
	args ...string,
) (int, string) {
	t.Helper()
	var stderr bytes.Buffer
	err := runEvidenceWith(
		t.Context(),
		clock,
		globals{daemonSocket: daemon},
		args,
		stdout,
		&stderr,
		func(name string) string {
			if name == protocol.EnvSession {
				return session
			}
			return ""
		},
	)
	return report(io.Discard, &stderr, err), stderr.String()
}

// TestCapturesAtCommitListed sends the commit of `evidence captures` to ListCaptures and prints each line orreryd
// returns as it is, one per line, in the order orreryd gives. A missing --commit or an extra argument exits 2 and sends
// nothing, and a refusal naming an unresolved commit exits 1 with orreryd's message.
func TestCapturesAtCommitListed(t *testing.T) {
	t.Parallel()
	t.Run("prints each line in order", func(t *testing.T) {
		t.Parallel()
		fake := &fakeEvidence{captures: []string{
			"capture-2 abc123 ended exit 0 briefs run-2",
			"capture-1 abc123 ended exit 1 briefs run-1",
		}}
		daemon := serveEvidence(t, fake)
		var stdout bytes.Buffer
		code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout,
			"captures", "--commit", "abc123")
		if code != exitOK {
			t.Fatalf("exit status %d, want %d; stderr %q", code, exitOK, stderr)
		}
		want := []string{`captures commit="abc123"`}
		if got := fake.received(); !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
		wantOut := "capture-2 abc123 ended exit 0 briefs run-2\n" +
			"capture-1 abc123 ended exit 1 briefs run-1\n"
		if got := stdout.String(); got != wantOut {
			t.Errorf("stdout %q, want %q", got, wantOut)
		}
		if stderr != "" {
			t.Errorf("stderr %q, want none", stderr)
		}
	})
	t.Run("usage errors exit 2 and send nothing", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"captures"},
			{"captures", "--commit"},
			{"captures", "--commit", "abc123", "extra"},
			{"captures", "extra", "--commit", "abc123"},
		} {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				t.Parallel()
				fake := &fakeEvidence{}
				daemon := serveEvidence(t, fake)
				var stdout bytes.Buffer
				code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout, args...)
				if code != exitUsage {
					t.Errorf("exit status %d, want %d; stderr %q", code, exitUsage, stderr)
				}
				if got := fake.received(); len(got) != 0 {
					t.Errorf("orreryd received %q, want nothing", got)
				}
			})
		}
	})
	t.Run("refusal of an unresolved commit exits 1", func(t *testing.T) {
		t.Parallel()
		fake := &fakeEvidence{refusals: []connect.Code{connect.CodeFailedPrecondition}}
		daemon := serveEvidence(t, fake)
		var stdout bytes.Buffer
		code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout,
			"captures", "--commit", "nope")
		if code != exitFailure {
			t.Errorf("exit status %d, want %d; stderr %q", code, exitFailure, stderr)
		}
		if prefix := "orrery evidence captures: "; !strings.HasPrefix(stderr, prefix) ||
			!strings.Contains(stderr, fakeRefusal) {
			t.Errorf("stderr %q, want orreryd's message %q prefixed with %q", stderr, fakeRefusal, prefix)
		}
		want := []string{`captures commit="nope"`}
		if got := fake.received(); !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout %q, want none", stdout.String())
		}
	})
}

// TestJoinRunningCapture prints attach's state as joined for a run that is still gathering, joined to a capture that has
// not ended, and as the state orreryd gives for a run that is attached, which is judging.
func TestJoinRunningCapture(t *testing.T) {
	t.Parallel()
	fake := &fakeEvidence{runs: []*v1.EvidenceRun{
		{Id: "run-1", Item: "R1", Phase: "red", State: "gathering"},
		{Id: "run-2", Item: "R2", Phase: "green", State: "judging"},
	}}
	daemon := serveEvidence(t, fake)
	var stdout bytes.Buffer
	code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout,
		"attach", "capture-1", "run-1", "run-2")
	if code != exitOK {
		t.Fatalf("exit status %d, want %d; stderr %q", code, exitOK, stderr)
	}
	want := []string{`attach session="gatherer-step" capture="capture-1" briefs=["run-1" "run-2"]`}
	if got := fake.received(); !slices.Equal(got, want) {
		t.Errorf("orreryd received %q, want %q", got, want)
	}
	if got, want := stdout.String(), "run-1 R1 red joined\nrun-2 R2 green judging\n"; got != want {
		t.Errorf("stdout %q, want %q", got, want)
	}
	if stderr != "" {
		t.Errorf("stderr %q, want none", stderr)
	}
}

// TestBriefLeftByJudgement sends the runs and reason of `evidence leave` to LeaveEvidence in the session the environment
// names, and prints each run it left on one line. A missing --reason or no run exits 2 and sends nothing, and orreryd's
// refusal of an empty reason exits 1 with its message.
func TestBriefLeftByJudgement(t *testing.T) {
	t.Parallel()
	t.Run("sends the runs and reason and prints each run", func(t *testing.T) {
		t.Parallel()
		fake := &fakeEvidence{runs: []*v1.EvidenceRun{
			{Id: "run-1", Item: "R1", Phase: "red", State: "waiting"},
			{Id: "run-2", Item: "R2", Phase: "green", State: "waiting"},
		}}
		daemon := serveEvidence(t, fake)
		var stdout bytes.Buffer
		code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout,
			"leave", "run-1", "run-2", "--reason", "no command at this commit shows the conclusion")
		if code != exitOK {
			t.Fatalf("exit status %d, want %d; stderr %q", code, exitOK, stderr)
		}
		want := []string{`leave session="gatherer-step" briefs=["run-1" "run-2"] ` +
			`reason="no command at this commit shows the conclusion"`}
		if got := fake.received(); !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
		if got, want := stdout.String(), "run-1 R1 red waiting\nrun-2 R2 green waiting\n"; got != want {
			t.Errorf("stdout %q, want %q", got, want)
		}
		if stderr != "" {
			t.Errorf("stderr %q, want none", stderr)
		}
	})
	t.Run("usage errors exit 2 and send nothing", func(t *testing.T) {
		t.Parallel()
		for _, args := range [][]string{
			{"leave", "run-1"},
			{"leave", "--reason", "x"},
			{"leave", "run-1", "--reason"},
			{"leave", "run-1", "--reason", "a", "--reason", "b"},
			{"leave", "run-1", "--limit", "5", "--reason", "x"},
		} {
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				t.Parallel()
				fake := &fakeEvidence{}
				daemon := serveEvidence(t, fake)
				var stdout bytes.Buffer
				code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout, args...)
				if code != exitUsage {
					t.Errorf("exit status %d, want %d; stderr %q", code, exitUsage, stderr)
				}
				if got := fake.received(); len(got) != 0 {
					t.Errorf("orreryd received %q, want nothing", got)
				}
			})
		}
	})
	t.Run("orreryd refusing an empty reason exits 1 with its message", func(t *testing.T) {
		t.Parallel()
		fake := &fakeEvidence{refusals: []connect.Code{connect.CodeInvalidArgument}}
		daemon := serveEvidence(t, fake)
		var stdout bytes.Buffer
		code, stderr := runEvidenceAsClock(t, newHoldClock(), "gatherer-step", daemon, &stdout,
			"leave", "run-1", "--reason", "")
		if code != exitFailure {
			t.Errorf("exit status %d, want %d; stderr %q", code, exitFailure, stderr)
		}
		if prefix := "orrery evidence leave: "; !strings.HasPrefix(stderr, prefix) ||
			!strings.Contains(stderr, fakeRefusal) {
			t.Errorf("stderr %q, want orreryd's message %q prefixed with %q", stderr, fakeRefusal, prefix)
		}
		want := []string{`leave session="gatherer-step" briefs=["run-1"] reason=""`}
		if got := fake.received(); !slices.Equal(got, want) {
			t.Errorf("orreryd received %q, want %q", got, want)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout %q, want none", stdout.String())
		}
	})
}

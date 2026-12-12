package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// requireStepFormGone runs `orrery step` with args against a Steps fake. The command exits 2 with the usage error that
// says `orrery tool --help` lists the tools, writes nothing to stdout, and sends orreryd nothing.
func requireStepFormGone(t *testing.T, args ...string) {
	t.Helper()
	fake := &stepsFake{}
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	serveStepsFake(t, daemon, fake)
	var stdout bytes.Buffer
	res := awaitOrrery(t, startOrrery(t, &stdout, append([]string{"--socket", daemon, "step"}, args...)...))
	if res.code != exitUsage {
		t.Errorf("exit status %d, want %d; stderr %q", res.code, exitUsage, res.stderr)
	}
	if !strings.Contains(res.stderr, "`orrery tool --help` lists the tools") {
		t.Errorf("stderr %q, want the usage error saying `orrery tool --help` lists the tools", res.stderr)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout %q, want nothing", stdout.String())
	}
	if got := fake.received(); len(got) != 0 {
		t.Errorf("orreryd received %q, want nothing", got)
	}
}

// TestBypassFormsGoneStepBare checks that `orrery step` with no argument is refused as the usage error the tools name.
func TestBypassFormsGoneStepBare(t *testing.T) {
	t.Parallel()
	requireStepFormGone(t)
}

// TestBypassFormsGoneStepStatus checks that `orrery step status s1` is refused as the usage error the tools name.
func TestBypassFormsGoneStepStatus(t *testing.T) {
	t.Parallel()
	requireStepFormGone(t, "status", "s1")
}

// TestBypassFormsGoneStepCheck checks that `orrery step check s1 gate` is refused as the usage error the tools name.
func TestBypassFormsGoneStepCheck(t *testing.T) {
	t.Parallel()
	requireStepFormGone(t, "check", "s1", "gate")
}

// TestBypassFormsGoneStepResume checks that `orrery step resume s1` is refused as the usage error the tools name.
func TestBypassFormsGoneStepResume(t *testing.T) {
	t.Parallel()
	requireStepFormGone(t, "resume", "s1")
}

// TestBypassFormsGoneStepHelpFlag checks that a help flag after `orrery step` is one of the arguments it refuses, not a
// request for the usage text.
func TestBypassFormsGoneStepHelpFlag(t *testing.T) {
	t.Parallel()
	requireStepFormGone(t, "--help")
}

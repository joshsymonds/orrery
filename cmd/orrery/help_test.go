package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// TestHelpFlagPrintsUsageAndExitsZero asks for help at each place a help flag is read: before the subcommand, as a
// subcommand's first argument, as a verb's first argument, and among a command's own flags. Each prints the usage text
// on stdout, nothing on stderr, and exits 0, and none dials the daemon socket, which does not exist.
func TestHelpFlagPrintsUsageAndExitsZero(t *testing.T) {
	t.Parallel()
	cases := [][]string{
		{"--help"},
		{"-h"},
		{"fleet", "--help"},
		{"fleet", "validate", "--help"},
		{"gateway", "--help"},
		{"gateway", "-help"},
		{"routes", "--help"},
		{"routes", "import", "--help"},
		{"plan", "get", "--help"},
		{"plan", "trace", "--help"},
		{"plan", "decide", "--help"},
		{"change", "--help"},
		{"change", "get", "--help"},
		{"change", "get", "some-epic", "--help"},
		{"change", "answer", "some-epic", "-h"},
		{"session", "say", "--help"},
		{"run", "--help"},
		{"events", "--help"},
		{"node", "--help"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			daemon := filepath.Join(t.TempDir(), "orreryd.sock")
			var stdout, stderr bytes.Buffer
			code := run(append([]string{"--socket", daemon}, args...), nil, &stdout, &stderr, envFrom(nil))
			if code != exitOK {
				t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitOK, stderr.String())
			}
			if !strings.Contains(stdout.String(), "fleet validate --explain .orrery/fleet.toml") {
				t.Error("missing fleet validation usage")
			}
			if !strings.Contains(stdout.String(), "plan trace") {
				t.Error("missing proof trace usage")
			}
			if stdout.String() != usageText {
				t.Errorf("stdout = %q, want the usage text", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing", stderr.String())
			}
		})
	}
}

// TestHelpFlagAsTextIsLeftToTheCommand gives a help flag where a command reads free text, a session say's TEXT. It is
// sent as text, not read as help, so the command dials the daemon socket, which does not exist, and fails with 1. Its
// retries wait on a fake clock, so the failure comes at once.
func TestHelpFlagAsTextIsLeftToTheCommand(t *testing.T) {
	t.Parallel()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	var stdout, stderr bytes.Buffer
	code := runWithClock(
		[]string{"--socket", daemon, "session", "say", "some-session", "--help"},
		nil,
		&stdout,
		&stderr,
		envFrom(nil),
		newHoldClock(),
	)
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitFailure, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), usageText) {
		t.Errorf("stdout = %q, want no usage text", stdout.String())
	}
}

func TestUsageTextListsLocalAndRemoteUsage(t *testing.T) {
	t.Parallel()
	for _, form := range []string{
		"usage --url URL [--days N] [--json]",
		"usage --local [--design ID] [--contract ID] [--change ID] [--task T1] [--requirement ID] [--profile NAME]\n      " +
			"[--store PATH] [--ledger PATH] [--json]",
	} {
		if !strings.Contains(usageText, "\n  "+form+" ") && !strings.Contains(usageText, "\n  "+form+"\n") {
			t.Errorf("usage text does not list %q:\n%s", form, usageText)
		}
	}
}

// TestUsageTextListsGateTail lists --gate-tail BYTES on the holder gate line, the flag holder takes with --gate-limit.
func TestUsageTextListsGateTail(t *testing.T) {
	t.Parallel()
	const line = "\n  holder --session NAME [--state-dir DIR] --gate-limit SECONDS [--gate-tail BYTES] " +
		"-- PATH [ARGS...]"
	if !strings.Contains(usageText, line) {
		t.Errorf("usage text does not list the gate tail flag:\n%s", usageText)
	}
}

// TestUsageTextListsTheToolCommand checks that the usage text lists `orrery tool NAME`, the command that runs a tool.
func TestUsageTextListsTheToolCommand(t *testing.T) {
	t.Parallel()
	if !strings.Contains(usageText, "\n  tool NAME ") {
		t.Fatalf("usage text does not list `orrery tool NAME`: %q", usageText)
	}
}

// TestUsageTextDropsTheStepForms checks that the usage text lists no `orrery step` form: the step tools that replace
// them are listed by `orrery tool --help`.
func TestUsageTextDropsTheStepForms(t *testing.T) {
	t.Parallel()
	for _, form := range []string{"\n  step resume ID", "\n  step status ID", "\n  step check ID"} {
		if strings.Contains(usageText, form) {
			t.Errorf("usage text lists %q, want no step form:\n%s", form, usageText)
		}
	}
}

// TestHelpFlagAtToolIsLeftToTheToolCommand checks that `orrery tool --help` is not the usage text: the tool command
// answers its own help flag with the tools it lists, and exits 0 without reading stdin or dialing the daemon.
func TestHelpFlagAtToolIsLeftToTheToolCommand(t *testing.T) {
	t.Parallel()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	var stdout, stderr bytes.Buffer
	code := run([]string{"--socket", daemon, "tool", "--help"}, nil, &stdout, &stderr, envFrom(nil))
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitOK, stderr.String())
	}
	if stdout.String() == usageText {
		t.Errorf("stdout is the usage text, want the tools the command lists")
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
}

// TestRoutesImportRefusesAFlagAsItsFile checks that `orrery routes import` refuses a flag in place of FILE as a usage
// error naming the flag, rather than reading a file of that name, and dials nothing.
func TestRoutesImportRefusesAFlagAsItsFile(t *testing.T) {
	t.Parallel()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	code, stdout, stderr := runRoutesCLI(t, daemon, "import", "--bogus")
	if code != exitUsage {
		t.Fatalf("exit code = %d, want %d; stderr %q", code, exitUsage, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if want := "routes import: flag provided but not defined: -bogus"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to name the flag: %q", stderr, want)
	}
}

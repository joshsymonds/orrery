package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// bypassToolsListed is the text every refusal of a removed form gives: where the tools are listed.
const bypassToolsListed = "`orrery tool --help` lists the tools"

// assertFormGone runs `orrery --socket DAEMON ARGS...`, a removed form, and checks that it exits 2, writes nothing to
// stdout, and says on stderr that the form is removed and that `orrery tool --help` lists the tools. The daemon socket
// names no file, so a form that dialed it would exit 1 instead.
func assertFormGone(t *testing.T, args ...string) {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"--socket", daemon}, args...), nil, &stdout, &stderr, envFrom(nil))
	if code != exitUsage {
		t.Errorf("exit = %d, want %d; stderr %q", code, exitUsage, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	if want := args[0] + ": this form is removed"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr = %q, want it to say %q", stderr.String(), want)
	}
	if !strings.Contains(stderr.String(), bypassToolsListed) {
		t.Errorf("stderr = %q, want it to say %q", stderr.String(), bypassToolsListed)
	}
	first, _, _ := strings.Cut(stderr.String(), "\n")
	t.Logf("exit %d; stderr %q", code, first)
}

// TestBypassFormsGoneCron checks that `orrery cron` exits 2 with the usage error naming the tools, bare, with each verb
// the form had, and with a help flag, which the removed form reads no more than its arguments.
func TestBypassFormsGoneCron(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"cron"}, {"cron", "list"}, {"cron", "delete", "x"}, {"cron", "--help"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			assertFormGone(t, args...)
		})
	}
}

// TestBypassFormsGoneFailures checks that `orrery failures` exits 2 with the usage error naming the tools, bare, with
// each verb the form had, and with a help flag, which the removed form reads no more than its arguments.
func TestBypassFormsGoneFailures(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"failures"}, {"failures", "list"}, {"failures", "show", "1"}, {"failures", "set", "1", "fixed"},
		{"failures", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			assertFormGone(t, args...)
		})
	}
}

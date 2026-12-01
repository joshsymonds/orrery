package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the owner's git configuration out of every git the tests and the program run: an empty global
// configuration and no system one, so a scratch repository commits, hooks and tags only as its own configuration says.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "orrery-deploy-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "make the test directory: %v\n", err)
		os.Exit(1)
	}
	global := filepath.Join(dir, "gitconfig")
	if err = os.WriteFile(global, nil, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write the empty git configuration: %v\n", err)
		os.Exit(1)
	}
	os.Setenv("GIT_CONFIG_GLOBAL", global)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	if err = os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "remove the test directory: %v\n", err)
	}
	os.Exit(code)
}

// TestOrreryReleaseStepsPinUsage: a command line with no subcommand, an unknown subcommand, an unknown mode or no
// -candidate exits 2 and names the usage. update and hosts are not subcommands yet, so they are unknown too. Each runs
// nothing and prints nothing on stdout.
func TestOrreryReleaseStepsPinUsage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cases := [][]string{
		{},
		{"deploy", "check", "-candidate", w.base},
		{"update", "check", "-candidate", w.base},
		{"hosts", "run", "-candidate", w.base},
		{"pin"},
		{"pin", "verify", "-candidate", w.base},
		{"pin", "check", "-branch", "main", "-prefix", "v", "-flake", "/nix-config", "-input", "orrery",
			"-url", flakeURL},
	}
	for _, args := range cases {
		res := w.run(args...)
		wantCode(t, res, exitUsage)
		wantOut(t, "stderr", res.stderr, usageLine)
		if res.stdout != "" {
			t.Errorf("a refused command line %q printed %q", args, res.stdout)
		}
	}
	if len(w.machine.calls) != 0 {
		t.Errorf("refused command lines ran %v", w.machine.calls)
	}
}

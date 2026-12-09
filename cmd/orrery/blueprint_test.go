package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutlineGrammarCheckCommand runs `orrery blueprint check FILE` on a valid outline, which exits 0 and prints
// nothing, and on an invalid one, which exits 1 and names each fault with its file and line. Both are invented.
func TestOutlineGrammarCheckCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	valid := filepath.Join(dir, "valid.outline")
	invalid := filepath.Join(dir, "invalid.outline")
	writeFile(t, valid, "document invented-sheet looks=sha256:0a1b2c\n"+
		"  hdr plan \"Invented header\"\n"+
		"    cell set \"Invented cell\" epics=\"alpha\"\n"+
		"  foot todo \"Invented footer\"\n")
	writeFile(t, invalid, "document invented-sheet\n"+
		"  hdr bogus \"Invented header\"\n"+
		"  foot set Invented footer\n"+
		"    cell plan \"Invented cell\" Epics=\"alpha\"\n")

	t.Run("valid outline is accepted", func(t *testing.T) {
		t.Parallel()
		var stderr bytes.Buffer
		code := blueprintRun(t, valid, &stderr)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitOK, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr = %q, want nothing", stderr.String())
		}
	})

	t.Run("invalid outline names each fault with its line", func(t *testing.T) {
		t.Parallel()
		var stderr bytes.Buffer
		code := blueprintRun(t, invalid, &stderr)
		if code != exitFailure {
			t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitFailure, stderr.String())
		}
		lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
		want := []struct {
			line   int
			reason string
		}{
			{2, `kind "bogus" is not one of`},
			{3, "double-quoted string"},
			{4, "an attribute is"},
		}
		if len(lines) != len(want) {
			t.Fatalf("stderr has %d lines, want %d:\n%s", len(lines), len(want), stderr.String())
		}
		for i, w := range want {
			prefix := fmt.Sprintf("%s:%d: ", invalid, w.line)
			if !strings.HasPrefix(lines[i], prefix) || !strings.Contains(lines[i], w.reason) {
				t.Errorf("fault %d = %q, want it to start %q and say %q", i, lines[i], prefix, w.reason)
			}
		}
	})

	t.Run("a wrong argument list is a usage error", func(t *testing.T) {
		t.Parallel()
		var stderr bytes.Buffer
		code := run([]string{"blueprint", "check"}, nil, &bytes.Buffer{}, &stderr, envFrom(nil))
		if code != exitUsage {
			t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitUsage, stderr.String())
		}
	})
}

// blueprintRun runs `orrery blueprint check` on file, and returns the exit code. Its stdout must stay empty.
func blueprintRun(t *testing.T, file string, stderr *bytes.Buffer) int {
	t.Helper()
	var stdout bytes.Buffer
	code := run([]string{"blueprint", "check", file}, nil, &stdout, stderr, envFrom(nil))
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	return code
}

// writeFile writes text to path, failing the test when it cannot.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

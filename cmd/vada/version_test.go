package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/buildinfo"
)

// TestVersionCLI runs the binary that holdertest.Main installs, hard-linked as vada into an install with the build
// marker each case gives, from a decoy checkout whose git commit and build marker are not the install's, with the
// controller's socket absent. A usable marker prints its trimmed commit; any other prints unknown, never a guess.
func TestVersionCLI(t *testing.T) {
	t.Parallel()
	built, err := exec.LookPath("vada")
	if err != nil {
		t.Fatalf("find vada on PATH: %v", err)
	}
	if !regexp.MustCompile(`(?m)^  version(\s|$)`).MatchString(usageText) {
		t.Errorf("usage does not list the version subcommand:\n%s", usageText)
	}
	const (
		full1   = "0123456789abcdef0123456789abcdef01234567"
		full256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		unknown = "unknown\n"
	)
	refused := func(arg string) string {
		return fmt.Sprintf("vada: version takes no arguments, got %q\n%s", arg, usageText)
	}
	// The decoy is a working directory with a build marker of its own; whatever version reads from it is a guess.
	decoy := t.TempDir()
	decoyMarker := filepath.Join(decoy, buildinfo.CommitFile)
	if err := os.MkdirAll(filepath.Dir(decoyMarker), 0o700); err != nil {
		t.Fatalf("make the decoy's marker directory: %v", err)
	}
	if err := os.WriteFile(decoyMarker, []byte("fedcba9876543210fedcba9876543210fedcba98\n"), 0o600); err != nil {
		t.Fatalf("write the decoy's marker: %v", err)
	}
	for _, tc := range []struct {
		name, marker string
		// absent leaves no marker, and directory puts a directory in its place.
		absent, directory bool
		symlink           bool
		args              []string
		code              int
		stdout, stderr    string
	}{
		{name: "SHA-1", marker: full1 + "\n", stdout: full1 + "\n"},
		{name: "invoked through a symlink", symlink: true, marker: full1 + "\n", stdout: full1 + "\n"},
		{name: "SHA-256", marker: full256 + "\n", stdout: full256 + "\n"},
		{name: "without a newline", marker: full1, stdout: full1 + "\n"},
		{name: "surrounding whitespace", marker: " \t\n" + full256 + "\r\n\n ", stdout: full256 + "\n"},
		{name: "missing", absent: true, stdout: unknown},
		{name: "a directory", directory: true, stdout: unknown},
		{name: "empty", stdout: unknown},
		{name: "only whitespace", marker: " \n\t\n", stdout: unknown},
		{name: "abbreviated", marker: full1[:7] + "\n", stdout: unknown},
		{name: "truncated SHA-1", marker: full1[:39] + "\n", stdout: unknown},
		{name: "between the lengths", marker: full1 + "8\n", stdout: unknown},
		{name: "truncated SHA-256", marker: full256[:63] + "\n", stdout: unknown},
		{name: "overlong SHA-256", marker: full256 + "0\n", stdout: unknown},
		{name: "uppercase", marker: strings.ToUpper(full1) + "\n", stdout: unknown},
		{name: "non-hexadecimal", marker: full1[:39] + "g\n", stdout: unknown},
		{name: "a tag", marker: "v0.86.509\n", stdout: unknown},
		{name: "dirty suffix", marker: full1 + "-dirty\n", stdout: unknown},
		{name: "labeled", marker: "commit " + full1 + "\n", stdout: unknown},
		{name: "inner space", marker: full1[:20] + " " + full1[20:] + "\n", stdout: unknown},
		{name: "NUL byte", marker: full1 + "\x00\n", stdout: unknown},
		{name: "extra line after", marker: full1 + "\nextra\n", stdout: unknown},
		{name: "extra line before", marker: "note\n" + full1 + "\n", stdout: unknown},
		{name: "two commits", marker: full1 + "\n" + full256 + "\n", stdout: unknown},
		{name: "usage", args: []string{"--help"}, stdout: usageText},
		{name: "extra argument", args: []string{"extra"}, code: exitUsage, stderr: refused("extra")},
		{name: "flag", args: []string{"--short"}, code: exitUsage, stderr: refused("--short")},
		{name: "two arguments", args: []string{"extra", "more"}, code: exitUsage, stderr: refused("extra")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			exe, marker := filepath.Join(root, "bin", "vada"), filepath.Join(root, buildinfo.CommitFile)
			for _, dir := range []string{filepath.Dir(exe), filepath.Dir(marker)} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("make %s: %v", dir, err)
				}
			}
			if err := os.Link(built, exe); err != nil {
				t.Fatalf("link the installed vada: %v", err)
			}
			if tc.symlink {
				link := filepath.Join(t.TempDir(), "client")
				if err := os.Symlink(exe, link); err != nil {
					t.Fatalf("symlink to installed vada: %v", err)
				}
				exe = link
			}
			var err error
			switch {
			case tc.absent:
			case tc.directory:
				err = os.Mkdir(marker, 0o700)
			default:
				err = os.WriteFile(marker, []byte(tc.marker), 0o600)
			}
			if err != nil {
				t.Fatalf("set the build marker: %v", err)
			}
			cmd := exec.CommandContext(t.Context(), exe, append([]string{"version"}, tc.args...)...)
			cmd.Dir = decoy
			absent := filepath.Join(root, "absent")
			cmd.Env = []string{"VADA_SOCKET=" + filepath.Join(absent, "vadad.sock"), "XDG_RUNTIME_DIR=" + absent}
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			code := exitOK
			var exit *exec.ExitError
			if err := cmd.Run(); errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatalf("run %s: %v", exe, err)
			}
			if code != tc.code || stdout.String() != tc.stdout || stderr.String() != tc.stderr {
				t.Errorf("%s version %v = exit %d, stdout %q, stderr %q; want exit %d, stdout %q, stderr %q",
					filepath.Base(exe), tc.args, code, stdout.String(), stderr.String(), tc.code, tc.stdout, tc.stderr)
			}
		})
	}
}

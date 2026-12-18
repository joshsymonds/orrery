package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

const (
	// versionTestHelperEnv makes the test binary, re-run as TestVersionHelperProcess, act as an installed orrery.
	versionTestHelperEnv = "ORRERY_VERSION_TEST_HELPER"
	// versionTestCLI runs the orrery command line given after "--".
	versionTestCLI = "cli"
	// versionTestNodeBuild prints what nodeBuild reads for the installed executable.
	versionTestNodeBuild = "node-build"

	// versionTestSHA1 and versionTestSHA256 are full commit ids an installed build records.
	versionTestSHA1   = "0123456789abcdef0123456789abcdef01234567"
	versionTestSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	// versionTestDecoy is the commit of the checkout the command runs in, which is never the installed build's.
	versionTestDecoy = "fedcba9876543210fedcba9876543210fedcba98"
	// versionTestUnknown is what version prints when the installed build records no usable commit.
	versionTestUnknown = "unknown\n"
)

// TestVersionHelperProcess is not a test. The version tests re-run the test binary from a temporary install, with
// versionTestHelperEnv set, so it runs as that install's orrery. Without the variable it does nothing. It exits by
// syscall.Exit for the reason TestRunHelperProcess gives.
func TestVersionHelperProcess(_ *testing.T) {
	switch os.Getenv(versionTestHelperEnv) {
	case "":
		return
	case versionTestNodeBuild:
		fmt.Fprintln(os.Stdout, nodeBuild(slog.New(slog.DiscardHandler)))
		syscall.Exit(exitOK)
	default:
		syscall.Exit(run(flag.Args(), os.Stdin, os.Stdout, os.Stderr, os.Getenv))
	}
}

// installedOrrery is an installed orrery: the test binary at root/bin/orrery and its build marker at
// root/share/orrery/commit, where a build records its commit (buildCommitFile). checkout is the directory each run
// starts in, a separate checkout at versionTestDecoy.
type installedOrrery struct {
	root     string
	exe      string
	marker   string
	checkout string
}

// newInstalledOrrery installs source, a copy of the test binary, as a fresh install with no build marker. It links
// source when it can and copies it otherwise.
func newInstalledOrrery(t *testing.T, source string) installedOrrery {
	t.Helper()
	root := t.TempDir()
	inst := installedOrrery{
		root:     root,
		exe:      filepath.Join(root, "bin", "orrery"),
		marker:   filepath.Join(root, buildCommitFile),
		checkout: decoyCheckout(t),
	}
	for _, dir := range []string{filepath.Dir(inst.exe), filepath.Dir(inst.marker)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("make %s: %v", dir, err)
		}
	}
	linkOrCopy(t, source, inst.exe)
	return inst
}

// stashTestBinary installs the test binary itself. Call it before t.Parallel, so a copy, when a link is refused, is
// written while no other test forks; each subtest then links the stash's executable into an install of its own.
func stashTestBinary(t *testing.T) installedOrrery {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	return newInstalledOrrery(t, self)
}

// linkOrCopy makes dst the executable src: a hard link, so the process's own executable path is dst, or a copy when
// the link is refused. The copy holds syscall.ForkLock as exectest.WriteFile does, so no fork inherits it open.
func linkOrCopy(t *testing.T, src, dst string) {
	t.Helper()
	if os.Link(src, dst) == nil {
		return
	}
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	_, copyErr := io.Copy(out, in)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		t.Fatalf("copy %s to %s: %v", src, dst, err)
	}
}

// decoyCheckout returns a directory that looks like another orrery checkout and build at versionTestDecoy: a detached
// .git at that commit and a build marker of its own. Whatever version reads from it is a guess.
func decoyCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{".git/objects", ".git/refs/heads", "bin", "share/orrery"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatalf("make %s: %v", sub, err)
		}
	}
	for name, text := range map[string]string{
		".git/HEAD":            versionTestDecoy + "\n",
		".git/refs/heads/main": versionTestDecoy + "\n",
		".git/config":          "[core]\n\trepositoryformatversion = 0\n\tbare = false\n",
		buildCommitFile:        versionTestDecoy + "\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

// record writes text as the install's build marker.
func (inst installedOrrery) record(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(inst.marker, []byte(text), 0o600); err != nil {
		t.Fatalf("write the build marker: %v", err)
	}
}

// installedRun is how a run of an installed orrery ended.
type installedRun struct {
	code           int
	stdout, stderr string
}

// run runs the install's executable as the helper in mode, with args as orrery's command line, from the decoy
// checkout, with the controller's socket absent.
func (inst installedOrrery) run(t *testing.T, mode string, args ...string) installedRun {
	t.Helper()
	argv := append([]string{"-test.run=^TestVersionHelperProcess$", "--"}, args...)
	cmd := exec.CommandContext(t.Context(), inst.exe, argv...)
	cmd.Dir = inst.checkout
	cmd.Env = inst.environ(mode)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	res := installedRun{}
	var exit *exec.ExitError
	switch err := cmd.Run(); {
	case err == nil:
	case errors.As(err, &exit):
		res.code = exit.ExitCode()
	default:
		t.Fatalf("run the installed orrery: %v", err)
	}
	res.stdout, res.stderr = stdout.String(), stderr.String()
	return res
}

// environ is the environment of a run: the test's, without its ORRERY_ and GIT_ variables, with the helper mode, an
// orreryd socket that does not exist and temporary files inside the install.
func (inst installedOrrery) environ(mode string) []string {
	inherited := os.Environ()
	env := make([]string, 0, len(inherited)+4)
	for _, entry := range inherited {
		if !strings.HasPrefix(entry, "ORRERY_") && !strings.HasPrefix(entry, "GIT_") {
			env = append(env, entry)
		}
	}
	return append(env,
		versionTestHelperEnv+"="+mode,
		"ORRERY_SOCKET="+filepath.Join(inst.root, "absent", "orreryd.sock"),
		"XDG_RUNTIME_DIR="+filepath.Join(inst.root, "absent"),
		"TMPDIR="+inst.root,
	)
}

// wantVersionOutput fails t unless res printed want alone on stdout, nothing on stderr, and exited 0.
func wantVersionOutput(t *testing.T, res installedRun, want string) {
	t.Helper()
	if res.code != exitOK || res.stdout != want || res.stderr != "" {
		t.Errorf("orrery version = exit %d, stdout %q, stderr %q; want exit 0, stdout %q, empty stderr",
			res.code, res.stdout, res.stderr, want)
	}
}

// TestVersionPrintsTheInstalledCommit prints the full SHA-1 or SHA-256 commit the installed build records, trimmed of
// surrounding whitespace, then one newline, with the controller unavailable.
func TestVersionPrintsTheInstalledCommit(t *testing.T) {
	stash := stashTestBinary(t)
	t.Parallel()
	for _, tc := range []struct {
		name, marker, want string
	}{
		{"SHA-1", versionTestSHA1 + "\n", versionTestSHA1},
		{"SHA-256", versionTestSHA256 + "\n", versionTestSHA256},
		{"without a newline", versionTestSHA1, versionTestSHA1},
		{"surrounding whitespace", " \t\n" + versionTestSHA256 + "\r\n\n ", versionTestSHA256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inst := newInstalledOrrery(t, stash.exe)
			inst.record(t, tc.marker)
			wantVersionOutput(t, inst.run(t, versionTestCLI, "version"), tc.want+"\n")
		})
	}
}

// TestVersionIgnoresTheCheckoutItRunsIn answers with the installed build's commit when it runs inside another
// checkout, whose .git and build marker name a different commit.
func TestVersionIgnoresTheCheckoutItRunsIn(t *testing.T) {
	inst := stashTestBinary(t)
	t.Parallel()
	inst.record(t, versionTestSHA256+"\n")
	res := inst.run(t, versionTestCLI, "version")
	if strings.Contains(res.stdout, versionTestDecoy) {
		t.Errorf("orrery version printed the working directory's commit %s: %q", versionTestDecoy, res.stdout)
	}
	wantVersionOutput(t, res, versionTestSHA256+"\n")
}

// TestVersionPrintsUnknownWithoutAUsableMarker prints unknown for a build marker that is missing, unreadable, empty or
// malformed, never a guess from the working directory's checkout and never the malformed text.
func TestVersionPrintsUnknownWithoutAUsableMarker(t *testing.T) {
	stash := stashTestBinary(t)
	t.Parallel()
	for _, tc := range []struct {
		name   string
		marker string
		// absent leaves no marker, and directory puts a directory in its place.
		absent, directory bool
	}{
		{name: "missing", absent: true},
		{name: "a directory", directory: true},
		{name: "empty", marker: ""},
		{name: "only whitespace", marker: " \n\t\n"},
		{name: "abbreviated", marker: versionTestSHA1[:7] + "\n"},
		{name: "truncated SHA-1", marker: versionTestSHA1[:39] + "\n"},
		{name: "between the lengths", marker: versionTestSHA1 + "8\n"},
		{name: "truncated SHA-256", marker: versionTestSHA256[:63] + "\n"},
		{name: "overlong SHA-256", marker: versionTestSHA256 + "0\n"},
		{name: "uppercase", marker: strings.ToUpper(versionTestSHA1) + "\n"},
		{name: "non-hexadecimal", marker: versionTestSHA1[:39] + "g\n"},
		{name: "a tag", marker: "v0.86.509\n"},
		{name: "dirty suffix", marker: versionTestSHA1 + "-dirty\n"},
		{name: "labelled", marker: "commit " + versionTestSHA1 + "\n"},
		{name: "inner space", marker: versionTestSHA1[:20] + " " + versionTestSHA1[20:] + "\n"},
		{name: "NUL byte", marker: versionTestSHA1 + "\x00\n"},
		{name: "extra line after", marker: versionTestSHA1 + "\nextra\n"},
		{name: "extra line before", marker: "note\n" + versionTestSHA1 + "\n"},
		{name: "two commits", marker: versionTestSHA1 + "\n" + versionTestSHA256 + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			inst := newInstalledOrrery(t, stash.exe)
			switch {
			case tc.absent:
			case tc.directory:
				if err := os.Mkdir(inst.marker, 0o700); err != nil {
					t.Fatalf("make the marker a directory: %v", err)
				}
			default:
				inst.record(t, tc.marker)
			}
			wantVersionOutput(t, inst.run(t, versionTestCLI, "version"), versionTestUnknown)
		})
	}
}

// TestVersionRefusesExtraArguments refuses any argument after version as a usage error that names version, with the
// usage text, and prints nothing on stdout.
func TestVersionRefusesExtraArguments(t *testing.T) {
	t.Parallel()
	absent := filepath.Join(t.TempDir(), "orreryd.sock")
	for _, args := range [][]string{{"extra"}, {"--short"}, {"extra", "more"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := run(append([]string{"--socket", absent, "version"}, args...), nil, &stdout, &stderr, envFrom(nil))
			if code != exitUsage || stdout.Len() != 0 {
				t.Fatalf("orrery version %v = exit %d, stdout %q; want exit %d and empty stdout",
					args, code, stdout.String(), exitUsage)
			}
			first, _, _ := strings.Cut(stderr.String(), "\n")
			if !strings.HasPrefix(first, "orrery: version") || strings.Contains(first, "unknown subcommand") {
				t.Errorf("first stderr line %q, want version's own usage error", first)
			}
			if !strings.HasSuffix(stderr.String(), usageText) {
				t.Errorf("stderr does not end with the usage text:\n%s", stderr.String())
			}
		})
	}
}

// TestUsageListsTheVersionSubcommand lists version as a subcommand in the usage the CLI prints.
func TestUsageListsTheVersionSubcommand(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version", "--help"}, nil, &stdout, &stderr, envFrom(nil)); code != exitOK {
		t.Fatalf("orrery version --help = exit %d, stderr %q; want exit 0", code, stderr.String())
	}
	if !regexp.MustCompile(`(?m)^  version(\s|$)`).MatchString(stdout.String()) {
		t.Errorf("usage does not list the version subcommand:\n%s", stdout.String())
	}
}

// TestNodeBuildStillReadsTheInstalledMarker keeps nodeBuild's reading of the marker: its trimmed text, or "" when
// there is none.
func TestNodeBuildStillReadsTheInstalledMarker(t *testing.T) {
	inst := stashTestBinary(t)
	t.Parallel()
	if res := inst.run(t, versionTestNodeBuild); res.code != exitOK || res.stdout != "\n" {
		t.Errorf("nodeBuild with no marker = exit %d, stdout %q, stderr %q; want an empty line",
			res.code, res.stdout, res.stderr)
	}
	inst.record(t, " \n"+versionTestSHA1+"\n")
	if res := inst.run(t, versionTestNodeBuild); res.code != exitOK || res.stdout != versionTestSHA1+"\n" {
		t.Errorf("nodeBuild = exit %d, stdout %q, stderr %q; want %s",
			res.code, res.stdout, res.stderr, versionTestSHA1)
	}
}

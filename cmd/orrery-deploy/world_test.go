package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// flakeURL is the url a test's pin sets the orrery input to.
const flakeURL = "github:joshsymonds/orrery/" + tagSlot

// gitIn runs git in dir as the tests' own git, with an identity and no commit signing, and returns its trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitTry(dir, args...)
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return out
}

// gitTry runs git in dir as gitIn does and returns its trimmed combined output and its error.
func gitTry(dir string, args ...string) (string, error) {
	full := append([]string{
		"-C", dir,
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgsign=false",
	}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// writeFile writes text to file under dir, making its directories.
func writeFile(t *testing.T, dir, file, text string) {
	t.Helper()
	path := filepath.Join(dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("make directories of %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// makeExecutable lets the owner run the file at path, as git needs of a hook.
func makeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

// commitFile commits file, holding text, on the checked-out branch of dir, and returns the commit.
func commitFile(t *testing.T, dir, file, text string) string {
	t.Helper()
	writeFile(t, dir, file, text)
	gitIn(t, dir, "add", file)
	gitIn(t, dir, "commit", "-q", "-m", "change "+file)
	return gitIn(t, dir, "rev-parse", "HEAD")
}

// flakeText is a flake.nix whose orrery input names tag, in the form of the owner's flake: the url line inside inputs,
// beside a follows line of the same input.
func flakeText(tag string) string {
	return "{\n  inputs = {\n    nixpkgs.url = \"github:NixOS/nixpkgs/nixos-unstable\";\n" +
		"    orrery.url = \"github:joshsymonds/orrery/" + tag + "\";\n" +
		"    orrery.inputs.nixpkgs.follows = \"nixpkgs\";\n  };\n  outputs = _: { };\n}\n"
}

// lockText is a flake.lock that locks the orrery input of a flake at rev, the commit of tag.
func lockText(tag, rev string) string {
	return fmt.Sprintf(`{
  "nodes": {
    "nixpkgs": {"locked": {"rev": "0000000000000000000000000000000000000000", "type": "github"}},
    "orrery": {
      "inputs": {"nixpkgs": ["nixpkgs"]},
      "locked": {"owner": "joshsymonds", "repo": "orrery", "rev": %q, "type": "github"},
      "original": {"owner": "joshsymonds", "ref": %q, "repo": "orrery", "type": "github"}
    },
    "root": {"inputs": {"nixpkgs": "nixpkgs", "orrery": "orrery"}}
  },
  "root": "root",
  "version": 7
}
`, rev, tag)
}

// world is the scratch machine a deploy runs against: a bare origin of this repository, a clone of it the program runs
// in, and the machine fake. A flake world adds a bare flake origin and the owner's checkout of it.
type world struct {
	t *testing.T
	// origin is the bare origin of this repository.
	origin string
	// repo is this repository, the working directory of the program, with origin as its origin remote.
	repo string
	// base is the first commit of main, on origin.
	base string
	// flakeOrigin is the bare origin of the flake repository, in a flake world.
	flakeOrigin string
	// flake is the owner's checkout of the flake repository, in a flake world.
	flake   string
	machine *fakeMachine
}

// newWorld makes this repository on main with one commit pushed to its origin. The repository commits with the test
// identity, which a pin's commit in its temporary worktree takes from the repository's configuration.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, origin: t.TempDir(), repo: t.TempDir(), machine: newFakeMachine()}
	gitIn(t, w.origin, "init", "-q", "--bare", "-b", "main")
	gitIn(t, w.repo, "init", "-q", "-b", "main")
	gitIn(t, w.repo, "remote", "add", remote, w.origin)
	for _, pair := range [][2]string{
		{"user.name", "Test"}, {"user.email", "test@example.invalid"}, {"commit.gpgsign", "false"},
	} {
		gitIn(t, w.repo, "config", pair[0], pair[1])
	}
	w.base = commitFile(t, w.repo, "README", "base\n")
	gitIn(t, w.repo, "push", "-q", remote, "main")
	return w
}

// commit commits file on the repository's main and returns the commit. It pushes nothing.
func (w *world) commit(file string) string {
	w.t.Helper()
	return commitFile(w.t, w.repo, file, file+"\n")
}

// pushMain pushes the repository's main to origin.
func (w *world) pushMain() {
	w.t.Helper()
	gitIn(w.t, w.repo, "push", "-q", remote, "main")
}

// cloneCommit commits file on main of origin from a fresh clone of it and pushes it, and returns the commit.
func cloneCommit(t *testing.T, origin, file string) string {
	t.Helper()
	clone := t.TempDir()
	gitIn(t, clone, "clone", "-q", origin, ".")
	commit := commitFile(t, clone, file, "other "+file+"\n")
	gitIn(t, clone, "push", "-q", remote, "main")
	return commit
}

// originTag makes the tag name on origin at commit, an annotated one so origin lists its peeled commit.
func (w *world) originTag(name, commit string) {
	w.t.Helper()
	gitIn(w.t, w.origin, "tag", "-a", "-m", name, name, commit)
}

// withFlake gives the world a flake repository: a bare origin, and the owner's checkout of it on main at
// <home>/nix-config, whose flake pins the orrery input to tag at rev.
func (w *world) withFlake(tag, rev string) {
	w.t.Helper()
	w.flakeOrigin = w.t.TempDir()
	gitIn(w.t, w.flakeOrigin, "init", "-q", "--bare", "-b", "main")
	w.flake = filepath.Join(w.t.TempDir(), "nix-config")
	if err := os.Mkdir(w.flake, 0o750); err != nil {
		w.t.Fatalf("make the flake checkout: %v", err)
	}
	gitIn(w.t, w.flake, "init", "-q", "-b", "main")
	for _, pair := range [][2]string{
		{"user.name", "Test"}, {"user.email", "test@example.invalid"}, {"commit.gpgsign", "false"},
	} {
		gitIn(w.t, w.flake, "config", pair[0], pair[1])
	}
	gitIn(w.t, w.flake, "remote", "add", remote, w.flakeOrigin)
	writeFile(w.t, w.flake, flakeNix, flakeText(tag))
	writeFile(w.t, w.flake, flakeLock, lockText(tag, rev))
	gitIn(w.t, w.flake, "add", flakeNix, flakeLock)
	gitIn(w.t, w.flake, "commit", "-q", "-m", "flake")
	gitIn(w.t, w.flake, "push", "-q", "-u", remote, "main")
}

// flakeMain returns the commit the flake origin's main names.
func (w *world) flakeMain() string {
	w.t.Helper()
	return gitIn(w.t, w.flakeOrigin, "rev-parse", "refs/heads/main")
}

// pinArgs returns the command line of a pin in mode for candidate, on the world's flake: origin's main, the tag prefix
// v, the orrery input and flakeURL, with the flake named from the home directory.
func (w *world) pinArgs(mode, candidate string) []string {
	return []string{
		"pin", mode, "-candidate", candidate, "-branch", "main", "-prefix", "v",
		"-flake", "~/" + filepath.Base(w.flake), "-input", "orrery", "-url", flakeURL,
	}
}

// fakeNixUpdate makes the machine's `nix flake update orrery` lock the orrery input at the commit origin's tag peels
// to, the tag the flake.nix in its directory names. before runs first on each call, with the call's number from 1.
func (w *world) fakeNixUpdate(before func(n int)) {
	calls := 0
	w.machine.nix = func(_ context.Context, dir string, argv []string) error {
		if !slices.Equal(argv, []string{"nix", "flake", "update", "orrery"}) {
			return fmt.Errorf("%w: unexpected %q", errFake, argv)
		}
		calls++
		if before != nil {
			before(calls)
		}
		text, err := os.ReadFile(filepath.Join(dir, flakeNix))
		if err != nil {
			return err
		}
		url, err := inputURL(string(text), "orrery")
		if err != nil {
			return err
		}
		tag := url[strings.LastIndex(url, "/")+1:]
		rev, err := gitTry(w.origin, "rev-parse", "refs/tags/"+tag+"^{commit}")
		if err != nil {
			return fmt.Errorf("%w: %s", err, rev)
		}
		return os.WriteFile(filepath.Join(dir, flakeLock), []byte(lockText(tag, rev)), 0o600)
	}
}

// result is what one run of the program gave.
type result struct {
	code   int
	stdout string
	stderr string
}

// program returns the deploy the world's program runs as, with git as its git and output to stdout and stderr.
func (w *world) program(git gitHost, stdout, stderr io.Writer) *deploy {
	return &deploy{
		git:     git,
		machine: w.machine,
		repo:    w.repo,
		home:    filepath.Dir(w.flake),
		tempDir: w.t.TempDir(),
		stdout:  stdout,
		stderr:  stderr,
	}
}

// run runs the program with args, the arguments after its name, in the world's repository, with git on this machine.
func (w *world) run(args ...string) result {
	w.t.Helper()
	return w.runWith(context.Background(), hostexec.NewLocal(), args...)
}

// runWith runs the program as run does, under ctx and with git as the git it runs.
func (w *world) runWith(ctx context.Context, git gitHost, args ...string) result {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	code := w.program(git, &stdout, &stderr).main(ctx, args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// runOnSignals runs the program as run does, under the context that SIGTERM and SIGINT end (mainOnSignals).
func (w *world) runOnSignals(args ...string) result {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	code := w.program(hostexec.NewLocal(), &stdout, &stderr).mainOnSignals(context.Background(), args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// pushRecorder is a git that runs each call on this machine and records the argv of each push it is asked to run.
type pushRecorder struct {
	pushes [][]string
}

// Git runs call on this machine, and records call's argv when it is a push.
func (p *pushRecorder) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if len(call.Args) > 0 && call.Args[0] == "push" {
		p.pushes = append(p.pushes, slices.Clone(call.Args))
	}
	return hostexec.NewLocal().Git(ctx, call)
}

// countingHook writes an executable pre-push hook in the hooks directory of repo that counts its runs in a file, runs
// body, and returns the file. body reads the hook's ref lines on stdin and sets the hook's exit status.
func countingHook(t *testing.T, repo, body string) string {
	t.Helper()
	count := filepath.Join(t.TempDir(), "pushes")
	hook := fmt.Sprintf("#!/bin/sh\nn=$(cat %q 2>/dev/null || echo 0)\nn=$((n + 1))\necho $n > %q\n%s", count, count,
		body)
	path := filepath.Join(repo, ".git", "hooks", "pre-push")
	writeFile(t, repo, filepath.Join(".git", "hooks", "pre-push"), hook)
	makeExecutable(t, path)
	return count
}

// hookRuns returns how many times the hook that counts in file ran.
func hookRuns(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read the hook's count: %v", err)
	}
	return strings.TrimSpace(string(data))
}

// wantCode fails the test unless res exited with code, and shows its output when it did not.
func wantCode(t *testing.T, res result, code int) {
	t.Helper()
	if res.code != code {
		t.Fatalf("exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", res.code, code, res.stdout, res.stderr)
	}
}

// wantOut fails the test unless text holds each of wants.
func wantOut(t *testing.T, name, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s does not hold %q:\n%s", name, want, text)
		}
	}
}

// call is one command the fake machine was asked to run.
type call struct {
	dir  string
	argv []string
}

// fakeUnit is a systemd user unit as the fake machine shows it: its active state and its main process.
type fakeUnit struct {
	state string
	pid   int
}

// fakeMachine is the machine a deploy runs commands on in a test. Every command it is asked to run is recorded.
// systemctl shows the units it holds, the files and links it holds stand in for /proc and the store, and nix and any
// other command run the handlers a test sets. A command with no handler fails.
type fakeMachine struct {
	calls []call
	// units are the systemd user units systemctl shows, by name. A unit it does not hold is inactive.
	units map[string]fakeUnit
	// files are the files ReadFile reads, and links the links Readlink reads, by path.
	files map[string]string
	links map[string]string
	// nix runs `nix ...` in dir under the deploy's context, when a test sets it.
	nix func(ctx context.Context, dir string, argv []string) error
	// update runs a command other than nix and systemctl in dir, such as an update's run argv, when a test sets it.
	update func(dir string, argv []string) error
}

// newFakeMachine returns a machine with no unit, file, link or handler.
func newFakeMachine() *fakeMachine {
	return &fakeMachine{units: map[string]fakeUnit{}, files: map[string]string{}, links: map[string]string{}}
}

// Run records the command and runs it: systemctl show prints a unit's properties, nix runs the nix handler, and any
// other command runs the update handler. A command with no handler fails.
func (m *fakeMachine) Run(ctx context.Context, dir string, argv []string, stdout, _ io.Writer) error {
	m.calls = append(m.calls, call{dir: dir, argv: slices.Clone(argv)})
	switch {
	case argv[0] == "systemctl" && len(argv) > 2 && argv[2] == "show":
		return m.show(argv[len(argv)-1], stdout)
	case argv[0] == "nix" && m.nix != nil:
		return m.nix(ctx, dir, argv)
	case argv[0] != "nix" && argv[0] != "systemctl" && m.update != nil:
		return m.update(dir, argv)
	}
	return fmt.Errorf("the fake machine runs no %q", strings.Join(argv, " "))
}

// show prints the properties of the unit named name, as systemctl show does.
func (m *fakeMachine) show(name string, stdout io.Writer) error {
	u, found := m.units[name]
	if !found {
		u = fakeUnit{state: "inactive"}
	}
	fmt.Fprintf(stdout, "MainPID=%d\nActiveState=%s\n", u.pid, u.state)
	return nil
}

// ReadFile returns the file the machine holds at path.
func (m *fakeMachine) ReadFile(path string) ([]byte, error) {
	text, found := m.files[path]
	if !found {
		return nil, fmt.Errorf("read %s: %w", path, fs.ErrNotExist)
	}
	return []byte(text), nil
}

// Readlink returns the target of the link the machine holds at path.
func (m *fakeMachine) Readlink(path string) (string, error) {
	target, found := m.links[path]
	if !found {
		return "", fmt.Errorf("readlink %s: %w", path, fs.ErrNotExist)
	}
	return target, nil
}

// errFake is the failure a fake handler returns.
var errFake = errors.New("fake failure")

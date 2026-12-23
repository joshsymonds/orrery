package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// helperEnv holds the destination that TestHelperProcess publishes when the test binary re-runs as a controller.
const helperEnv = "ORRERY_PUBLICATION_TEST_TARGET"

const (
	listOne = "#!/bin/sh\necho \"[${1:-null}]\"\n"
	listTwo = "#!/bin/sh\necho \"[$1]\"\n"
)

// project is a private repository with two revisions of an executable, and a private directory to publish it in.
type project struct {
	root, repo, installed string
	one, two              string
}

func newProject(t *testing.T, initArgs ...string) *project {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &project{root: root, repo: filepath.Join(root, "repo"), installed: filepath.Join(root, "installed")}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "home", "config"))
	for _, dir := range []string{p.repo, p.installed, filepath.Join(root, "home")} {
		if err = os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p.git(t, append([]string{"init", "-q", "-b", "main"}, initArgs...)...)
	write(t, filepath.Join(p.repo, "notes"), "Not a program.\n", 0o600)
	if err = os.Symlink("bin/list", filepath.Join(p.repo, "alias")); err != nil {
		t.Fatal(err)
	}
	p.one = p.commit(t, listOne)
	p.two = p.commit(t, listTwo)
	return p
}

func (p *project) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = p.repo
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Example",
		"GIT_AUTHOR_EMAIL=author@example.test", "GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=author@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *project) commit(t *testing.T, list string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(p.repo, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.repo, "bin", "list"), list, 0o700)
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Revise list")
	return p.git(t, "rev-parse", "HEAD")
}

func (p *project) target(revision string) Target {
	return Target{
		Repository: p.repo, Revision: revision, Artifact: "bin/list", Destination: filepath.Join(p.installed, "list"),
	}
}

// loose returns the file that holds the loose object spec names.
func (p *project) loose(t *testing.T, spec string) string {
	t.Helper()
	id := p.git(t, "rev-parse", spec)
	return filepath.Join(p.repo, ".git", "objects", id[:2], id[2:])
}

// interceptStaging puts a git first on PATH that runs script instead of git once a publication has begun to write
// beside the destination. Every other call reaches the real git.
func (p *project) interceptStaging(t *testing.T, script string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(p.root, "wrapped")
	if err = os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
real='%s' installed='%s' root='%s'
if ls "$installed"/.orrery-publication-* >/dev/null 2>&1; then
%s
fi
exec "$real" "$@"
`, git, p.installed, p.root, script), 0o700)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// holdStaging makes a publication stop halfway through writing its content, and returns the wait for that moment. The
// wait fails when ended is closed first.
func (p *project) holdStaging(t *testing.T) (wait func(ended <-chan struct{})) {
	t.Helper()
	pipes := map[string]*os.File{}
	for _, name := range []string{"ready", "hold"} {
		path := filepath.Join(p.root, name)
		if err := unix.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		pipes[name] = file
	}
	p.interceptStaging(t, `printf '#!/bin/sh\necho'
echo ready >"$root/ready"
read -r _ <"$root/hold"
exit 1`)
	t.Cleanup(func() {
		// A git whose controller was killed is released rather than left reading.
		if _, err := pipes["hold"].WriteString("go\n"); err != nil {
			t.Error(err)
		}
	})
	ready := make(chan error, 1)
	go func() {
		_, err := pipes["ready"].Read(make([]byte, len("ready\n")))
		ready <- err
	}()
	return func(ended <-chan struct{}) {
		t.Helper()
		select {
		case err := <-ready:
			if err != nil {
				t.Fatal(err)
			}
		case <-ended:
			t.Fatal("the publication ended without staging any content")
		}
	}
}

func write(t *testing.T, path, content string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// tree describes every name under root: its identity, mode, modification and change times, and a symlink's aim.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	names := map[string]string{}
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var stat unix.Stat_t
		if statErr := unix.Lstat(path, &stat); statErr != nil {
			return statErr
		}
		aim, _ := os.Readlink(path)
		names[path] = fmt.Sprint(stat.Ino, stat.Mode, stat.Size, stat.Mtim, stat.Ctim, aim)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func wantUnchanged(t *testing.T, root string, before map[string]string) {
	t.Helper()
	if after := tree(t, root); !maps.Equal(before, after) {
		t.Errorf("%s changed:\nbefore %v\nafter  %v", root, before, after)
	}
}

func wantReceipt(t *testing.T, got Receipt, err error, want Receipt) {
	t.Helper()
	if err != nil || got != want {
		t.Fatalf("got receipt %+v, error %v; want %+v", got, err, want)
	}
}

// wantInstalled checks that content is at the destination and that nothing else is in its directory.
func wantInstalled(t *testing.T, p *project, content string) {
	t.Helper()
	wantHolds(t, p.installed, content)
}

// wantHolds checks that dir holds the program list with content and nothing else, or nothing at all when content is "".
func wantHolds(t *testing.T, dir, content string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]string{}
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		held[entry.Name()] = string(data)
	}
	want := map[string]string{}
	if content != "" {
		want["list"] = content
	}
	if !maps.Equal(held, want) {
		t.Fatalf("%s holds %q, want %q", dir, held, want)
	}
}

func TestInstallPublishesTheNamedRevision(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			p := newProject(t, "--object-format="+format)
			write(t, filepath.Join(p.repo, "bin", "list"), "#!/bin/sh\necho uncommitted\n", 0o700)
			target := p.target(p.one)

			got, err := target.Inspect(t.Context())
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne)})
			got, err = target.Install(t.Context())
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
			wantInstalled(t, p, listOne)
			info, err := os.Stat(target.Destination)
			if err != nil || info.Mode() != 0o755 {
				t.Fatalf("mode %v, error %v; want 0755 for a new program", info.Mode(), err)
			}
			out, err := exec.CommandContext(t.Context(), target.Destination, "3").CombinedOutput()
			if err != nil || string(out) != "[3]\n" {
				t.Fatalf("installed program printed %q, error %v", out, err)
			}
			got, err = target.Inspect(t.Context())
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true})
		})
	}
}

func TestInstallReplacesTheProgramWhole(t *testing.T) {
	p := newProject(t)
	got, err := p.target(p.one).Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
	running, err := os.Open(filepath.Join(p.installed, "list"))
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	if err = running.Chmod(0o700); err != nil {
		t.Fatal(err)
	}

	got, err = p.target(p.two).Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo)})
	got, err = p.target(p.two).Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: true})
	wantInstalled(t, p, listTwo)
	held := make([]byte, len(listOne))
	if _, err = running.ReadAt(held, 0); err != nil || string(held) != listOne {
		t.Fatalf("a reader of the replaced program sees %q, error %v", held, err)
	}
	info, err := os.Stat(filepath.Join(p.installed, "list"))
	if err != nil || info.Mode() != 0o700 {
		t.Fatalf("mode %v, error %v; want the owner's 0700 kept", info.Mode(), err)
	}
}

func TestInstallDoesNotRepeatAConfirmedEffect(t *testing.T) {
	p := newProject(t)
	target := p.target(p.one)
	want := Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true}
	got, err := target.Install(t.Context())
	wantReceipt(t, got, err, want)
	before := tree(t, p.installed)
	want.Changed = false
	for range 2 {
		got, err = target.Install(t.Context())
		wantReceipt(t, got, err, want)
	}
	wantUnchanged(t, p.installed, before)
}

func TestMatchingContentThatCannotRunIsNotConfirmed(t *testing.T) {
	p := newProject(t)
	target := p.target(p.one)
	write(t, target.Destination, listOne, 0o600)
	got, err := target.Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne)})
	got, err = target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
	info, err := os.Stat(target.Destination)
	if err != nil || info.Mode() != 0o700 {
		t.Fatalf("mode %v, error %v; want the private file made runnable by its owner", info.Mode(), err)
	}
}

func TestSameSizeDifferentContentIsNotConfirmed(t *testing.T) {
	p := newProject(t)
	target := p.target(p.one)
	write(t, target.Destination, strings.Replace(listOne, "null", "none", 1), 0o700)
	before := tree(t, p.installed)
	got, err := target.Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne)})
	wantUnchanged(t, p.installed, before)
}

// TestHelperProcess is not a test. The restart tests re-run the test binary with helperEnv set, as a controller that
// installs that target and is killed before it can report the receipt.
func TestHelperProcess(t *testing.T) {
	fields := strings.Split(os.Getenv(helperEnv), "\n")
	if len(fields) != 4 {
		return
	}
	target := Target{Repository: fields[0], Revision: fields[1], Artifact: fields[2], Destination: fields[3]}
	if _, err := target.Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {}
}

// controller starts another process that installs target. The channel closes once the process has ended.
func controller(t *testing.T, target Target) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), helperEnv+"="+
		strings.Join([]string{target.Repository, target.Revision, target.Artifact, target.Destination}, "\n"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	return cmd, ended
}

func wantKilled(t *testing.T, cmd *exec.Cmd, ended <-chan struct{}) {
	t.Helper()
	<-ended
	if state, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || state.Signal() != syscall.SIGKILL {
		t.Fatalf("the controller ended with %v, want SIGKILL", cmd.ProcessState)
	}
}

func TestRestartAfterALostReplyConfirmsWithoutRepeating(t *testing.T) {
	p := newProject(t)
	target := p.target(p.one)
	cmd, ended := controller(t, target)
	wantKilled(t, cmd, ended)

	before := tree(t, p.installed)
	got, err := target.Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true})
	got, err = target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true})
	wantUnchanged(t, p.installed, before)
}

func TestRestartAfterACrashBeforeTheEffectInstallsOnce(t *testing.T) {
	p := newProject(t)
	target := p.target(p.two)
	write(t, target.Destination, listOne, 0o700)
	path := os.Getenv("PATH")
	wait := p.holdStaging(t)
	cmd, ended := controller(t, target)
	wait(ended)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	wantKilled(t, cmd, ended)
	t.Setenv("PATH", path)

	if got, err := os.ReadFile(target.Destination); err != nil || string(got) != listOne {
		t.Fatalf("after the crash the destination holds %q, error %v", got, err)
	}
	got, err := target.Inspect(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo)})
	got, err = target.Install(t.Context())
	wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: true})
	wantInstalled(t, p, listTwo)
}

func TestCancelBeforeTheEffectLeavesTheDestination(t *testing.T) {
	p := newProject(t)
	target := p.target(p.two)
	write(t, target.Destination, listOne, 0o700)
	wait := p.holdStaging(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	var got Receipt
	var err error
	go func() {
		defer close(ended)
		got, err = target.Install(ctx)
	}()
	wait(ended)
	cancel()
	<-ended
	want := Receipt{Digest: digestOf(listTwo)}
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) || got != want {
		t.Fatalf("got receipt %+v, error %v; want a certain cancellation", got, err)
	}
	wantInstalled(t, p, listOne)
}

// lateCancel is a context that is found canceled once ended reports true. It never interrupts a running git.
type lateCancel struct {
	context.Context
	ended func() bool
}

func (c lateCancel) Err() error {
	if c.ended() {
		return context.Canceled
	}
	return nil
}

func TestCancelAfterTheContentIsWrittenLeavesTheDestination(t *testing.T) {
	p := newProject(t)
	target := p.target(p.two)
	write(t, target.Destination, listOne, 0o700)
	got, err := target.Install(lateCancel{Context: t.Context(), ended: func() bool {
		info, statErr := os.Stat(filepath.Join(p.installed, stagingName("list")))
		return statErr == nil && info.Size() == int64(len(listTwo))
	}})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) ||
		got != (Receipt{Digest: digestOf(listTwo)}) {
		t.Fatalf("got receipt %+v, error %v; want a certain cancellation", got, err)
	}
	wantInstalled(t, p, listOne)
}

func TestInstallRefusesADestinationThatMovedUnderIt(t *testing.T) {
	for name, tc := range map[string]struct{ script, before, after string }{
		"created":  {`echo mine >"$installed/list"`, "", "mine\n"},
		"edited":   {`echo mine >"$installed/list"`, listOne, "mine\n"},
		"replaced": {`echo mine >"$root/new" && mv "$root/new" "$installed/list"`, listOne, "mine\n"},
		"removed":  {`rm "$installed/list"`, listOne, ""},
		"directory renamed": {
			`mv "$installed" "$root/moved" && mkdir "$installed" && echo mine >"$installed/list"`, listOne, "mine\n",
		},
		"empty directory renamed": {`mv "$installed" "$root/moved" && mkdir "$installed"`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.target(p.two)
			if tc.before != "" {
				write(t, target.Destination, tc.before, 0o700)
			}
			p.interceptStaging(t, tc.script)
			got, err := target.Install(t.Context())
			if err == nil || errors.Is(err, ErrUncertain) || got != (Receipt{Digest: digestOf(listTwo)}) {
				t.Fatalf("got receipt %+v, error %v; want a refusal that changed nothing", got, err)
			}
			wantHolds(t, p.installed, tc.after)
			if moved := filepath.Join(p.root, "moved"); strings.Contains(name, "directory") {
				wantHolds(t, moved, tc.before)
			}
		})
	}
}

func TestInstallRefusesWhileAnotherIsUnderWay(t *testing.T) {
	p := newProject(t)
	path := os.Getenv("PATH")
	wait := p.holdStaging(t)
	cmd, ended := controller(t, p.target(p.one))
	wait(ended)
	t.Setenv("PATH", path)

	before := tree(t, p.installed)
	got, err := p.target(p.two).Install(t.Context())
	if err == nil || errors.Is(err, ErrUncertain) || got != (Receipt{Digest: digestOf(listTwo)}) {
		t.Fatalf("got receipt %+v, error %v; want a refusal", got, err)
	}
	wantUnchanged(t, p.installed, before)

	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	wantKilled(t, cmd, ended)
	for _, changed := range []bool{true, false} {
		got, err = p.target(p.two).Install(t.Context())
		wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: changed})
	}
	wantInstalled(t, p, listTwo)
}

func TestRefusesWhatWasNotAuthorized(t *testing.T) {
	link := func(t *testing.T, aim, path string) {
		t.Helper()
		if err := os.Symlink(aim, path); err != nil {
			t.Fatal(err)
		}
	}
	for name, change := range map[string]func(t *testing.T, p *project, target *Target){
		"destination is a symlink": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			write(t, filepath.Join(p.root, "victim"), "keep\n", 0o700)
			link(t, filepath.Join(p.root, "victim"), target.Destination)
		},
		"destination is a symlink to the same content": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			write(t, filepath.Join(p.root, "victim"), listOne, 0o700)
			link(t, filepath.Join(p.root, "victim"), target.Destination)
		},
		"destination dangles": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			link(t, filepath.Join(p.root, "absent"), target.Destination)
		},
		"directory is a symlink": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			link(t, p.installed, filepath.Join(p.root, "link"))
			target.Destination = filepath.Join(p.root, "link", "list")
		},
		"ancestor is a symlink": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			link(t, p.root, filepath.Join(p.root, "link"))
			target.Destination = filepath.Join(p.root, "link", "installed", "list")
		},
		"destination is a directory": func(t *testing.T, _ *project, target *Target) {
			t.Helper()
			if err := os.Mkdir(target.Destination, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"destination is a pipe": func(t *testing.T, _ *project, target *Target) {
			t.Helper()
			if err := unix.Mkfifo(target.Destination, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"directory is missing": func(_ *testing.T, p *project, target *Target) {
			target.Destination = filepath.Join(p.root, "missing", "list")
		},
		"directory belongs to another user": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			if os.Geteuid() != 0 {
				target.Destination = "/orrery-publication-test"
				return
			}
			if err := os.Chown(p.installed, 1, 1); err != nil {
				t.Fatal(err)
			}
		},
		"directory is open to every user": func(t *testing.T, p *project, _ *Target) {
			t.Helper()
			if err := os.Chmod(p.installed, 0o777); err != nil {
				t.Fatal(err)
			}
		},
		"destination is relative":     func(_ *testing.T, _ *project, target *Target) { target.Destination = "list" },
		"destination climbs":          func(_ *testing.T, p *project, target *Target) { target.Destination = p.installed + "/../list" },
		"destination ends in a slash": func(_ *testing.T, _ *project, target *Target) { target.Destination += "/" },
		"destination holds a NUL":     func(_ *testing.T, _ *project, target *Target) { target.Destination += "\x00x" },
		"repository is relative":      func(_ *testing.T, _ *project, target *Target) { target.Repository = "." },
		"repository is inside another": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			target.Repository = filepath.Join(p.repo, "bin")
		},
		"revision is a branch":      func(_ *testing.T, _ *project, target *Target) { target.Revision = "main" },
		"revision is abbreviated":   func(_ *testing.T, _ *project, target *Target) { target.Revision = target.Revision[:12] },
		"revision is an expression": func(_ *testing.T, _ *project, target *Target) { target.Revision += "^{commit}" },
		"revision is absent": func(_ *testing.T, _ *project, target *Target) {
			target.Revision = strings.Repeat("1", len(target.Revision))
		},
		"revision is a tree": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			target.Revision = p.git(t, "rev-parse", target.Revision+"^{tree}")
		},
		"revision is a tag": func(t *testing.T, p *project, target *Target) {
			t.Helper()
			p.git(t, "tag", "-am", "Release", "v1", target.Revision)
			target.Revision = p.git(t, "rev-parse", "v1")
		},
		"artifact is absolute":     func(_ *testing.T, p *project, target *Target) { target.Artifact = p.repo + "/bin/list" },
		"artifact climbs":          func(_ *testing.T, _ *project, target *Target) { target.Artifact = "bin/../bin/list" },
		"artifact is empty":        func(_ *testing.T, _ *project, target *Target) { target.Artifact = "" },
		"artifact is absent":       func(_ *testing.T, _ *project, target *Target) { target.Artifact = "bin/absent" },
		"artifact is a pattern":    func(_ *testing.T, _ *project, target *Target) { target.Artifact = "bin/*" },
		"artifact is a pathspec":   func(_ *testing.T, _ *project, target *Target) { target.Artifact = ":(literal)bin/list" },
		"artifact is a directory":  func(_ *testing.T, _ *project, target *Target) { target.Artifact = "bin" },
		"artifact is a symlink":    func(_ *testing.T, _ *project, target *Target) { target.Artifact = "alias" },
		"artifact is not runnable": func(_ *testing.T, _ *project, target *Target) { target.Artifact = "notes" },
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.target(p.one)
			change(t, p, &target)
			before := tree(t, p.root)
			for call, publish := range map[string]func(context.Context) (Receipt, error){
				"Inspect": target.Inspect, "Install": target.Install,
			} {
				got, err := publish(t.Context())
				if err == nil || errors.Is(err, ErrUncertain) || got.Confirmed || got.Changed {
					t.Errorf("%s got receipt %+v, error %v; want a certain refusal", call, got, err)
				}
			}
			wantUnchanged(t, p.root, before)
		})
	}
}

func TestOnlyTheNamedObjectsArePublished(t *testing.T) {
	t.Run("replacement refs", func(t *testing.T) {
		p := newProject(t)
		p.git(t, "replace", p.one+":bin/list", p.two+":bin/list")
		p.git(t, "replace", p.one, p.two)
		got, err := p.target(p.one).Install(t.Context())
		wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
		wantInstalled(t, p, listOne)
	})
	t.Run("caller's git environment", func(t *testing.T) {
		p := newProject(t)
		t.Setenv("GIT_DIR", filepath.Join(p.root, "elsewhere"))
		t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(p.root, "elsewhere"))
		got, err := p.target(p.one).Install(t.Context())
		wantReceipt(t, got, err, Receipt{Digest: digestOf(listOne), Confirmed: true, Changed: true})
	})
	t.Run("name that git could read as a pattern", func(t *testing.T) {
		p := newProject(t)
		target := p.target("")
		target.Artifact = ":(exclude)list"
		write(t, filepath.Join(p.repo, target.Artifact), listTwo, 0o700)
		target.Revision = p.commit(t, listOne)
		got, err := target.Install(t.Context())
		wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: true})
		wantInstalled(t, p, listTwo)
	})
	t.Run("corrupt blob", func(t *testing.T) {
		p := newProject(t)
		other, err := os.ReadFile(p.loose(t, p.two+":bin/list"))
		if err != nil {
			t.Fatal(err)
		}
		corrupt := p.loose(t, p.one+":bin/list")
		if err = os.Remove(corrupt); err != nil {
			t.Fatal(err)
		}
		write(t, corrupt, string(other), 0o400)
		got, err := p.target(p.one).Install(t.Context())
		if err == nil || got != (Receipt{}) {
			t.Fatalf("got receipt %+v, error %v; want the corrupt object refused", got, err)
		}
		if entries, readErr := os.ReadDir(p.installed); readErr != nil || len(entries) != 0 {
			t.Fatalf("installed %v, error %v", entries, readErr)
		}
	})
	t.Run("absent blob of a partial clone", func(t *testing.T) {
		p := newProject(t)
		if err := os.Remove(p.loose(t, p.one+":bin/list")); err != nil {
			t.Fatal(err)
		}
		fetched := filepath.Join(p.root, "fetched")
		for key, value := range map[string]string{
			"core.repositoryFormatVersion": "1", "extensions.partialClone": "origin", "protocol.ext.allow": "always",
			"remote.origin.promisor": "true", "remote.origin.url": "ext::touch " + fetched,
		} {
			p.git(t, "config", key, value)
		}
		if got, err := p.target(p.one).Install(t.Context()); err == nil || got != (Receipt{}) {
			t.Fatalf("got receipt %+v, error %v; want the absent object refused", got, err)
		}
		if _, err := os.Lstat(fetched); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("publishing ran the repository's remote: %v", err)
		}
	})
}

// TestTheReplacementsReply covers what a caller learns when the replacing system call and its reply disagree. The files
// are real; the call is the only thing the test stands in for.
func TestTheReplacementsReply(t *testing.T) {
	lost := errors.New("reply lost")
	t.Run("made but reported failed", func(t *testing.T) {
		p := newProject(t)
		target := p.target(p.two)
		write(t, target.Destination, listOne, 0o700)
		got, err := target.install(t.Context(), func(fromDir int, from string, toDir int, to string) error {
			return errors.Join(unix.Renameat(fromDir, from, toDir, to), lost)
		})
		wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true, Changed: true})
		wantInstalled(t, p, listTwo)
	})
	t.Run("not made", func(t *testing.T) {
		p := newProject(t)
		target := p.target(p.two)
		write(t, target.Destination, listOne, 0o700)
		got, err := target.install(t.Context(), func(int, string, int, string) error { return lost })
		if !errors.Is(err, lost) || errors.Is(err, ErrUncertain) || got != (Receipt{Digest: digestOf(listTwo)}) {
			t.Fatalf("got receipt %+v, error %v; want a certain failure", got, err)
		}
		wantInstalled(t, p, listOne)
	})
	for name, reply := range map[string]error{"made then hidden": nil, "made, hidden and reported failed": lost} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			target := p.target(p.two)
			hidden := filepath.Join(p.root, "hidden")
			got, err := target.install(t.Context(), func(fromDir int, from string, toDir int, to string) error {
				renameErr := errors.Join(unix.Renameat(fromDir, from, toDir, to), os.Rename(p.installed, hidden))
				if renameErr != nil {
					t.Error(renameErr)
				}
				return reply
			})
			if !errors.Is(err, ErrUncertain) || got != (Receipt{Digest: digestOf(listTwo), Changed: reply == nil}) {
				t.Fatalf("got receipt %+v, error %v; want the uncertainty kept", got, err)
			}
			if err = os.Rename(hidden, p.installed); err != nil {
				t.Fatal(err)
			}
			before := tree(t, p.installed)
			got, err = target.Install(t.Context())
			wantReceipt(t, got, err, Receipt{Digest: digestOf(listTwo), Confirmed: true})
			wantUnchanged(t, p.installed, before)
		})
	}
	t.Run("made then replaced by another", func(t *testing.T) {
		p := newProject(t)
		target := p.target(p.two)
		got, err := target.install(t.Context(), func(fromDir int, from string, toDir int, to string) error {
			renameErr := unix.Renameat(fromDir, from, toDir, to)
			write(t, filepath.Join(p.root, "new"), "mine\n", 0o700)
			return errors.Join(renameErr, os.Rename(filepath.Join(p.root, "new"), target.Destination))
		})
		if !errors.Is(err, ErrUncertain) || got != (Receipt{Digest: digestOf(listTwo), Changed: true}) {
			t.Fatalf("got receipt %+v, error %v; want the uncertainty kept", got, err)
		}
		wantInstalled(t, p, "mine\n")
	})
}

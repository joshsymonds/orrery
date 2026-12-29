package portable_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/portable"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: dir, Args: args})
	must(t, err)
	return strings.TrimSuffix(string(out), "\n")
}

func write(t *testing.T, dir, name, value string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(dir, name), []byte(value), 0600))
}

func repo(t *testing.T, dir string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	must(t, os.MkdirAll(dir, 0700))
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.name", "Fixture")
	git(t, dir, "config", "user.email", "fixture@example.test")
	write(t, dir, "file", "base")
	git(t, dir, "add", "file")
	git(t, dir, "commit", "-qm", "base")
	return git(t, dir, "rev-parse", "HEAD")
}

func TestFleetTransfer(t *testing.T) {
	ctx := t.Context()
	f := fleettest.Start(t, "a", "b")
	src := portable.Location{Host: f.Hosts["a"], Dir: filepath.Join(f.Roots["a"], "source ' repo")}
	dst := portable.Location{Host: f.Hosts["b"], Dir: filepath.Join(f.Roots["b"], "new", "repo")}
	base := repo(t, src.Dir)
	git(t, src.Dir, "tag", "-am", "Release notes", "v1")
	data := make([]byte, 5<<20)
	_, err := rand.Read(data)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(src.Dir, "big"), data, 0600))
	git(t, src.Dir, "add", "big")
	git(t, src.Dir, "commit", "-qm", "binary")
	head := git(t, src.Dir, "rev-parse", "HEAD")
	git(t, src.Dir, "tag", "baseline", head)
	write(t, src.Dir, "file", "index")
	git(t, src.Dir, "add", "file")
	write(t, src.Dir, "file", "work")
	write(t, src.Dir, ".gitignore", "secret\n")
	write(t, src.Dir, "secret", "ignored")
	for i := range 100 {
		write(t, src.Dir, fmt.Sprintf("untracked\n%d", i), "new")
	}
	must(t, os.Symlink("file", filepath.Join(src.Dir, "link")))
	must(t, os.Remove(filepath.Join(src.Dir, "big")))
	before := git(t, src.Dir, "status", "--porcelain", "-z")
	start := time.Now()
	must(t, portable.Copy(ctx, src, dst, ""))
	if got := git(
		t,
		dst.Dir,
		"show-ref",
		"--tags",
		"--dereference",
	); got != git(
		t,
		src.Dir,
		"show-ref",
		"--tags",
		"--dereference",
	) {
		t.Fatalf("release tags or annotated objects changed: %s", got)
	}
	trips := f.RoundTrips(t, "a") + f.RoundTrips(t, "b")
	t.Logf("cold 5 MiB + 100 untracked: %d host calls in %v", trips, time.Since(start))
	if trips >= 100 {
		t.Fatalf("expected batched transfer, got %d calls", trips)
	}
	for _, dir := range []string{src.Dir, dst.Dir} {
		if git(t, dir, "status", "--porcelain", "-z") != before || git(t, dir, "show", ":file") != "index" ||
			git(t, dir, "rev-parse", "HEAD^") != base {
			t.Fatal("workspace mismatch", dir)
		}
	}
	if _, err := os.Stat(filepath.Join(dst.Dir, "secret")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("ignored file transferred")
	}
	if !bytes.Equal([]byte(git(t, dst.Dir, "show", "HEAD:big")), bytes.TrimSuffix(data, []byte("\n"))) {
		t.Fatal("binary changed")
	}
	outside := portable.Location{Host: dst.Host, Dir: filepath.Join(f.Roots["a"], "denied")}
	if portable.Copy(ctx, src, outside, head) == nil {
		t.Fatal("b wrote into a's root")
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	partial := portable.Location{Host: &meter{Host: dst.Host, cancel: cancel}, Dir: dst.Dir + "-retry"}
	if !errors.Is(portable.Copy(interrupted, src, partial, head), context.Canceled) {
		t.Fatal("expected fleet interruption")
	}
	if _, statErr := os.Stat(partial.Dir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatal("published interrupted workspace")
	}
	f.StopAgent(t, "b")
	f.RestartAgent(t, "b")
	partial.Host = dst.Host
	must(t, portable.Copy(ctx, src, partial, head))
	if git(t, partial.Dir, "status", "--porcelain") != "" {
		t.Fatal("explicit revision included dirty edits")
	}
	must(t, portable.Copy(ctx, src, dst, ""))
	git(t, dst.Dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qm", "remote")
	tip := git(t, dst.Dir, "rev-parse", "HEAD")
	git(t, dst.Dir, "tag", "worker-only")
	must(t, portable.Retain(ctx, dst, src, tip))
	if git(t, src.Dir, "tag", "-l", "worker-only") != "" {
		t.Fatal("retaining a commit imported a worker tag")
	}
	ref := "refs/orrery/retained/" + tip
	git(t, src.Dir, "update-ref", "-d", ref)
	must(t, portable.Retain(ctx, dst, src, tip))
	if git(t, src.Dir, "rev-parse", ref) != tip || git(t, src.Dir, "rev-parse", "HEAD") != head ||
		git(t, src.Dir, "status", "--porcelain", "-z") != before {
		t.Fatal("retention changed source checkout or lost ref")
	}
	if portable.Copy(ctx, src, dst, "") == nil {
		t.Fatal("replaced advanced checkout")
	}
	if portable.Retain(ctx, dst, src, strings.Repeat("1", 40)) == nil {
		t.Fatal("accepted missing commit")
	}
}

func TestReleaseTagsOnSeededCopy(t *testing.T) {
	src := portable.Location{Host: hostexec.NewLocal(), Dir: t.TempDir()}
	dst := portable.Location{Host: src.Host, Dir: filepath.Join(t.TempDir(), "copy")}
	base := repo(t, src.Dir)
	git(t, src.Dir, "tag", "-am", "Release notes", "v1")
	git(t, src.Dir, "tag", "stable")
	git(t, src.Dir, "commit", "--allow-empty", "-qm", "later")
	git(t, src.Dir, "tag", "v2")
	git(t, src.Dir, "pack-refs", "--all")
	must(t, portable.Copy(t.Context(), src, dst, base))
	if got := git(t, dst.Dir, "tag", "--merged", "HEAD", "--sort=refname"); got != "stable\nv1" {
		t.Fatalf("release tags at base = %q", got)
	}
	if git(t, dst.Dir, "tag", "-l", "v2") != "" ||
		git(t, dst.Dir, "rev-parse", "refs/tags/v1") != git(t, src.Dir, "rev-parse", "refs/tags/v1") {
		t.Fatal("copy imported a future release or rewrote an annotated tag")
	}
	must(t, portable.Copy(t.Context(), src, dst, base))
	git(t, dst.Dir, "tag", "-d", "stable")
	if portable.Copy(t.Context(), src, dst, base) == nil {
		t.Fatal("accepted incomplete tags on retry")
	}

	// A Delivery handoff can explicitly repair a verified copy. A conflict
	// must leave even the nonconflicting part of the transaction unapplied.
	original := git(t, dst.Dir, "rev-parse", "refs/tags/v1")
	git(t, dst.Dir, "tag", "local")
	git(t, dst.Dir, "branch", "keep")
	git(t, dst.Dir, "tag", "-f", "v1", base)
	if portable.RefreshTags(t.Context(), src, dst, base) == nil || git(t, dst.Dir, "tag", "-l", "stable") != "" {
		t.Fatal("partially refreshed conflicting tags")
	}
	git(t, dst.Dir, "update-ref", "refs/tags/v1", original, base)
	must(t, portable.RefreshTags(t.Context(), src, dst, base))
	want := strings.Join([]string{base, original, base, base}, "\n")
	if got := git(t, dst.Dir, "rev-parse", "stable", "v1", "local", "keep"); got != want {
		t.Fatalf("refreshed refs = %q", got)
	}
}

func TestCopyTrackedStageFailure(t *testing.T) {
	src := portable.Location{Host: hostexec.NewLocal(), Dir: t.TempDir()}
	base := repo(t, src.Dir)
	worker := func(t *testing.T, command, script string) portable.Location {
		t.Helper()
		bin := t.TempDir()
		must(t, os.WriteFile(filepath.Join(bin, command), []byte("#!/bin/sh -e\n"+script), 0700))
		h := hostexec.NewLocal()
		path := os.Getenv("PATH")
		h.Environ = append(os.Environ(), "PATH="+bin+":"+path, "REAL_PATH="+path)
		return portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "review")}
	}
	afterFailure := func(t *testing.T, dst portable.Location, want string) []os.DirEntry {
		t.Helper()
		err := portable.CopyTracked(t.Context(), src, dst, base, func(id string) error {
			t.Fatalf("recorded identity after failed setup: %q", id)
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
		entries, err := os.ReadDir(filepath.Dir(dst.Dir))
		must(t, err)
		return entries
	}

	t.Run("identity read", func(t *testing.T) {
		dst := worker(t, "stat", `
test -f "$4/HEAD"
echo "identity read failed" >&2
exit 1
`)
		for attempt := range 2 {
			entries := afterFailure(t, dst, "identity read failed")
			if len(entries) != 0 {
				t.Errorf("attempt %d left %v", attempt+1, entries)
			}
		}
	})

	t.Run("stage already exists", func(t *testing.T) {
		dst := worker(t, "mkdir", `
PATH=$REAL_PATH
mkdir "$@"
echo "stage collision" >&2
exec mkdir "$@"
`)
		entries := afterFailure(t, dst, "stage collision")
		if len(entries) != 1 || !entries[0].IsDir() || !strings.HasPrefix(entries[0].Name(), ".orrery-") {
			t.Fatalf("expected existing stage to survive, got %v", entries)
		}
	})
}

func TestRevisionAndRefusals(t *testing.T) {
	ctx := t.Context()
	h := hostexec.NewLocal()
	src := portable.Location{Host: h, Dir: t.TempDir()}
	dst := portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "checkout")}
	base := repo(t, src.Dir)
	write(t, src.Dir, "file", "next")
	git(t, src.Dir, "commit", "-qam", "next")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(portable.Copy(canceled, src, dst, base), context.Canceled) {
		t.Fatal("lost cancellation")
	}
	must(t, portable.Copy(ctx, src, dst, base))
	if git(t, dst.Dir, "rev-parse", "HEAD") != base || git(t, dst.Dir, "status", "--porcelain") != "" {
		t.Fatal("wrong revision")
	}
	must(t, portable.Copy(ctx, src, dst, base))
	if portable.Copy(ctx, dst, src, base) == nil {
		t.Fatal("accepted independent repo")
	}
	git(t, src.Dir, "update-index", "--skip-worktree", "file")
	dst.Dir += "2"
	if portable.Copy(ctx, src, dst, "") == nil {
		t.Fatal("lost skip-worktree")
	}
}

// meter measures bytes in the data path, and can interrupt a transfer at
// the first block without timing assumptions.
type meter struct {
	hostexec.Host
	sent   int
	cancel context.CancelFunc
}

func (m *meter) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	m.sent += len(call.Stdin)
	if m.cancel != nil && len(call.Stdin) > 0 {
		m.cancel()
	}
	return m.Host.Git(ctx, call)
}

func TestIncrementalAndRecovery(t *testing.T) {
	ctx := t.Context()
	h := hostexec.NewLocal()
	src := portable.Location{Host: h, Dir: t.TempDir()}
	measured := &meter{Host: h}
	dst := portable.Location{Host: measured, Dir: filepath.Join(t.TempDir(), "copy")}
	repo(t, src.Dir)
	data := make([]byte, 2<<20)
	_, err := rand.Read(data)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(src.Dir, "payload"), data, 0600))
	git(t, src.Dir, "add", "payload")
	git(t, src.Dir, "commit", "-qm", "payload")
	write(t, src.Dir, "file", "tiny delta")
	start := time.Now()
	must(t, portable.Copy(ctx, src, dst, ""))
	t.Logf("2 MiB local seed + dirty file: %d bytes over Host.Git in %v", measured.sent, time.Since(start))
	if measured.sent >= len(data) {
		t.Fatal("resent local history")
	}
	write(t, dst.Dir, "file", "other")
	if portable.Copy(ctx, src, dst, "") == nil {
		t.Fatal("accepted different dirty contents")
	}
	must(t, os.Rename(src.Dir, src.Dir+"-offline"))
	t.Cleanup(func() { must(t, os.Rename(src.Dir+"-offline", src.Dir)) })
	git(t, dst.Dir, "fsck", "--full")
	git(t, dst.Dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "commit", "-qam", "tip")
	tip := git(t, dst.Dir, "rev-parse", "HEAD")
	target := portable.Location{Host: measured, Dir: t.TempDir()}
	repo(t, target.Dir)
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	measured.cancel = cancel
	if !errors.Is(portable.Retain(interrupted, dst, target, tip), context.Canceled) {
		t.Fatal("expected interruption")
	}
	if git(t, target.Dir, "for-each-ref", "refs/orrery") != "" {
		t.Fatal("premature retained ref")
	}
	measured.cancel = nil
	must(t, portable.Retain(ctx, dst, target, tip))
	git(t, target.Dir, "fsck", "--full")
}

func TestMissingBlobAndUnsupportedFilter(t *testing.T) {
	ctx := t.Context()
	h := hostexec.NewLocal()
	src := portable.Location{Host: h, Dir: t.TempDir()}
	dst := portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "clone")}
	head := repo(t, src.Dir)
	git(t, src.Dir, "clone", "-q", "--no-hardlinks", src.Dir, dst.Dir)
	if portable.Copy(ctx, src, dst, head) == nil {
		t.Fatal("adopted independent clone")
	}
	blob := git(t, dst.Dir, "rev-parse", "HEAD:file")
	must(t, os.Remove(filepath.Join(dst.Dir, ".git", "objects", blob[:2], blob[2:])))
	must(t, portable.Retain(ctx, src, dst, head))
	git(t, dst.Dir, "fsck", "--full")
	dst.Dir += "-new"
	write(t, src.Dir, ".gitattributes", "file filter=external\n")
	if portable.Copy(ctx, src, dst, "") == nil {
		t.Fatal("accepted external filter")
	}
}

func TestLinkedWorkspace(t *testing.T) {
	ctx := t.Context()
	h := hostexec.NewLocal()
	main := t.TempDir()
	base := repo(t, main)
	src := portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "linked")}
	dst := portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "copy")}
	git(t, main, "worktree", "add", "-q", "--detach", src.Dir, base)
	git(t, src.Dir, "rm", "-q", "file")
	write(t, src.Dir, "file", "untracked replacement")
	write(t, src.Dir, "added", "staged")
	git(t, src.Dir, "add", "added")
	must(t, os.Remove(filepath.Join(src.Dir, "added")))
	write(t, src.Dir, "script", "executable")
	must(t, os.Chmod(filepath.Join(src.Dir, "script"), 0700))
	must(t, portable.Copy(ctx, src, dst, ""))
	if git(t, dst.Dir, "status", "--porcelain") != git(t, src.Dir, "status", "--porcelain") {
		t.Fatal("lost staging")
	}
	mode, err := os.Stat(filepath.Join(dst.Dir, "script"))
	must(t, err)
	if mode.Mode()&0100 == 0 {
		t.Fatal("lost executable mode")
	}
	if git(t, main, "status", "--porcelain") != "" {
		t.Fatal("changed main repository")
	}
}

func TestUnsupportedState(t *testing.T) {
	for _, state := range []string{"intent", "gitlink", "crlf", "assume"} {
		t.Run(state, func(t *testing.T) {
			h := hostexec.NewLocal()
			src := portable.Location{Host: h, Dir: t.TempDir()}
			dst := portable.Location{Host: h, Dir: filepath.Join(t.TempDir(), "copy")}
			head := repo(t, src.Dir)
			switch state {
			case "intent":
				write(t, src.Dir, "new", "pending")
				git(t, src.Dir, "add", "-N", "new")
			case "gitlink":
				git(t, src.Dir, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
			case "crlf":
				write(t, src.Dir, ".gitattributes", "file text eol=lf\n")
				write(t, src.Dir, "file", "dirty\r\n")
			case "assume":
				git(t, src.Dir, "update-index", "--assume-unchanged", "file")
			}
			if portable.Copy(t.Context(), src, dst, "") == nil {
				t.Fatal("silently changed", state)
			}
			if _, err := os.Lstat(dst.Dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("published partial workspace")
			}
		})
	}
}

// A copied index can have a later timestamp than a same-size working edit.
// Model a coarse filesystem where both writes have the same visible stat.
func TestSameStatTransfer(t *testing.T) {
	dir := t.TempDir()
	h := hostexec.NewLocal()
	src := portable.Location{Host: h, Dir: filepath.Join(dir, "source")}
	dst := portable.Location{Host: h, Dir: filepath.Join(dir, "target")}
	repo(t, src.Dir)
	git(t, src.Dir, "config", "core.trustctime", "false")
	git(t, src.Dir, "config", "core.checkStat", "minimal")
	file := filepath.Join(src.Dir, "file")
	stamp := time.Now().Add(-time.Hour)
	write(t, src.Dir, "file", "stage")
	must(t, os.Chtimes(file, stamp, stamp))
	git(t, src.Dir, "add", "file")
	write(t, src.Dir, "file", "dirty")
	must(t, os.Chtimes(file, stamp, stamp))
	must(t, portable.Copy(t.Context(), src, dst, ""))
	data, err := os.ReadFile(filepath.Join(dst.Dir, "file"))
	must(t, err)
	if string(data) != "dirty" || git(t, dst.Dir, "show", ":file") != "stage" {
		t.Fatalf("snapshot lost working edit: %q", data)
	}
}

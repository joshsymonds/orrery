package transport_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
)

type fixture struct {
	t    *testing.T
	repo string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t, t.TempDir()}
	f.git("init", "-q", "-b", "main")
	f.git("config", "commit.gpgsign", "false")
	f.git("config", "user.email", "test@example.test")
	f.git("config", "user.name", "Fixture")
	f.write("removed-later", "synthetic-history-value\n")
	f.write(".gitignore", "ignored\n.env*\nout/\n")
	f.commit("First")
	f.git("rm", "-q", "removed-later")
	f.write("greeting", "committed\n")
	f.write("deleted", "still here\n")
	f.commit("Second")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, err := exec.CommandContext(f.t.Context(), "git", append([]string{"-C", f.repo}, args...)...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(name, data string) {
	f.t.Helper()
	path := filepath.Join(f.repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) commit(message string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

func (f *fixture) head() string {
	f.t.Helper()
	return f.git("rev-parse", "HEAD")
}

func wantError(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func TestSnapshotRefusesWhatWasNotDeclaredOrCannotTravel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pack := func() string { return filepath.Join(t.TempDir(), "pack") }
	snapshot := func(edits ...string) error {
		_, err := transport.Snapshot(t.Context(), f.repo, f.head(), edits, pack())
		return err
	}
	f.write("greeting", "edited\n")
	wantError(t, "undeclared edit", snapshot(), transport.ErrUndeclared)
	f.write("extra", "untracked\n")
	wantError(t, "undeclared new file", snapshot("greeting"), transport.ErrUndeclared)
	f.write(".env", "TOKEN=synthetic\n")
	wantError(t, "ignored file declared as source", snapshot("greeting", "extra", ".env"), transport.ErrInvalid)
	wantError(t, "path outside", snapshot("greeting", "extra", "../x"), transport.ErrInvalid)
	wantError(t, "unchanged path", snapshot("greeting", "extra", "deleted"), transport.ErrInvalid)
	if err := snapshot("greeting", "extra"); err != nil {
		t.Fatalf("declared edits: %v", err)
	}
	if _, err := transport.Snapshot(t.Context(), f.repo, "HEAD", nil, pack()); !errors.Is(err, transport.ErrInvalid) {
		t.Errorf("a moving name: %v, want %v", err, transport.ErrInvalid)
	}
	f.git("checkout", "-q", "--", ".")
	if err := os.Remove(filepath.Join(f.repo, "extra")); err != nil {
		t.Fatal(err)
	}
	f.write(".gitattributes", "*.bin filter=lfs\n")
	f.write("large.bin", "pointer\n")
	f.commit("Filtered")
	wantError(t, "filtered content", snapshot(), transport.ErrNonportable)
	f.git("rm", "-q", ".gitattributes", "large.bin")
	f.git("update-index", "--add", "--cacheinfo", "160000,"+f.head()+",module")
	f.git("commit", "-q", "-m", "Submodule")
	if err := os.Mkdir(filepath.Join(f.repo, "module"), 0o700); err != nil {
		t.Fatal(err)
	}
	wantError(t, "submodule", snapshot(), transport.ErrNonportable)
}

func TestShipsExactlyTheApprovedSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := f.git("rev-parse", "HEAD~1")
	f.write("greeting", "edited")
	f.write("added/new", "new")
	if err := os.Remove(filepath.Join(f.repo, "deleted")); err != nil {
		t.Fatal(err)
	}
	f.write("note", "private")
	for _, comparison := range []string{"", base} {
		dir := t.TempDir()
		pack := filepath.Join(dir, "pack")
		s, err := transport.Select(
			t.Context(),
			f.repo,
			f.head(),
			[]string{"greeting", "added/new", "deleted"},
			pack,
			true,
			comparison,
		)
		if err != nil || s.Excluded != 1 || len(s.Edits) != 3 || s.Tree == s.Base {
			t.Fatalf("%+v %v", s, err)
		}
		f.write("greeting", "later")
		dst := filepath.Join(dir, "checkout")
		if err = transport.Checkout(t.Context(), dst, pack, s); err != nil {
			t.Fatal(err)
		}
		target := fixture{t, dst}
		if got := target.git(
			"status",
			"--porcelain",
		); got != "A  added/new\nD  deleted\nM  greeting" || target.head() != f.head() ||
			target.git("show", ":greeting") != "edited" {
			t.Fatal(got)
		}
		if _, err = os.Stat(filepath.Join(dst, "note")); !os.IsNotExist(err) {
			t.Fatal("shipped unrelated note")
		}
		err = exec.CommandContext(t.Context(), "git", "-C", dst, "cat-file", "-e", base).Run()
		if (err == nil) != (comparison != "") {
			t.Fatal("comparison scope", err)
		}
		f.write("greeting", "edited")
	}
}

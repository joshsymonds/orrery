package fleet

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

type loomRepo string

func (repo loomRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	out, err := hostexec.NewLocal().Git(t.Context(), hostexec.GitCall{Dir: string(repo), Args: args, Env: []string{
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=test", "GIT_COMMITTER_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid",
		"GIT_AUTHOR_DATE=2001-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2001-01-01T00:00:00Z",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (repo loomRepo) write(t *testing.T, name, value string) {
	t.Helper()
	file := filepath.Join(string(repo), name)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (repo loomRepo) commit(t *testing.T) string {
	t.Helper()
	repo.git(t, "add", "-A")
	repo.git(t, "commit", "-qm", "fixture")
	return repo.git(t, "rev-parse", "HEAD")
}

func loomSelection(t *testing.T) (loomRepo, Selection) {
	t.Helper()
	repo := loomRepo(t.TempDir())
	repo.git(t, "init", "-q", "-b", "main")
	repo.write(t, "pkg/loom.lock", "code lock")
	repo.write(t, "pkg/test/pattern", "first")
	code := repo.commit(t)
	repo.write(t, DeclarationPath, loomDraft)
	repo.write(t, "pkg/loom.lock", "installed lock must not enter request")
	repo.write(t, ".orrery/project.toml", "[release]\nrunners = 'invalid release data'\n")
	installed := repo.commit(t)
	repo.git(t, "update-ref", InstalledRef, installed)
	linked := filepath.Join(t.TempDir(), "linked")
	repo.git(t, "worktree", "add", "--detach", linked, code)
	return repo, Selection{Repository: linked, CommonDir: filepath.Join(string(repo), ".git"), CodeCommit: code,
		InstalledCommit: installed, RequiredSource: installedSource, RequiredProfile: "weave"}
}

func TestFleetR1_InstalledRef(t *testing.T) {
	repo, sel := loomSelection(t)
	var resolver Resolver = LocalResolver{}
	// Neither the checkout nor a replacement commit is authoritative.
	loomRepo(sel.Repository).write(t, DeclarationPath, "uncommitted invalid draft")
	repo.git(t, "replace", sel.CodeCommit, sel.InstalledCommit)
	repo.git(t, "replace", "-f", sel.InstalledCommit, sel.CodeCommit)
	got, err := resolver.Resolve(t.Context(), sel)
	if err != nil {
		t.Fatal(err)
	}
	blob := repo.git(t, "--no-replace-objects", "rev-parse", sel.InstalledCommit+":"+DeclarationPath)
	if got.Source != installedSource || got.Code.Commit != sel.CodeCommit ||
		got.Declaration.Commit != sel.InstalledCommit ||
		got.Code.Tree != repo.git(t, "--no-replace-objects", "rev-parse", sel.CodeCommit+"^{tree}") ||
		got.Declaration.Tree != repo.git(t, "--no-replace-objects", "rev-parse", sel.InstalledCommit+"^{tree}") ||
		got.Declaration.Blob != blob ||
		got.Declaration.Sha256 != fmt.Sprintf("%x", sha256.Sum256([]byte(loomDraft))) ||
		!validDigest(got.Code.Sha256) ||
		got.LockSHA256["pkg/loom.lock"] != fmt.Sprintf("%x", sha256.Sum256([]byte("code lock"))) {
		t.Fatal("independent code, declaration or lock pin mismatch")
	}
	t.Logf(
		"linked worktree: independent code %v; ref %s %v; lock from code=%s; ignored release data, edits to checkout and replacements",
		got.Code,
		InstalledRef,
		got.Declaration,
		got.LockSHA256["pkg/loom.lock"],
	)
	repo.git(t, "replace", "-d", sel.CodeCommit, sel.InstalledCommit)
	testProjectSelection(t, sel, got)
	testRefRefusals(t, repo, sel)
	t.Run("unrelated and redirected", testRedirects)
	t.Run("nonregular or missing objects", testUnavailable)
	t.Run("required lock from code", testCodeLock)
}

func testCodeLock(t *testing.T) {
	repo, sel := loomSelection(t)
	withLock := func(value string) string {
		return strings.Replace(loomDraft, `lock=`, `lock_sha256="`+digest([]byte(value))+`", lock=`, 1)
	}
	repo.write(t, DeclarationPath, withLock("code lock"))
	sel.InstalledCommit = repo.commit(t)
	repo.git(t, "update-ref", InstalledRef, sel.InstalledCommit)
	repo.git(t, "pack-refs", "--all")
	if _, err := (LocalResolver{}).Resolve(t.Context(), sel); err != nil {
		t.Fatalf("matching explicit code lock with packed ref: %v", err)
	}
	repo.write(t, DeclarationPath, withLock("installed lock must not enter request"))
	sel.InstalledCommit = repo.commit(t)
	repo.git(t, "update-ref", InstalledRef, sel.InstalledCommit)
	refuseSelection(t, sel, "stale toolchain lock")
}

func testProjectSelection(t *testing.T, sel Selection, got Resolution) {
	t.Helper()
	sel.Edits = []Edit{{Path: "test/pattern", SHA256: digest([]byte("updated"))}}
	edited, err := (LocalResolver{}).Resolve(t.Context(), sel)
	if err != nil || edited.Code.Sha256 == got.Code.Sha256 {
		t.Fatalf("delta not bound: %v", err)
	}
	sel.Edits[0] = Edit{Path: "loom.lock", Deleted: true}
	refuseSelection(t, sel, "edits outside")
	sel.Edits = nil
	sel.CodeCommit = sel.InstalledCommit
	refuseSelection(t, sel, "ambiguous")
	sel.InstalledCommit = ""
	sel.RequiredSource = projectSource
	project, err := (LocalResolver{}).Resolve(t.Context(), sel)
	if err != nil || project.Source != projectSource || project.Code.Commit != project.Declaration.Commit ||
		project.LockSHA256["pkg/loom.lock"] == got.LockSHA256["pkg/loom.lock"] {
		t.Fatalf("project revision did not supply its own lock: %v", err)
	}
	t.Logf(
		"project-only code=%s declaration=%s lock=%s",
		project.Code.Commit,
		project.Declaration.Blob,
		project.LockSHA256["pkg/loom.lock"],
	)
}

func refuseSelection(t *testing.T, sel Selection, reason string) {
	t.Helper()
	result, err := (LocalResolver{}).Resolve(t.Context(), sel)
	if err == nil || !strings.Contains(err.Error(), reason) || result.Code != nil || result.Manifest != nil {
		t.Fatalf("want blocked %q, got %v", reason, err)
	}
	t.Logf("source denied: %v", err)
}

func testRefRefusals(t *testing.T, repo loomRepo, sel Selection) {
	t.Helper()
	missing := sel
	missing.RequiredProfile = "absent"
	refuseSelection(t, missing, "missing required fleet profile")
	missing = sel
	missing.InstalledCommit = ""
	refuseSelection(t, missing, "missing required fleet source")
	missing = sel
	missing.CodeCommit = "HEAD"
	refuseSelection(t, missing, "immutable")
	repo.git(t, "update-ref", InstalledRef, sel.CodeCommit)
	refuseSelection(t, sel, "stale")
	repo.git(t, "update-ref", "-d", InstalledRef)
	repo.git(t, "update-ref", "refs/heads/"+InstalledRef, sel.InstalledCommit)
	refuseSelection(t, sel, "missing installed")
	repo.git(t, "symbolic-ref", InstalledRef, "refs/heads/main")
	refuseSelection(t, sel, "symbolic")
}

func testRedirects(t *testing.T) {
	repo, sel := loomSelection(t)
	_, other := loomSelection(t)
	other.CommonDir = sel.CommonDir
	refuseSelection(t, other, "do not match")
	lookalike := loomRepo(t.TempDir())
	marker, err := os.ReadFile(filepath.Join(sel.Repository, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	lookalike.write(t, ".git", string(marker))
	other.Repository = string(lookalike)
	refuseSelection(t, other, "do not match")
	repo.write(t, ".git/objects/info/alternates", filepath.Join(other.Repository, "objects"))
	refuseSelection(t, sel, "alternate")
}

func testUnavailable(t *testing.T) {
	repo, sel := loomSelection(t)
	if err := os.Remove(filepath.Join(string(repo), DeclarationPath)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("project.toml", filepath.Join(string(repo), DeclarationPath)); err != nil {
		t.Fatal(err)
	}
	link := repo.commit(t)
	repo.git(t, "update-ref", InstalledRef, link)
	broken := sel
	broken.InstalledCommit = link
	refuseSelection(t, broken, "non-regular")
	repo.git(t, "update-ref", InstalledRef, sel.InstalledCommit)
	blob := repo.git(t, "rev-parse", sel.CodeCommit+":pkg/loom.lock")
	file := filepath.Join(sel.CommonDir, "objects", blob[:2], blob[2:])
	elsewhere := filepath.Join(t.TempDir(), "object")
	if err := os.Rename(file, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, file); err != nil {
		t.Fatal(err)
	}
	refuseSelection(t, sel, "redirected Git object")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "fetch")
	repo.git(t, "config", "remote.origin.promisor", "true")
	repo.git(t, "config", "remote.origin.url", "file://"+string(repo))
	repo.git(t, "config", "remote.origin.uploadpack", fmt.Sprintf("touch %q; exit 1;", marker))
	refuseSelection(t, sel, "missing")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("unexpected fetch or cannot verify marker: %v", err)
	}
	t.Log("missing local object blocked without invoking the promisor transport")
}

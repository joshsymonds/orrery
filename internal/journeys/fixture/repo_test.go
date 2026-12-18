package fixture

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitOut runs git with only the given environment and returns its trimmed output.
func gitOut(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// decoyGit writes personal-looking Git config whose identity, hooks, template and signing would show or break any
// fixture command that inherits it, and returns the inherited environment and the file a fired hook writes.
func decoyGit(t *testing.T, dir string) ([]string, string) {
	t.Helper()
	home, xdg, trap := filepath.Join(dir, "home"), filepath.Join(dir, "xdg"), filepath.Join(dir, "trap")
	fired := filepath.Join(trap, "fired")
	hook := "#!/bin/sh\necho \"$0\" >> " + fired + "\n"
	for _, hooks := range []string{filepath.Join(trap, "hooks"), filepath.Join(trap, "template", "hooks")} {
		if err := os.MkdirAll(hooks, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"pre-commit", "post-commit", "pre-push", "post-checkout"} {
			if err := os.WriteFile(filepath.Join(hooks, name), []byte(hook), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	config := "[user]\n\temail = person@personal.example\n\tname = Personal\n" +
		"[core]\n\thooksPath = " + filepath.Join(trap, "hooks") + "\n" +
		"[init]\n\ttemplateDir = " + filepath.Join(trap, "template") + "\n" +
		"[commit]\n\tgpgsign = true\n"
	for _, file := range []string{filepath.Join(home, ".gitconfig"), filepath.Join(xdg, "git", "config")} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return []string{
		"HOME=" + home, "XDG_CONFIG_HOME=" + xdg, "GIT_CONFIG_GLOBAL=" + filepath.Join(home, ".gitconfig"),
		"PATH=" + os.Getenv("PATH"),
	}, fired
}

// TestRepoIsPrivateAndIgnoresInheritedGitConfig checks that the fixture builds a synthetic checkout whose origin is a
// private bare repository, committed and pushed under a synthetic identity, without running inherited hooks or reading
// inherited identity, template or signing config.
func TestRepoIsPrivateAndIgnoresInheritedGitConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inherited, fired := decoyGit(t, dir)
	root := filepath.Join(dir, "work")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}

	project, origin, err := initRepo(t.Context(), root, inherited, nil)
	if err != nil {
		t.Fatal(err)
	}
	if project != filepath.Join(root, "project") || filepath.Dir(origin) != root {
		t.Fatalf("repo at %q, origin at %q, want both private to %q", project, origin, root)
	}
	if _, statErr := os.Stat(fired); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("inherited hook ran: %v", statErr)
	}

	clean := []string{
		"HOME=" + dir,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"PATH=" + os.Getenv("PATH"),
	}
	if got := gitOut(t, clean, "--git-dir", origin, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Errorf("origin bare = %q", got)
	}
	if got := gitOut(t, clean, "-C", project, "remote", "get-url", "origin"); got != origin {
		t.Errorf("origin URL %q, want %q", got, origin)
	}
	head := gitOut(t, clean, "-C", project, "rev-parse", "HEAD")
	if got := gitOut(t, clean, "--git-dir", origin, "rev-parse", "refs/heads/main"); got != head {
		t.Errorf("origin main %q, checkout HEAD %q", got, head)
	}
	if got := gitOut(t, clean, "-C", project, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/main" {
		t.Errorf("upstream %q", got)
	}
	if got := gitOut(t, clean, "-C", project, "status", "--porcelain"); got != "" {
		t.Errorf("checkout not clean: %q", got)
	}
	for _, email := range []string{
		gitOut(t, clean, "-C", project, "log", "-1", "--format=%ae %ce"),
		gitOut(t, clean, "-C", project, "config", "--local", "user.email"),
	} {
		for field := range strings.FieldsSeq(email) {
			if !strings.HasSuffix(field, "@example.invalid") {
				t.Errorf("identity %q is not synthetic", field)
			}
		}
	}
}

// TestRepoRefusesExistingState checks that the fixture starts only from clean state, leaving whatever it found intact.
func TestRepoRefusesExistingState(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	kept := filepath.Join(root, "project", "kept")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	inherited := []string{"HOME=" + root, "PATH=" + os.Getenv("PATH")}
	if _, _, err := initRepo(t.Context(), root, inherited, nil); err == nil {
		t.Fatal("built a repo over existing state")
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "earlier" {
		t.Fatalf("existing state changed: %q, %v", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("refusal left %d entries, err %v", len(entries), err)
	}
}

func TestSyntheticScriptsBelongToInitialOrigin(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	env := []string{"HOME=" + root, "PATH=" + os.Getenv("PATH")}
	_, origin, err := initRepo(t.Context(), root, env, map[string]string{
		"scripts/action": "#!/bin/sh\nexit 1\n", ".orrery/project.toml": "[release]\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOut(
		t,
		env,
		"-C",
		origin,
		"ls-tree",
		"main",
		"scripts/action",
	); !strings.HasPrefix(
		got,
		"100755 blob ",
	) {
		t.Fatalf("action unavailable: %q", got)
	}
	if got := gitOut(t, env, "-C", origin, "show", "main:.orrery/project.toml"); got != "[release]" {
		t.Fatalf("wrong configuration: %q", got)
	}
	for _, bad := range []string{"../outside", ".git/hooks/post-commit", "/outside"} {
		if _, _, err := initRepo(t.Context(), t.TempDir(), env, map[string]string{bad: "decoy"}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

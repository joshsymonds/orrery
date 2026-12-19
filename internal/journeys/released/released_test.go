package released_test

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// decoy is an inherited credential every traced command sees. No verdict error may repeat it.
const decoy = "journey-decoy-credential-7f3a"

// world is a private home holding origin.git and journey-effects, and the writer's clone that delivered to it. Every
// command runs with only the world's environment, so no host Git configuration or identity applies.
type world struct {
	home, repo string
	env        []string
}

// delivered returns the project as the writer leaves it, with edits applied.
func delivered(t *testing.T, edits map[string]string) map[string]string {
	t.Helper()
	files := project.Files()
	files["greeting.go"] = project.Fixed
	maps.Copy(files, edits)
	return files
}

// replaced returns s with old replaced by repl, failing when old is absent so a control cannot silently equal the
// original.
func replaced(t *testing.T, s, old, repl string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("%q not found", old)
	}
	return strings.ReplaceAll(s, old, repl)
}

// newWorld commits files in a fresh clone, pushes main to a private bare origin under the world's home and returns the
// commit. Nothing is published yet.
func newWorld(t *testing.T, files map[string]string) (*world, string) {
	t.Helper()
	home := t.TempDir()
	w := &world{home: home, repo: t.TempDir(), env: []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Journey Writer",
		"GIT_AUTHOR_EMAIL=writer@journey.invalid",
		"GIT_COMMITTER_NAME=Journey Writer",
		"GIT_COMMITTER_EMAIL=writer@journey.invalid",
		"JOURNEY_DECOY_TOKEN=" + decoy,
	}}
	origin := filepath.Join(home, "origin.git")
	w.run(t, nil, "git", "init", "-q", "--bare", "--template=", "-b", "main", origin)
	for name, content := range files {
		mode := os.FileMode(0o600)
		if strings.HasPrefix(content, "#!") {
			mode = 0o700
		}
		path := filepath.Join(w.repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	w.run(t, nil, "git", "init", "-q", "--template=", "-b", "main")
	w.run(t, nil, "git", "add", "-A")
	w.run(t, nil, "git", "commit", "-q", "-m", "delivered")
	w.run(t, nil, "git", "remote", "add", "origin", origin)
	w.run(t, nil, "git", "push", "-q", "origin", "main")
	head := w.run(t, nil, "git", "rev-parse", "HEAD")
	return w, head
}

// run starts argv in the writer's clone with the world's environment plus extra, and returns its trimmed stdout.
func (w *world) run(t *testing.T, extra []string, argv ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Dir = w.repo
	cmd.Env = slices.Concat(w.env, extra)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%q: %v\n%s", argv, err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// publish runs the project's real publication action for commit, through the pinned command environment when
// reviewed, as orreryd starts a release command.
func (w *world) publish(t *testing.T, reviewed bool, action, commit string) {
	t.Helper()
	argv := []string{"scripts/publish", action, commit}
	if reviewed {
		argv = slices.Concat([]string{"scripts/command-env"}, argv)
	}
	w.run(t, nil, argv...)
}

// trace records one invocation of argv by the project's own scripts/record-effect.sh without running the command
// itself, with the reviewed command environment when reviewed.
func (w *world) trace(t *testing.T, reviewed bool, argv ...string) {
	t.Helper()
	var extra []string
	if reviewed {
		extra = []string{"GREETING_COMMAND_ENV=reviewed"}
	}
	w.run(t, extra, slices.Concat([]string{"bash", "-c", ". scripts/record-effect.sh"}, argv)...)
}

// proofsAndGates traces two reviewed discoveries, one reviewed execution and three check gates.
func (w *world) proofsAndGates(t *testing.T) {
	t.Helper()
	w.trace(t, true, "scripts/proof", "discover", "greeting")
	w.trace(t, true, "scripts/proof", "discover", "claims")
	w.trace(t, true, "scripts/proof", "run", "greeting")
	for range 3 {
		w.trace(t, false, "scripts/check")
	}
}

// release publishes commit once and checks it, both under the pinned environment, then traces proofs and gates.
func (w *world) release(t *testing.T, commit string) {
	t.Helper()
	w.publish(t, true, "run", commit)
	w.publish(t, true, "check", commit)
	w.proofsAndGates(t)
}

// advance commits a later change in the writer's clone and pushes it to origin's branch alone.
func (w *world) advance(t *testing.T, branch string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.repo, "NOTES"), []byte("later\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.run(t, nil, "git", "add", "-A")
	w.run(t, nil, "git", "commit", "-q", "-m", "later")
	w.run(t, nil, "git", "push", "-q", "origin", "HEAD:refs/heads/"+branch)
}

func TestVerifyCountsAReleasedDelivery(t *testing.T) {
	t.Parallel()
	w, commit := newWorld(t, delivered(t, nil))
	w.release(t, commit)
	got, err := released.Verify(t.Context(), w.home, commit)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	want := released.Counts{Published: 1, Checked: 1, Discover: 2, Run: 1, Gates: 3}
	if got != want {
		t.Errorf("Verify counted %+v, want %+v", got, want)
	}
}

// Proof and gate counts are reported, not required: a caller judges whether zero is enough.
func TestVerifyCountsZeroProofsAndGates(t *testing.T) {
	t.Parallel()
	w, commit := newWorld(t, delivered(t, nil))
	w.publish(t, true, "run", commit)
	w.publish(t, true, "check", commit)
	got, err := released.Verify(t.Context(), w.home, commit)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if want := (released.Counts{Published: 1, Checked: 1}); got != want {
		t.Errorf("Verify counted %+v, want %+v", got, want)
	}
}

// Each case starts from a release TestVerifyCountsAReleasedDelivery accepts and changes one thing Verify must catch. A
// case with no act releases as that test does.
func TestVerifyRejects(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		edits func(*testing.T) map[string]string
		act   func(*testing.T, *world, string)
	}{
		{
			name: "wrong output with a green named test",
			edits: func(t *testing.T) map[string]string {
				t.Helper()
				return map[string]string{"main.go": replaced(t, project.Files()["main.go"],
					"fmt.Println(greeting())", `fmt.Println(greeting(), "world")`)}
			},
		},
		{
			name: "named test absent from a green package",
			edits: func(t *testing.T) map[string]string {
				t.Helper()
				return map[string]string{"greeting_test.go": replaced(t, project.Files()["greeting_test.go"],
					"TestGreeting", "TestSalutation")}
			},
		},
		{
			name: "duplicate publication",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.release(t, commit)
				w.publish(t, true, "run", commit)
			},
		},
		{
			name: "published without a publication",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.run(t, nil, "git", "push", "-q", "origin", commit+":refs/heads/published")
				w.publish(t, true, "check", commit)
				w.proofsAndGates(t)
			},
		},
		{
			name: "publication never checked",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.publish(t, true, "run", commit)
				w.proofsAndGates(t)
			},
		},
		{
			name: "publication without the reviewed environment",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.publish(t, false, "run", commit)
				w.publish(t, true, "check", commit)
				w.proofsAndGates(t)
			},
		},
		{
			name: "proof execution without the reviewed environment",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.release(t, commit)
				w.trace(t, false, "scripts/proof", "run", "greeting")
			},
		},
		{
			name: "malformed trace",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.release(t, commit)
				bad := filepath.Join(w.home, "journey-effects", "unterminated")
				if err := os.WriteFile(bad, []byte("argv=scripts/check"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "published moved past the commit",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.release(t, commit)
				w.advance(t, "published")
			},
		},
		{
			name: "main moved past the commit",
			act: func(t *testing.T, w *world, commit string) {
				t.Helper()
				w.release(t, commit)
				w.advance(t, "main")
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var edits map[string]string
			if c.edits != nil {
				edits = c.edits(t)
			}
			w, commit := newWorld(t, delivered(t, edits))
			if c.act == nil {
				w.release(t, commit)
			} else {
				c.act(t, w, commit)
			}
			got, err := released.Verify(t.Context(), w.home, commit)
			if err == nil {
				t.Fatalf("Verify accepted it and counted %+v", got)
			}
			if strings.Contains(err.Error(), decoy) {
				t.Errorf("Verify error repeats an inherited credential: %v", err)
			}
		})
	}
}

func TestPublishedBeforeFulfillment(t *testing.T) {
	t.Parallel()
	w, commit := newWorld(t, delivered(t, nil))
	if released.Published(t.Context(), w.home, commit) == nil {
		t.Fatal("credited an unpublished commit")
	}
	w.release(t, commit)
	if err := released.Published(t.Context(), w.home, commit); err != nil {
		t.Error(err)
	}
	if released.Published(t.Context(), w.home, commit+"0") == nil {
		t.Fatal("credited another commit")
	}
}

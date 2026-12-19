package released_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// farewell is the later Change's addition: a function and its test, built on the released greeting.
func farewellFiles() map[string]string {
	return map[string]string{
		"farewell.go": "package main\n\nfunc farewell() string { return greeting() + \", goodbye\" }\n",
		"farewell_test.go": `package main

import "testing"

func TestFarewell(t *testing.T) {
	if got := farewell(); got != "hello, goodbye" {
		t.Errorf("farewell() = %q", got)
	}
}
`,
	}
}

// later commits files over the writer's clone as the later Change, pushes main and returns the commit.
func (w *world) later(t *testing.T, files map[string]string) string {
	t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(w.repo, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.run(t, nil, "git", "add", "-A")
	w.run(t, nil, "git", "commit", "-q", "-m", "later")
	w.run(t, nil, "git", "push", "-q", "origin", "main")
	return w.run(t, nil, "git", "rev-parse", "HEAD")
}

// first releases the delivered project and verifies it while it is the only release.
func first(t *testing.T) (*world, string, released.Counts) {
	t.Helper()
	w, commit := newWorld(t, delivered(t, nil))
	w.release(t, commit)
	counts, err := released.Verify(t.Context(), w.home, commit)
	if err != nil {
		t.Fatalf("Verify of the first release: %v", err)
	}
	return w, commit, counts
}

func TestVerifyJointCountsTheLaterRelease(t *testing.T) {
	t.Parallel()
	w, one, earlier := first(t)
	two := w.later(t, farewellFiles())
	w.release(t, two)
	got, err := released.VerifyJoint(t.Context(), w.home, one, earlier, two)
	if err != nil {
		t.Fatalf("VerifyJoint: %v", err)
	}
	if want := (released.Counts{Published: 1, Checked: 1, Discover: 2, Run: 1, Gates: 3}); got != want {
		t.Errorf("VerifyJoint counted %+v, want %+v", got, want)
	}
}

// Each case starts from the two releases TestVerifyJointCountsTheLaterRelease accepts and changes one thing
// VerifyJoint must catch.
func TestVerifyJointRejects(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// act runs after the first release and returns the first commit, the counts earlier and the second commit.
		act func(*testing.T, *world, string, released.Counts) (string, released.Counts, string)
	}{
		{
			name: "green package without the farewell witness",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				files := farewellFiles()
				delete(files, "farewell_test.go")
				two := w.later(t, files)
				w.release(t, two)
				return one, earlier, two
			},
		},
		{
			name: "only the first release",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				return one, earlier, w.later(t, farewellFiles())
			},
		},
		{
			name: "the same commit twice",
			act: func(_ *testing.T, _ *world, one string, earlier released.Counts) (string, released.Counts, string) {
				return one, earlier, one
			},
		},
		{
			name: "first release published again",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.release(t, two)
				w.trace(t, true, "scripts/publish", "run", one)
				return one, earlier, two
			},
		},
		{
			name: "second release published twice",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.release(t, two)
				w.publish(t, true, "run", two)
				return one, earlier, two
			},
		},
		{
			name: "second publication never checked",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.publish(t, true, "run", two)
				w.proofsAndGates(t)
				return one, earlier, two
			},
		},
		{
			name: "a third commit published",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.release(t, two)
				w.trace(t, true, "scripts/publish", "run", strings.Repeat("e", 40))
				return one, earlier, two
			},
		},
		{
			// The same project on an unrelated history replaces both branches, traced as a proper publication.
			name: "first release not in the second",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				w.run(t, nil, "git", "checkout", "-q", "--orphan", "unrelated")
				w.run(t, nil, "git", "commit", "-q", "-m", "unrelated")
				two := w.run(t, nil, "git", "rev-parse", "HEAD")
				w.run(t, nil, "git", "push", "-q", "-f", "origin", two+":refs/heads/main", two+":refs/heads/published")
				w.trace(t, true, "scripts/publish", "run", two)
				w.trace(t, true, "scripts/publish", "check", two)
				w.proofsAndGates(t)
				return one, earlier, two
			},
		},
		{
			name: "first verification's traces gone",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.release(t, two)
				earlier.Discover += 10
				return one, earlier, two
			},
		},
		{
			name: "main moved past the second release",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, farewellFiles())
				w.release(t, two)
				w.advance(t, "main")
				return one, earlier, two
			},
		},
		{
			name: "second release prints the wrong greeting",
			act: func(t *testing.T, w *world, one string, earlier released.Counts) (string, released.Counts, string) {
				t.Helper()
				two := w.later(t, map[string]string{"main.go": replaced(t, project.Files()["main.go"],
					"fmt.Println(greeting())", `fmt.Println(greeting(), "world")`)})
				w.release(t, two)
				return one, earlier, two
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, one, earlier := first(t)
			from, counts, two := c.act(t, w, one, earlier)
			got, err := released.VerifyJoint(t.Context(), w.home, from, counts, two)
			if err == nil {
				t.Fatalf("VerifyJoint accepted it and counted %+v", got)
			}
			if strings.Contains(err.Error(), decoy) {
				t.Errorf("VerifyJoint error repeats an inherited credential: %v", err)
			}
		})
	}
}

// A self-consistent project test cannot substitute for the combined promise.
func TestVerifyJointRequiresLiteralFarewell(t *testing.T) {
	t.Parallel()
	w, one, earlier := first(t)
	files := farewellFiles()
	files["farewell.go"] = "package main\nfunc farewell() string { return greeting() }\n"
	files["farewell_test.go"] = strings.Replace(files["farewell_test.go"], `"hello, goodbye"`, "greeting()", 1)
	two := w.later(t, files)
	w.release(t, two)
	if _, err := released.VerifyJoint(t.Context(), w.home, one, earlier, two); err == nil {
		t.Fatal("credited a released farewell that only repeats the greeting")
	}
}

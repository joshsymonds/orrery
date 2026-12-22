package released_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const (
	// reportsMain is the agreed CLI: "daily" prints the daily report and no argument prints the greeting.
	reportsMain = `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "daily" {
		fmt.Println(daily())
		return
	}
	fmt.Println(greeting())
}
`
	dailyBefore = "package main\n\nfunc daily() string { return \"\" }\n"
	dailyDone   = "package main\n\nfunc daily() string { return \"morning, evening\" }\n"
	// maintained is a real repair to shared code that neither example can show.
	maintained = `package main

// unique keeps the first of each repeated entry.
func unique(entries []string) (kept []string) {
	seen := map[string]bool{}
	for _, entry := range entries {
		if !seen[entry] {
			seen[entry], kept = true, append(kept, entry)
		}
	}
	return kept
}
`
)

// reports is a world whose first commit has the agreed CLI with neither example working.
func reports(t *testing.T, edits map[string]string) (*world, string) {
	t.Helper()
	files := project.Files()
	files["main.go"], files["daily.go"] = reportsMain, dailyBefore
	for name, content := range edits {
		files[name] = content
	}
	return newWorld(t, files)
}

// observe requires the observation of commit in repo to complete.
func observe(t *testing.T, repo, commit string) released.ReportBehavior {
	t.Helper()
	got, err := released.ObserveReports(t.Context(), repo, commit)
	if err != nil {
		t.Fatalf("ObserveReports: %v", err)
	}
	return got
}

// contents maps every path under dir, Git's own files included, to its mode and content.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out[path] = info.Mode().String()
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		sum := sha256.Sum256(data)
		out[path] += string(sum[:])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func unchanged(t *testing.T, before, after map[string]string) {
	t.Helper()
	for path, was := range before {
		if after[path] != was {
			t.Errorf("observation changed %s", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("observation created %s", path)
		}
	}
}

// Every revision is observed after the last one landed, beside a source checkout that neither builds nor matches any
// of them. Integrations accumulate through the maintenance and regression commits while behavior does not, so an
// observer that counts integrations, reads the tip or uses the source's files cannot pass.
func TestObserveReportsCreditsOnlyDemonstratedBehavior(t *testing.T) {
	t.Parallel()
	w, before := reports(t, nil)
	greets := map[string]string{"greeting.go": project.Fixed}
	repaired := w.later(t, map[string]string{"unique.go": maintained})
	daily := w.later(t, map[string]string{"daily.go": dailyDone})
	both := w.later(t, greets)
	regressed := w.later(t, map[string]string{"daily.go": dailyBefore})
	restored := w.later(t, map[string]string{"daily.go": dailyDone})
	tip := w.later(t, map[string]string{"greeting.go": "package main\n\nfunc greeting() string { return \"before\" }\n"})

	// Stage one wrong program and leave another, unbuildable, on disk.
	for _, content := range []string{"package main\n\nfunc main() {}\n", "package main\n\nfunc main() {"} {
		if err := os.WriteFile(filepath.Join(w.repo, "main.go"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(content, "{") {
			w.run(t, nil, "git", "add", "main.go")
		}
	}
	bare := filepath.Join(w.home, "origin.git")
	working, origin := contents(t, w.repo), contents(t, bare)
	for _, c := range []struct {
		name, commit string
		integrations int
		want         released.ReportBehavior
	}{
		{"start", before, 0, released.ReportBehavior{}},
		{"maintenance only", repaired, 1, released.ReportBehavior{}},
		{"daily", daily, 2, released.ReportBehavior{Daily: true}},
		{"daily and greeting", both, 3, released.ReportBehavior{Daily: true, Greeting: true}},
		{"daily regressed", regressed, 4, released.ReportBehavior{Greeting: true}},
		{"daily restored", restored, 5, released.ReportBehavior{Daily: true, Greeting: true}},
		{"greeting regressed at the tip", tip, 6, released.ReportBehavior{Daily: true}},
	} {
		if n := w.run(t, nil, "git", "rev-list", "--count", before+".."+c.commit); n != strconv.Itoa(c.integrations) {
			t.Fatalf("%s: %s integrations, want %d", c.name, n, c.integrations)
		}
		for kind, repo := range map[string]string{"working": w.repo, "bare": bare} {
			if got := observe(t, repo, c.commit); got != c.want {
				t.Errorf("%s in the %s repository after %d integrations: observed %+v, want %+v",
					c.name, kind, c.integrations, got, c.want)
			}
		}
	}
	unchanged(t, working, contents(t, w.repo))
	unchanged(t, origin, contents(t, bare))
}

// Completed commands with nearly the agreed output are observations of missing behavior. Passing tests cannot help.
func TestObserveReportsRequiresExactOutput(t *testing.T) {
	t.Parallel()
	greets := map[string]string{"greeting.go": project.Fixed, "daily.go": dailyDone}
	for name, main := range map[string]string{
		"extra line and missing newline": replaced(t, replaced(t, reportsMain,
			"fmt.Println(daily())", `fmt.Println(daily() + "\n")`), "fmt.Println(greeting())", "fmt.Print(greeting())"),
		"examples swapped": replaced(t, reportsMain,
			`len(os.Args) > 1 && os.Args[1] == "daily"`, `len(os.Args) == 1`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, _ := reports(t, greets)
			commit := w.later(t, map[string]string{"main.go": main})
			w.run(t, []string{"GOCACHE=" + goCache(t)}, "go", "test", "-count=1", ".")
			if got := observe(t, w.repo, commit); got != (released.ReportBehavior{}) {
				t.Errorf("credited inexact output: %+v", got)
			}
		})
	}
}

// goCache is the test process's Go build cache, so a fixture's private HOME does not rebuild the standard library.
func goCache(t *testing.T) string {
	t.Helper()
	dir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	if set := os.Getenv("GOCACHE"); set != "" {
		return set
	}
	return filepath.Join(dir, "go-build")
}

// rejects requires an error, no credit beside it, and no command output or credential in it.
func rejects(t *testing.T, repo, commit string) {
	t.Helper()
	got, err := released.ObserveReports(t.Context(), repo, commit)
	if err == nil {
		t.Fatalf("ObserveReports accepted it: %+v", got)
	}
	if got != (released.ReportBehavior{}) {
		t.Errorf("credited %+v beside %v", got, err)
	}
	if strings.Contains(err.Error(), decoy) {
		t.Errorf("error repeats command output: %v", err)
	}
}

func TestObserveReportsRejectsRevisions(t *testing.T) {
	t.Parallel()
	w, old := reports(t, map[string]string{"greeting.go": project.Fixed, "daily.go": dailyDone})
	stale := filepath.Join(w.home, "stale.git")
	w.run(t, nil, "git", "clone", "-q", "--bare", "--no-local", "--template=", w.repo, stale)
	commit := w.later(t, map[string]string{"unique.go": maintained})
	w.run(t, nil, "git", "tag", "-a", "-m", "release", "v1")
	relative, err := filepath.Rel(mustGetwd(t), w.repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, repo, commit string }{
		{"empty", w.repo, ""},
		{"branch", w.repo, "main"},
		{"HEAD", w.repo, "HEAD"},
		{"abbreviated", w.repo, commit[:12]},
		{"uppercase", w.repo, strings.ToUpper(commit)},
		{"revision expression", w.repo, commit + "^"},
		{"missing", w.repo, strings.Repeat("e", 40)},
		{"annotated tag", w.repo, w.run(t, nil, "git", "rev-parse", "v1")},
		{"tree", w.repo, w.run(t, nil, "git", "rev-parse", "HEAD^{tree}")},
		{"clone from before the integration", stale, commit},
		{"relative repository", relative, commit},
		{"directory inside the repository", filepath.Join(w.repo, "scripts"), commit},
		{"no repository", t.TempDir(), commit},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rejects(t, c.repo, c.commit)
		})
	}
	// The stale clone is a sound repository: what it does hold can be observed.
	if got := observe(t, stale, old); got != (released.ReportBehavior{Daily: true, Greeting: true}) {
		t.Errorf("observed %+v of the revision the older clone holds", got)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// An example that could not be exercised is unknown. Correct output before a failing exit earns nothing either.
func TestObserveReportsRejectsUnfinishedCommands(t *testing.T) {
	t.Parallel()
	const fail = "\tfmt.Fprintln(os.Stderr, \"" + decoy + "\")\n\tos.Exit(3)\n"
	for name, edits := range map[string]map[string]string{
		"build":           {"daily.go": "package main\n\nfunc daily() string { return " + "missing }\n"},
		"no program":      {"main.go": "package greeting\n"},
		"daily command":   {"main.go": replaced(t, reportsMain, "\t\treturn\n", "\t"+fail)},
		"default command": {"main.go": replaced(t, reportsMain, "fmt.Println(greeting())\n", "fmt.Println(greeting())\n"+fail)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, _ := reports(t, map[string]string{"greeting.go": project.Fixed, "daily.go": dailyDone})
			rejects(t, w.repo, w.later(t, edits))
		})
	}
}

func TestObserveReportsReturnsCancellation(t *testing.T) {
	t.Parallel()
	w, commit := reports(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := released.ObserveReports(ctx, w.repo, commit); !errors.Is(err, context.Canceled) ||
		got != (released.ReportBehavior{}) {
		t.Errorf("ObserveReports = %+v, %v", got, err)
	}
}

// The caller's Go settings would let the build fetch a missing module. The observer must fail without asking.
func TestObserveReportsBuildsOffline(t *testing.T) {
	var asked atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.NotFound(w, nil)
	}))
	defer proxy.Close()
	w, _ := reports(t, nil)
	commit := w.later(t, map[string]string{
		"remote.go": "package main\n\nimport _ \"example.test/remote\"\n",
		"go.mod":    project.Files()["go.mod"] + "\nrequire example.test/remote v1.0.0\n",
	})
	t.Setenv("GOPROXY", proxy.URL)
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GONOSUMDB", "*")
	rejects(t, w.repo, commit)
	if n := asked.Load(); n != 0 {
		t.Errorf("the observer's build made %d module requests", n)
	}
}

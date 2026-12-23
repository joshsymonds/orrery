package released

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
)

// selfish prints each agreed line only from an empty working directory and HOME of its own with nothing inherited.
const selfish = `package main

import (
	"fmt"
	"os"
)

func main() {
	home, _ := os.UserHomeDir()
	dir, _ := os.Getwd()
	entries, _ := os.ReadDir(".")
	if home != dir || len(entries) != 0 || os.Getenv("JOURNEY_DECOY_TOKEN") != "" {
		fmt.Println("not isolated")
		return
	}
	if os.WriteFile("left-behind", nil, 0o600) != nil {
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "daily" {
		fmt.Println("morning, evening")
	} else if len(os.Args) == 1 {
		fmt.Println("hello")
	}
}
`

// observerWork separates the observer's own build from the two examples it demonstrates.
func observerWork(calls []hostexectest.Call) map[string]int {
	work := map[string]int{}
	for _, call := range calls {
		switch {
		case call.Op == "Git":
		case call.Op == "Command" && slices.Contains(call.Args, "go"):
			work["go "+call.Args[slices.Index(call.Args, "go")+1]]++
		case call.Op == "Command":
			work["example"]++
		default:
			work[call.Op]++
		}
	}
	return work
}

// One completed observation costs one build and one launch of each example, never a go test that a Journey would count
// as delivery work. A revision that cannot be observed costs no build. Neither leaves files behind.
func TestObserveReportsAccountsForItsBuild(t *testing.T) {
	repo := t.TempDir()
	for name, content := range map[string]string{"main.go": selfish, "go.mod": "module journey.local/selfish\n\ngo 1.24\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	local := behaviorHost(t.TempDir())
	git := func(args ...string) string {
		out, err := local.Git(t.Context(), hostexec.GitCall{Dir: repo, Args: args, Env: []string{
			"GIT_AUTHOR_NAME=Journey Writer", "GIT_AUTHOR_EMAIL=writer@journey.invalid",
			"GIT_COMMITTER_NAME=Journey Writer", "GIT_COMMITTER_EMAIL=writer@journey.invalid",
		}})
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	git("init", "-q", "--template=", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "selfish")
	commit := git("rev-parse", "HEAD")[:40]

	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)
	t.Setenv("JOURNEY_DECOY_TOKEN", "inherited")
	t.Setenv("GOOS", "invalid-observer-platform")
	for _, c := range []struct {
		name, commit string
		want         ReportBehavior
		work         map[string]int
	}{
		{"observed", commit, ReportBehavior{Daily: true, Greeting: true}, map[string]int{"go build": 1, "example": 2}},
		{"missing revision", "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", ReportBehavior{}, map[string]int{}},
	} {
		host := hostexectest.NewRecorder(local)
		got, err := observeReports(t.Context(), host, repo, c.commit)
		if (err == nil) != (c.commit == commit) || got != c.want {
			t.Errorf("%s: observed %+v, %v", c.name, got, err)
		}
		if work := observerWork(host.Calls()); !maps.Equal(work, c.work) {
			t.Errorf("%s: observer work %v, want %v", c.name, work, c.work)
		}
		left, err := os.ReadDir(scratch)
		if err != nil || len(left) != 0 {
			t.Errorf("%s: left %v in the temporary directory (%v)", c.name, left, err)
		}
	}
}

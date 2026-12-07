package build

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// gitCounter is a Host that counts the Git calls made through it and otherwise runs them on the host it wraps.
type gitCounter struct {
	hostexec.Host
	calls int
}

func (c *gitCounter) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	c.calls++
	return c.Host.Git(ctx, call)
}

// TestOrchestratorPromptHostCalls: the Requested files section asks the host whether its paths exist at the base in one
// Git call however many there are, and makes none for a section with no paths. Its lines are the ones each path gets.
func TestOrchestratorPromptHostCalls(t *testing.T) {
	t.Parallel()
	setup := newStartSetup(t)
	repo := setup.epic.Repository
	base := setup.base
	const files = 150
	present := map[string]bool{}
	committed := make([]string, 0, files)
	for i := range files {
		path := fmt.Sprintf("present/file%03d.go", i)
		base = commitOff(t, repo, base, path, "package present\n")
		present[path] = true
		committed = append(committed, path)
	}
	absent := make([]string, 0, files)
	for i := range files {
		absent = append(absent, fmt.Sprintf("absent/file%03d.go", i))
	}
	task := store.EpicTask{Seq: 1, Files: []string{"mine.go"}, Status: taskOpen, Build: store.TaskBuild{Base: base}}

	declared := append(slices.Clone(committed[:75]), absent[:75]...)
	changed := append(slices.Clone(committed[75:]), absent[75:]...)
	paths := append(slices.Clone(declared), changed...)
	counter := &gitCounter{Host: hostexec.NewLocal()}
	got := requestedLines(context.Background(), counter, repo, task, declared, changed, nil)
	if counter.calls != 1 {
		t.Errorf("requestedLines made %d git calls for %d paths, want 1", counter.calls, len(paths))
	}
	want := make([]string, 0, len(paths))
	for _, path := range paths {
		origin := "changed outside the task's files"
		if slices.Contains(declared, path) {
			origin = "asked for"
		}
		exists := "new at the base"
		if present[path] {
			exists = "exists at the base"
		}
		want = append(want, fmt.Sprintf("- %s: %s; %s; free", path, origin, exists))
	}
	if !slices.Equal(got, want) {
		t.Errorf("requestedLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	empty := &gitCounter{Host: hostexec.NewLocal()}
	if lines := requestedLines(context.Background(), empty, repo, task, nil, task.Files, nil); len(lines) != 0 {
		t.Errorf("requestedLines for no paths = %q, want none", lines)
	}
	if empty.calls != 0 {
		t.Errorf("requestedLines made %d git calls for no paths, want 0", empty.calls)
	}
}

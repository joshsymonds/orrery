package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// A runner changes checkout before invoking the project's environment. An
// absolute executable could even succeed by reaching the wrong checkout.
func TestCommandRunPlacedCheckoutExecutable(t *testing.T) {
	repo, dest := stepGitTestRepo(t), t.TempDir()
	project := commandEnvProjectWith(`["/bin/sh", "-c", 'export MARK=wrapped; exec "$@"', "env"]`)
	stepGitTestCommit(t, repo, map[string]string{
		projectFileRel: project + "\n" + placeAlpha,
		"runner.sh":    "cd \"$ALPHA_MACHINE\" && shift && exec \"$@\"\n",
	})
	const tool = "tools/build file"
	for dir, mark := range map[string]string{repo: "origin", dest: "destination"} {
		stepGitTestWrite(t, dir, tool, "#!/bin/sh\nprintf '%s\\n' "+mark+" \"$PWD\" \"$MARK\" \"$@\"\n")
		if err := os.Chmod(filepath.Join(dir, tool), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pools := &placePools{placed: grants.Candidate{Machine: "box", Runner: "alpha", Address: dest}}
	f := newCommandFixture(t, pools, "")
	origin := filepath.Join(repo, tool)
	script := "cd sub && exec generate '$HOME' " + origin
	launch := func(program string) store.CommandRun {
		t.Helper()
		argv := []string{program, "-c", script}
		run, root, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, argv)
		if err != nil {
			t.Fatal(err)
		}
		row := f.add(run, argv, repo, root)
		if err := f.runs.launch(t.Context(), row); err != nil {
			t.Fatal(err)
		}
		got := f.stored(row)
		requests := pools.requested()
		if len(requests) == 0 || !slices.Equal(got.Argv, argv) || !slices.Equal(got.Run, run) ||
			!slices.Equal(requests[len(requests)-1].Command, argv) {
			t.Fatal("command changed between submission, placement and recording")
		}
		return got
	}
	if err := os.Symlink(dest, filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{origin, repo + "/link/" + tool, repo + "/link/../" + tool} {
		got := launch(path)
		if got.End.State != commandNotRun || !got.Launched.IsZero() ||
			!strings.Contains(got.End.Reason, "argv[0]") || !strings.Contains(got.End.Reason, "relative") {
			t.Errorf("%q reached %s, output %q, reason %q", path, got.End.State, got.End.Stdout, got.End.Reason)
		}
	}
	got := launch(tool)
	if want := "destination\n" + dest + "\nwrapped\n-c\n" + script + "\n"; got.End.State != commandExited ||
		got.End.Exit != 0 || string(got.End.Stdout) != want {
		t.Errorf("relative command got %q, %s, want %q", got.End.Stdout, got.End.Reason, want)
	}
	pools.placed = grants.Candidate{}
	got = launch(origin)
	if want := "origin\n" + repo + "\nwrapped\n-c\n" + script + "\n"; got.End.State != commandExited ||
		got.End.Exit != 0 || string(got.End.Stdout) != want {
		t.Errorf("local command got %q, %s, want %q", got.End.Stdout, got.End.Reason, want)
	}
}

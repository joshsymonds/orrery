package gates

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gitEnv returns the environment the repositories' git runs with. It fixes the commit identity and hides the machine's
// git configuration, so no machine decides what a test commits.
func gitEnv() []string {
	return []string{
		"GIT_AUTHOR_NAME=orrery",
		"GIT_AUTHOR_EMAIL=orrery@example.invalid",
		"GIT_COMMITTER_NAME=orrery",
		"GIT_COMMITTER_EMAIL=orrery@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
	}
}

// gitRun runs git -C repo args... on host and returns its stdout with surrounding space trimmed.
func gitRun(t *testing.T, host hostexec.Host, repo string, args ...string) string {
	t.Helper()
	out, err := host.Git(context.Background(), hostexec.GitCall{Dir: repo, Args: args, Env: gitEnv()})
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a fresh git repository in a temporary directory and returns its path.
func newRepo(t *testing.T, host hostexec.Host) string {
	t.Helper()
	repo := t.TempDir()
	gitRun(t, host, repo, "init", "-q")
	return repo
}

// commitAll stages every change in repo, commits it with message, and returns the full id of the commit.
func commitAll(t *testing.T, host hostexec.Host, repo, message string) string {
	t.Helper()
	gitRun(t, host, repo, "add", "-A")
	gitRun(t, host, repo, "commit", "-q", "-m", message)
	return gitRun(t, host, repo, "rev-parse", "HEAD")
}

// cadenceProject is a project file body that defines cadence with the argv and limit in its table.
func cadenceProject(argv string, limit string) string {
	return file(table("gates.cadence", `argv = `+argv, `limit = `+limit))
}

// cadenceArgv is the argv the base's project file gives cadence.
const cadenceArgv = `["/opt/tools/cadence", "--base"]`

// cadenceAtBase is the cadence gate as the project file of the base commit defines it.
func cadenceAtBase(base string) Resolved {
	return Resolved{
		Gate: Gate{
			Name:           "cadence",
			Argv:           []string{"/opt/tools/cadence", "--base"},
			Limit:          90 * time.Second,
			Needs:          []Need{{Pool: "gate", Count: 1}},
			NeedProvenance: ImplicitDefault,
		},
		Source: SourceProject,
		File:   base + ":" + projectRel,
	}
}

// baseRepo makes a repository whose base commit defines cadence in its project file, then returns the repository and
// the base commit.
func baseRepo(t *testing.T, host hostexec.Host) (repo, base string) {
	t.Helper()
	repo = newRepo(t, host)
	writeFile(t, projectPath(repo), cadenceProject(cadenceArgv, "90"))
	base = commitAll(t, host, repo, "define cadence")
	return repo, base
}

func TestProjectGatesAtBaseResolvesWhenWorkingTreeIsOnABranchWithoutIt(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	for _, tc := range []struct {
		label string
		// change rewrites the working tree on the new branch so that it no longer defines cadence.
		change func(t *testing.T, repo string)
	}{
		{"the branch removes the project file", func(t *testing.T, repo string) {
			t.Helper()
			if err := os.Remove(projectPath(repo)); err != nil {
				t.Fatal(err)
			}
		}},
		{"the branch removes the gate", func(t *testing.T, repo string) {
			t.Helper()
			writeFile(t, projectPath(repo), file(table("gates.other", `argv = ["/opt/tools/other"]`, `limit = 5`)))
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			repo, base := baseRepo(t, host)
			gitRun(t, host, repo, "switch", "-q", "-c", "without-cadence")
			tc.change(t, repo)
			commitAll(t, host, repo, "drop cadence")

			got, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, base)
			if err != nil {
				t.Fatalf("ResolveAtBase: %v", err)
			}
			if want := cadenceAtBase(base); !reflect.DeepEqual(got, want) {
				t.Fatalf("ResolveAtBase = %+v, want %+v", got, want)
			}
		})
	}
}

func TestProjectGatesAtBaseIgnoresAnEditedWorkingFile(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	for _, tc := range []struct {
		label string
		// edit rewrites the uncommitted working file so that it no longer gives cadence its base definition.
		edit func(t *testing.T, repo string)
	}{
		{"the edit changes the argv", func(t *testing.T, repo string) {
			t.Helper()
			writeFile(t, projectPath(repo), cadenceProject(`["/opt/tools/cadence", "--edited"]`, "5"))
		}},
		{"the edit drops the gate", func(t *testing.T, repo string) {
			t.Helper()
			writeFile(t, projectPath(repo), file(table("gates.other", `argv = ["/opt/tools/other"]`, `limit = 5`)))
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			repo, base := baseRepo(t, host)
			tc.edit(t, repo)

			got, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, base)
			if err != nil {
				t.Fatalf("ResolveAtBase: %v", err)
			}
			if want := cadenceAtBase(base); !reflect.DeepEqual(got, want) {
				t.Fatalf("ResolveAtBase = %+v, want the base's gate %+v", got, want)
			}
		})
	}
}

func TestProjectGatesAtBaseEpicGateWins(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo, base := baseRepo(t, host)
	epic := Gate{Name: "cadence", Argv: []string{"/opt/tools/epic"}, Limit: 30 * time.Second}

	got, err := ResolveAtBase(context.Background(), host, "cadence", []Gate{epic}, repo, base)
	if err != nil {
		t.Fatalf("ResolveAtBase: %v", err)
	}
	if want := (Resolved{Gate: epic, Source: SourceEpic}); !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveAtBase = %+v, want the epic's gate %+v", got, want)
	}
}

func TestProjectGatesAtBaseNameTheBaseLacksIsUnknown(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo, base := baseRepo(t, host)
	writeFile(t, projectPath(repo), file(table("gates.drift", `argv = ["/opt/tools/drift"]`, `limit = 5`)))

	got, err := ResolveAtBase(context.Background(), host, "drift", nil, repo, base)
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("ResolveAtBase error = %v, want one wrapping ErrUnknown", err)
	}
	if want := base + ":" + projectRel; !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not name %q", err, want)
	}
	if !reflect.DeepEqual(got, Resolved{}) {
		t.Fatalf("ResolveAtBase = %+v on refusal, want the zero value", got)
	}
}

func TestProjectGatesAtBaseNoProjectFileAtBase(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo := newRepo(t, host)
	writeFile(t, filepath.Join(repo, "README.md"), "no gates here\n")
	base := commitAll(t, host, repo, "no project file")
	writeFile(t, projectPath(repo), cadenceProject(cadenceArgv, "90"))

	_, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, base)
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("ResolveAtBase error = %v, want one wrapping ErrUnknown: the base defines no gates", err)
	}
}

func TestProjectGatesAtBaseEmptyBaseIsRefused(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo, _ := baseRepo(t, host)

	_, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, "")
	if err == nil || errors.Is(err, ErrUnknown) {
		t.Fatalf("ResolveAtBase error = %v, want a refusal that is not ErrUnknown", err)
	}
	if !strings.Contains(err.Error(), "no base to read the project file at") {
		t.Fatalf("error %q does not say there is no base", err)
	}
}

func TestProjectGatesAtBaseNonRegularFileIsRefused(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo := newRepo(t, host)
	writeFile(t, filepath.Join(repo, "target.toml"), cadenceProject(cadenceArgv, "90"))
	if err := os.MkdirAll(filepath.Dir(projectPath(repo)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../target.toml", projectPath(repo)); err != nil {
		t.Fatal(err)
	}
	base := commitAll(t, host, repo, "project file is a symlink")

	_, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, base)
	if err == nil || errors.Is(err, ErrUnknown) {
		t.Fatalf("ResolveAtBase error = %v, want a refusal that is not ErrUnknown", err)
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("error %q does not say the project file is not a regular file", err)
	}
}

func TestProjectGatesAtBaseGitFailureNamesTheBase(t *testing.T) {
	t.Parallel()
	host := hostexec.NewLocal()
	repo, _ := baseRepo(t, host)
	const base = "no-such-commit"

	_, err := ResolveAtBase(context.Background(), host, "cadence", nil, repo, base)
	if err == nil || errors.Is(err, ErrUnknown) {
		t.Fatalf("ResolveAtBase error = %v, want a git failure that is not ErrUnknown", err)
	}
	if !strings.Contains(err.Error(), base) {
		t.Fatalf("error %q does not name the base %q", err, base)
	}
}

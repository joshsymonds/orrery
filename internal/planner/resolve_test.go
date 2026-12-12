package planner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// scratchEpic returns an epic whose repository is a new git repository under a new HOME, with epicGates as its gates,
// and the environ that names that HOME.
func scratchEpic(t *testing.T, epicGates ...store.EpicGate) (store.ChangeRow, []string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(home, "src", "app")
	if err = os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, gitErr := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); gitErr != nil {
		t.Fatalf("git init %s: %v: %s", repo, gitErr, out)
	}
	epic := store.ChangeRow{ID: "orrery-1234567/demo", Repository: repo, Gates: epicGates}
	epic.Base = commitScratch(t, repo, "")
	return epic, []string{"HOME=" + home}
}

// commandGate is an epic gate that Define accepts as a command gate.
func commandGate() store.EpicGate {
	return store.EpicGate{
		Name:  "check",
		Argv:  []string{"/opt/tools/run", "-c", "check"},
		Limit: 60,
		Needs: []store.EpicGateNeed{{Pool: "gate", Count: 1}},
	}
}

// projectLint is a project file that defines lint and no epic gate does.
const projectLint = "[gates]\n[gates.lint]\nargv = [\"/opt/tools/lint\"]\nlimit = 60\n"

// agentDefinition is an agent file that defines an agent named name.
func agentDefinition(name string) string {
	return "---\nname: " + name + "\ndescription: Reviews code\n---\n"
}

// writeScratchFile writes content to path, creating its directory.
func writeScratchFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitScratch commits the repository at repo as its base commit, with the project file project as its
// .orrery/project.toml when project is not empty, and returns the commit. An epic's project file is read at its
// base, so a test that needs a gate from the project file commits it here.
func commitScratch(t *testing.T, repo, project string) string {
	t.Helper()
	if project != "" {
		writeScratchFile(t, filepath.Join(repo, ".orrery", "project.toml"), project)
	}
	scratchGit(t, repo, "add", "-A")
	scratchGit(t, repo, "commit", "-q", "--allow-empty", "-m", "base")
	return scratchGit(t, repo, "rev-parse", "HEAD")
}

// scratchGit runs git in repo with a fixed commit identity and returns its trimmed output, failing the test on error.
func scratchGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=orrery",
		"-c", "user.email=orrery@example.invalid",
		"-c", "commit.gpgsign=false",
		"-C", repo,
	}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestResolverGateResolvesEpicGate(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t, commandGate())
	if err := NewResolver(environ, nil).Gate(context.Background(), epic, "check"); err != nil {
		t.Fatalf("Gate(check) = %v, want nil", err)
	}
}

func TestResolverGateResolvesGateOnlyProjectFileDefines(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	epic.Base = commitScratch(t, epic.Repository, projectLint)
	if err := NewResolver(environ, nil).Gate(context.Background(), epic, "lint"); err != nil {
		t.Fatalf("Gate(lint) = %v, want nil", err)
	}
}

func TestResolverGateUnknownWrapsErrUnknown(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t, commandGate())
	err := NewResolver(environ, nil).Gate(context.Background(), epic, "missing")
	if !errors.Is(err, gates.ErrUnknown) {
		t.Fatalf("Gate(missing) = %v, want an error wrapping gates.ErrUnknown", err)
	}
}

func TestResolverGateRefusesAgentGate(t *testing.T) {
	t.Parallel()
	review := store.EpicGate{Name: "review", Agent: "reviewer", Limit: 60, Must: []string{"the diff is correct"}}
	epic, environ := scratchEpic(t, review)
	err := NewResolver(environ, nil).Gate(context.Background(), epic, "review")
	const want = `gate "review" is an agent gate, not a command gate`
	if err == nil || err.Error() != want {
		t.Fatalf("Gate(review) = %v, want %q", err, want)
	}
}

func TestResolverGateNamesEpicGateThatFailsDefine(t *testing.T) {
	t.Parallel()
	bad := store.EpicGate{Name: "Check", Argv: []string{"/opt/tools/run"}, Limit: 60}
	epic, environ := scratchEpic(t, bad)
	err := NewResolver(environ, nil).Gate(context.Background(), epic, "check")
	if err == nil || !strings.Contains(err.Error(), `gate "Check"`) {
		t.Fatalf("Gate(check) = %v, want an error naming the epic gate %q", err, "Check")
	}
}

func TestResolverJudgeResolvesDefinedRole(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	environ = withRoles(t, environ, "implementer")
	if err := NewResolver(environ, nil).Judge(t.Context(), epic, "implementer"); err != nil {
		t.Fatalf("Judge(implementer) = %v, want nil", err)
	}
}

func TestResolverJudgeEndsWithTheCheckContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	resolve := NewResolver(withRoles(t, nil, "reviewer"), nil)
	if err := resolve.Judge(ctx, store.ChangeRow{}, "reviewer"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Judge(reviewer) = %v, want an error wrapping context.Canceled", err)
	}
}

func TestResolverJudgeIgnoresAgentFiles(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	writeScratchFile(t, filepath.Join(epic.Repository, ".claude", "agents", "reviewer.md"), agentDefinition("reviewer"))
	environ = withRoles(t, environ, "implementer")
	err := NewResolver(environ, nil).Judge(t.Context(), epic, "reviewer")
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(reviewer) = %v, want an error wrapping roles.ErrNoRole: an agent file defines no role", err)
	}
}

func TestResolverJudgeUnknownWrapsErrNoRole(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	environ = withRoles(t, environ, "implementer")
	err := NewResolver(environ, nil).Judge(t.Context(), epic, "nobody")
	if !errors.Is(err, roles.ErrNoRole) {
		t.Fatalf("Judge(nobody) = %v, want an error wrapping roles.ErrNoRole", err)
	}
}

func TestResolverJudgeReadsNoAgentFileThroughEpicHost(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	epic.Host = "remote"
	writeScratchFile(t, filepath.Join(epic.Repository, ".claude", "agents", "reviewer.md"), agentDefinition("reviewer"))
	environ = withRoles(t, environ, "reviewer")
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	hosts := hostexec.Map{"remote": recorder}
	if err := NewResolver(environ, hosts).Judge(t.Context(), epic, "reviewer"); err != nil {
		t.Fatalf("Judge(reviewer) = %v, want nil", err)
	}
	if calls := recorder.Calls(); len(calls) != 0 {
		t.Fatalf("Judge(reviewer) made host calls %+v, want none: the role file is read on this machine", calls)
	}
}

func TestResolverJudgeUnknownHostWrapsErrUnknownHost(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	epic.Host = "missing"
	environ = withRoles(t, environ, "implementer")
	err := NewResolver(environ, hostexec.Map{}).Judge(t.Context(), epic, "implementer")
	if !errors.Is(err, hostexec.ErrUnknownHost) {
		t.Fatalf("Judge(implementer) = %v, want an error wrapping hostexec.ErrUnknownHost", err)
	}
}

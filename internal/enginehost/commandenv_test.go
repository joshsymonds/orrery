package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// commandEnvProjectWith returns a project file whose release declares env as the TOML array text given, and one step.
func commandEnvProjectWith(env string) string {
	return "[release]\nthen = \"Synthetic release line.\"\n\n[release.commands]\nenv = " + env +
		"\n\n[[release.steps]]\nstep = \"Synthetic step.\"\nundo = \"Synthetic undo.\"\n"
}

// commandEnvBareProject is a project file whose release declares no env: it has one step and no commands table.
const commandEnvBareProject = `[release]
then = "Synthetic release line."

[[release.steps]]
step = "Synthetic step."
undo = "Synthetic undo."
`

// commandEnvRepo returns a repository under t.TempDir() whose HEAD commits project as .orrery/project.toml.
func commandEnvRepo(t *testing.T, project string) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	stepGitTestCommit(t, repo, map[string]string{projectFileRel: project})
	return repo
}

// TestCommandEnvDeclaredRunsEnvThenArgv: with an env declared, a bare program in argv is accepted, and the run is env
// followed by argv word for word, so a word with spaces and a literal $HOME stays one unexpanded word. The repository
// is the top of the work tree, also when the directory is inside it.
func TestCommandEnvDeclaredRunsEnvThenArgv(t *testing.T) {
	t.Parallel()
	repo := commandEnvRepo(t, commandEnvProjectWith(`["scripts/in-devenv", "-c"]`))
	sub := filepath.Join(repo, "internal")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	argv := []string{"just", "check-changed", "two words", "$HOME"}
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), sub, argv)
	if err != nil {
		t.Fatalf("commandArgv error = %v, want nil", err)
	}
	want := []string{"scripts/in-devenv", "-c", "just", "check-changed", "two words", "$HOME"}
	if !slices.Equal(run, want) {
		t.Errorf("commandArgv run = %q, want %q", run, want)
	}
	top, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if repository != top {
		t.Errorf("commandArgv repository = %q, want the work tree's top %q", repository, top)
	}
}

// TestCommandEnvUndeclaredRefusesBareName: with no env declared, a bare program in argv is refused, and the refusal
// says what argv[0] may be and how to declare env in the project file.
func TestCommandEnvUndeclaredRefusesBareName(t *testing.T) {
	t.Parallel()
	repo := commandEnvRepo(t, commandEnvBareProject)
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, []string{"go", "test", "./..."})
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("commandArgv error = %v, want one matching ErrCommandRefused", err)
	}
	for _, text := range []string{"nothing started", "submit again", `argv[0] "go"`, "a path", "[release.commands] env", ".orrery/project.toml"} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("refusal %q does not contain %q", err, text)
		}
	}
	if run != nil || repository != "" {
		t.Errorf("commandArgv on a refusal = %q, %q, want nil and empty", run, repository)
	}
}

// TestCommandEnvUndeclaredAcceptsPath: with no env declared, a path in argv[0] is accepted, and the run is argv as it
// is.
func TestCommandEnvUndeclaredAcceptsPath(t *testing.T) {
	t.Parallel()
	repo := commandEnvRepo(t, commandEnvBareProject)
	argv := []string{"./scripts/x", "one"}
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, argv)
	if err != nil {
		t.Fatalf("commandArgv error = %v, want nil", err)
	}
	if !slices.Equal(run, argv) {
		t.Errorf("commandArgv run = %q, want %q", run, argv)
	}
	if repository == "" {
		t.Error("commandArgv repository is empty, want the work tree's top")
	}
}

// TestCommandEnvBadEnvFirstWordRefused: a declared env whose first word is a bare name is refused, naming
// release.commands.env, whatever argv holds.
func TestCommandEnvBadEnvFirstWordRefused(t *testing.T) {
	t.Parallel()
	repo := commandEnvRepo(t, commandEnvProjectWith(`["just", "-c"]`))
	run, repository, err := commandArgv(t.Context(), hostexec.NewLocal(), repo, []string{"./scripts/x"})
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("commandArgv error = %v, want one matching ErrCommandRefused", err)
	}
	if !strings.Contains(err.Error(), "release.commands.env") {
		t.Errorf("refusal %q does not name release.commands.env", err)
	}
	if run != nil || repository != "" {
		t.Errorf("commandArgv on a refusal = %q, %q, want nil and empty", run, repository)
	}
}

// TestCommandEnvOutsideWorkTreeReadsNoProject: a directory outside a git work tree has no project, so a project file
// in it is not read: its declared env does not apply, and the repository is "".
func TestCommandEnvOutsideWorkTreeReadsNoProject(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stepGitTestWrite(t, dir, projectFileRel, commandEnvProjectWith(`["scripts/in-devenv", "-c"]`))
	host := hostexec.NewLocal()

	run, repository, err := commandArgv(t.Context(), host, dir, []string{"just", "check-changed"})
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("commandArgv of a bare name = %q, %v, want a refusal: no project is read outside a work tree",
			run, err)
	}
	if repository != "" {
		t.Errorf("commandArgv repository = %q, want empty outside a work tree", repository)
	}

	argv := []string{"./scripts/x", "one"}
	run, repository, err = commandArgv(t.Context(), host, dir, argv)
	if err != nil {
		t.Fatalf("commandArgv error = %v, want nil", err)
	}
	if !slices.Equal(run, argv) || repository != "" {
		t.Errorf("commandArgv = %q, %q, want %q and empty", run, repository, argv)
	}
}

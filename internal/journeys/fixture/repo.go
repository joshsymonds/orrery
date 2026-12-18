package fixture

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// The synthetic project's identity and first content.
const (
	gitName  = "Journey Owner"
	gitEmail = ownerLogin
	readme   = "# Journey project\n\nA synthetic project for Orrery's private journeys.\n"
)

// initRepo builds the world's synthetic project under root: a private bare origin, origin.git, and a checkout, project,
// whose main holds one commit pushed to origin and tracks it. Git runs with only the synthetic identity, no system or
// global config and no template, and takes nothing from inherited but its PATH, so no inherited hook, identity, template
// or signing applies. It refuses to build over anything at either path, and removes what it made when a step fails.
func initRepo(
	ctx context.Context,
	root string,
	inherited []string,
	files map[string]string,
) (project, origin string, err error) {
	project, origin = filepath.Join(root, "project"), filepath.Join(root, "origin.git")
	for _, path := range []string{project, origin} {
		_, statErr := os.Lstat(path)
		switch {
		case statErr == nil:
			return "", "", fmt.Errorf("fixture: %s already exists", path)
		case !errors.Is(statErr, fs.ErrNotExist):
			return "", "", fmt.Errorf("fixture: inspect %s: %w", path, statErr)
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(project), os.RemoveAll(origin))
			project, origin = "", ""
		}
	}()
	git := &hostexec.Local{Environ: []string{
		"HOME=" + root, "PATH=" + envValue(inherited, "PATH"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	}}
	run := func(dir string, args ...string) error {
		if _, runErr := git.Git(ctx, hostexec.GitCall{Dir: dir, Args: args}); runErr != nil {
			return fmt.Errorf("fixture: build synthetic repository: %w", runErr)
		}
		return nil
	}
	for _, args := range [][]string{
		{"init", "--bare", "--template=", "--initial-branch=main", origin},
		{"init", "--template=", "--initial-branch=main", project},
	} {
		if runErr := run(root, args...); runErr != nil {
			return project, origin, runErr
		}
	}
	if projectErr := writeProject(project, files); projectErr != nil {
		return project, origin, projectErr
	}
	if err = os.WriteFile(filepath.Join(project, "README.md"), []byte(readme), 0o600); err != nil {
		return project, origin, fmt.Errorf("fixture: write synthetic project: %w", err)
	}
	for _, args := range [][]string{
		{"config", "user.name", gitName},
		{"config", "user.email", gitEmail},
		{"add", "."},
		{"commit", "-m", "Start the synthetic project"},
		{"remote", "add", "origin", origin},
		{"push", "--set-upstream", "origin", "main"},
	} {
		if runErr := run(project, args...); runErr != nil {
			return project, origin, runErr
		}
	}
	return project, origin, nil
}

func writeProject(root string, files map[string]string) error {
	for name, contents := range files {
		if !fs.ValidPath(name) || name == "." || slices.Contains(strings.Split(name, "/"), ".git") {
			return errors.New("invalid project path")
		}
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return fmt.Errorf("project directory: %w", err)
		}
		mode := fs.FileMode(privateFile)
		if strings.HasPrefix(contents, "#!") {
			mode = 0o700
		}
		if err := writePrivate(path, []byte(contents), mode); err != nil {
			return err
		}
	}
	return nil
}

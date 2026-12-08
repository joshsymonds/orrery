package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ReadProjectBlueprints returns the blueprint capture commands that the project of repo declares at commit
// (gates.ParseBlueprints), read from the commit through host and never the working tree, as ReadProjectMigrations does.
// A commit with no project file declares none, and a nil slice comes back with a nil error. It returns an error when the
// commit does not resolve or the file's blueprints table does not parse.
func ReadProjectBlueprints(ctx context.Context, host hostexec.Host, repo, commit string) ([]gates.Blueprint, error) {
	resolved, err := stepGitResolve(ctx, host, repo, commit)
	if err != nil {
		return nil, fmt.Errorf("resolve commit: %w", err)
	}
	data, found, err := baseReader(ctx, host, repo, resolved)(projectFileRel)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	blueprints, err := gates.ParseBlueprints(projectFileRel, data)
	if err != nil {
		return nil, fmt.Errorf("parse project blueprints: %w", err)
	}
	return blueprints, nil
}

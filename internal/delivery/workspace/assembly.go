package workspace

import (
	"context"
	"fmt"
)

// Input identifies the paths supplied by one contributor. Other paths
// inherited from an earlier assembly can change through another input.
type Input struct {
	Commit string
	Owned  []string
}

// VerifyAssembly checks an exact retained head assembled from retained inputs.
// Importing another contribution grants no right to edit its paths, even in a
// commit undone before submission. A merge picking an older parent for a
// foreign path is also an edit, even though combined diff omits it.
func VerifyAssembly(ctx context.Context, repo, base, head string, owned []string, inputs []Input) error {
	rangeArgs := []string{"rev-list", base + ".." + head}
	for _, input := range inputs {
		if _, err := exactCommit(ctx, repo, input.Commit); err != nil {
			return err
		}
		rangeArgs = append(rangeArgs, "^"+input.Commit)
		if err := preserved(ctx, repo, head, input, owned); err != nil {
			return err
		}
	}
	commits, err := git(ctx, repo, nil, rangeArgs...)
	if err != nil {
		return fmt.Errorf("list assembled commits: %w", err)
	}
	each, err := git(
		ctx,
		repo,
		[]byte(commits),
		"diff-tree",
		"-r",
		"-z",
		"--name-only",
		"--no-renames",
		"--ignore-submodules=none",
		"--stdin",
		"--root",
		"-c",
		"--no-commit-id",
	)
	if err != nil {
		return fmt.Errorf("list assembled paths: %w", err)
	}
	if extra := unowned(records(each), owned); len(extra) > 0 {
		return fmt.Errorf("%w: integrating commits changed %s", ErrScope, listPaths(extra))
	}
	return nil
}

func preserved(ctx context.Context, repo, head string, input Input, owned []string) error {
	edits, err := git(
		ctx,
		repo,
		nil,
		"diff-tree",
		"-r",
		"-z",
		"--name-only",
		"--no-renames",
		"--ignore-submodules=none",
		input.Commit,
		head,
	)
	if err != nil {
		return fmt.Errorf("compare imported contribution: %w", err)
	}
	for _, path := range unowned(records(edits), owned) {
		if len(unowned([]string{path}, input.Owned)) == 0 {
			return fmt.Errorf("%w: assembly changed imported %q", ErrScope, path)
		}
	}
	return nil
}

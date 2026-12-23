package workspace

import (
	"context"
	"fmt"
	"slices"
)

// VerifyAssembly checks an exact retained head assembled from retained inputs.
// Importing another contribution grants no right to edit its paths, even in a
// commit undone before submission. A merge picking an older parent for a
// foreign path is also an edit, even though combined diff omits it.
func VerifyAssembly(ctx context.Context, repo, base, head string, owned, inputs []string) error {
	rangeArgs := []string{"rev-list", base + ".." + head}
	for _, input := range inputs {
		if _, err := exactCommit(ctx, repo, input); err != nil {
			return err
		}
		rangeArgs = append(rangeArgs, "^"+input)
		if err := preserved(ctx, repo, base, head, input, owned); err != nil {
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

func preserved(ctx context.Context, repo, base, head, input string, owned []string) error {
	names := []string{"diff-tree", "-r", "-z", "--name-only", "--no-renames", "--ignore-submodules=none", input}
	imported, err := git(ctx, repo, nil, append(slices.Clone(names), base)...)
	if err != nil {
		return fmt.Errorf("read imported contribution: %w", err)
	}
	edits, err := git(ctx, repo, nil, append(names, head)...)
	if err != nil {
		return fmt.Errorf("compare imported contribution: %w", err)
	}
	changed := map[string]bool{}
	for _, path := range records(edits) {
		changed[path] = true
	}
	for _, path := range unowned(records(imported), owned) {
		if changed[path] {
			return fmt.Errorf("%w: assembly changed imported %q", ErrScope, path)
		}
	}
	return nil
}

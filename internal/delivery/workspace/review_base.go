package workspace

import (
	"context"
	"slices"
	"strings"
)

// MergedBase narrows Review only for a verified side merge from the integration
// branch. A shared ancestor alone could be work that the branch picked up.
func MergedBase(ctx context.Context, repo, branch, agreed, head string, inputs []string) string {
	if !strings.HasPrefix(branch, "refs/heads/") && !strings.HasPrefix(branch, "refs/remotes/") {
		return agreed
	}
	tip, err := git(ctx, repo, nil, "show-ref", "--verify", "--hash", branch)
	if err != nil {
		return agreed
	}
	tip = strings.TrimSpace(tip)
	common, err := git(ctx, repo, nil, "merge-base", "--all", head, tip)
	upstream := strings.TrimSpace(common)
	if err != nil || upstream == agreed || upstream == head || strings.Contains(upstream, "\n") {
		return agreed
	}
	if ok, e := isAncestor(ctx, repo, agreed, upstream); e != nil || !ok {
		return agreed
	}
	for _, input := range inputs {
		if ok, e := isAncestor(ctx, repo, input, upstream); e != nil || ok {
			return agreed
		}
	}
	if !sideMerge(ctx, repo, agreed, upstream, head, tip) || masksResolution(ctx, repo, agreed, upstream, head) {
		return agreed
	}
	return upstream
}

// Walk successive imports back to agreement. Each must be on the integration
// branch's first-parent history and a second parent on the Candidate's.
func sideMerge(ctx context.Context, repo, agreed, upstream, head, tip string) bool {
	mainline, err := git(ctx, repo, nil, "rev-list", "--first-parent", agreed+".."+tip)
	if err != nil {
		return false
	}
	merges, err := git(ctx, repo, nil, "rev-list", "--first-parent", "--merges", "--parents", agreed+".."+head)
	if err != nil {
		return false
	}
	for line := range strings.Lines(merges) {
		const mergeFields = 3 // merge ID followed by both parents
		fields := strings.Fields(line)
		if len(fields) != mergeFields || fields[2] != upstream || fields[1] == agreed {
			continue
		}
		if !strings.Contains(mainline, upstream+"\n") {
			return false
		}
		fork, e := git(ctx, repo, nil, "merge-base", "--all", fields[1], upstream)
		if e != nil {
			return false
		}
		upstream = strings.TrimSpace(fork)
		if upstream == agreed {
			return true
		}
	}
	return false
}

// Taking the upstream version of a path edited by the Candidate can itself
// be a resolution. Comparing only against upstream would hide it entirely.
func masksResolution(ctx context.Context, repo, agreed, upstream, head string) bool {
	touched, err := touchedPaths(ctx, repo, upstream, head)
	if err != nil {
		return true
	}
	changed := func(rev string) ([]string, error) {
		out, e := git(ctx, repo, nil, "diff-tree", "-r", "-z", "--name-only", "--no-renames",
			"--ignore-submodules=none", upstream, rev)
		return records(out), e
	}
	imported, err := changed(agreed)
	if err != nil {
		return true
	}
	delta, err := changed(head)
	if err != nil {
		return true
	}
	slices.Sort(delta)
	for _, name := range imported {
		_, edited := slices.BinarySearch(touched, name)
		_, visible := slices.BinarySearch(delta, name)
		if edited && !visible {
			return true
		}
	}
	return false
}

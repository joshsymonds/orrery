package compose

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// OverlayInventory describes the three immutable revisions inspected on the execution host.
type OverlayInventory struct {
	Base, Candidate, Commit       string
	BaseTree, CandidateTree, Tree string
	Requested                     []string
	Entries                       []OverlayEntry
	Diff                          string
}

// OverlayEntry includes unexpected changes and requests that changed nothing.
type OverlayEntry struct {
	Path, Operation         string
	Base, Candidate, Actual TreeEntry
}

// TreeEntry is zero for absence. Object is the repository-native object ID.
type TreeEntry struct {
	Mode, Object, SHA256 string
}

type inventoryReader struct {
	host hostexec.Host
	repo string
}

func (reader inventoryReader) revision(ctx context.Context, ref string) (string, string, error) {
	id, err := resolveCommit(ctx, reader.host, reader.repo, ref)
	if err != nil {
		return "", "", err
	}
	tree, err := runGit(ctx, reader.host, reader.repo, nil, nil, "rev-parse", id+"^{tree}")
	return id, strings.TrimSpace(string(tree)), err
}

// InspectOverlay checks the actual commit, including all changes outside the requested paths.
func InspectOverlay(
	ctx context.Context,
	host hostexec.Host,
	repo, base, candidate, commit string,
	paths []string,
) (OverlayInventory, error) {
	reader := inventoryReader{host, repo}
	var inv OverlayInventory
	var err error
	inv.Base, inv.BaseTree, err = reader.revision(ctx, base)
	if err != nil {
		return inv, err
	}
	inv.Candidate, inv.CandidateTree, err = reader.revision(ctx, candidate)
	if err != nil {
		return inv, err
	}
	inv.Commit, inv.Tree, err = reader.revision(ctx, commit)
	if err != nil {
		return inv, err
	}
	inv.Requested = slices.Clone(paths)
	changes, err := runGit(
		ctx,
		host,
		repo,
		nil,
		nil,
		"diff",
		"--no-renames",
		"--name-only",
		"-z",
		inv.Base,
		inv.Commit,
		"--",
	)
	if err != nil {
		return inv, err
	}
	names := append(slices.Clone(paths), splitNUL(changes)...)
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		entry, readErr := reader.entry(ctx, &inv, name)
		if readErr != nil {
			return inv, readErr
		}
		inv.Entries = append(inv.Entries, entry)
	}
	diff, err := runGit(ctx, host, repo, nil, nil, "diff", "--no-ext-diff", "--no-textconv", inv.Base, inv.Commit, "--")
	inv.Diff = string(diff)
	return inv, err
}

func (reader inventoryReader) entry(ctx context.Context, inv *OverlayInventory, name string) (OverlayEntry, error) {
	entry := OverlayEntry{Path: name}
	for _, side := range []struct {
		id  string
		dst *TreeEntry
	}{{inv.Base, &entry.Base}, {inv.Candidate, &entry.Candidate}, {inv.Commit, &entry.Actual}} {
		listing, err := runGit(
			ctx,
			reader.host,
			reader.repo,
			[]string{"GIT_LITERAL_PATHSPECS=1"},
			nil,
			"ls-tree",
			"-z",
			"--full-tree",
			side.id,
			"--",
			name,
		)
		if err != nil {
			return entry, err
		}
		if len(listing) == 0 {
			continue
		}
		meta, path, _ := strings.Cut(strings.TrimSuffix(string(listing), "\x00"), "\t")
		fields := strings.Fields(meta)
		if path != name || len(fields) != 3 || fields[1] != "blob" {
			return entry, fmt.Errorf("expected literal blob %q at %s", name, side.id)
		}
		data, err := runGit(ctx, reader.host, reader.repo, nil, nil, "cat-file", "blob", fields[2])
		if err != nil {
			return entry, err
		}
		*side.dst = TreeEntry{fields[0], fields[2], fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	switch {
	case !slices.Contains(inv.Requested, name):
		entry.Operation = "extraneous"
	case entry.Actual != entry.Candidate:
		entry.Operation = "mismatch"
	case entry.Actual.Object == "" && entry.Base.Object == "":
		entry.Operation = "absent"
	case entry.Actual == entry.Base:
		entry.Operation = "unchanged"
	case entry.Actual.Object == "":
		entry.Operation = "deleted"
	case entry.Base.Object == "":
		entry.Operation = "added"
	default:
		entry.Operation = "changed"
	}
	return entry, nil
}

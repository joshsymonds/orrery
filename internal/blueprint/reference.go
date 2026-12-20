package blueprint

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const (
	noReplaceObjects = "--no-replace-objects"
	noLazyFetch      = "--no-lazy-fetch"
)

// VerifyReferences validates the agreement's Blueprints and checks that every pin is available
// on the agreement host. Only object metadata crosses the host boundary during ingestion.
func VerifyReferences(ctx context.Context, host hostexec.Host, contract *v1.EpicContract) error {
	if err := Validate(contract); err != nil {
		return err
	}
	for i, b := range contract.GetBlueprints() {
		for j, ref := range b.GetReferences() {
			if _, err := referenceBlob(ctx, host, contract.GetRepository(), ref, 0); err != nil {
				return fmt.Errorf("blueprints[%d].references[%d]: %w", i, j, err)
			}
		}
	}
	return nil
}

// KeepReferences rechecks the accepted files and roots their commits in the
// agreement repository. Share a ref across versions and agreements using the
// same commit. Only verified full object IDs enter the update-ref transaction.
func KeepReferences(ctx context.Context, host hostexec.Host, contract *v1.EpicContract) error {
	if err := VerifyReferences(ctx, host, contract); err != nil {
		return err
	}
	var updates strings.Builder
	seen := make(map[string]bool)
	for _, b := range contract.GetBlueprints() {
		for _, ref := range b.GetReferences() {
			commit := ref.GetCommit()
			if !seen[commit] {
				seen[commit] = true
				fmt.Fprintf(&updates, "update refs/orrery/blueprints/%s %s\n", commit, commit)
			}
		}
	}
	if updates.Len() == 0 {
		return nil
	}
	// Neither invoke repository hooks nor follow a symbolic ref outside the keep namespace.
	_, err := host.Git(ctx, hostexec.GitCall{
		Dir: contract.GetRepository(),
		Args: []string{noReplaceObjects, noLazyFetch, "-c", "core.hooksPath=/dev/null",
			"update-ref", "--no-deref", "--stdin"},
		Stdin: []byte(updates.String()),
	})
	if err != nil {
		return fmt.Errorf("keep Blueprint commits in %s: %w", contract.GetRepository(), err)
	}
	return nil
}

// ReadReference returns the raw file at a zero-based reference index in a particular agreement version.
// The caller supplies that version. Neither the repository nor the Git path comes from the selector.
func ReadReference(
	ctx context.Context, host hostexec.Host, contract *v1.EpicContract, id string, index int, maxBytes int64,
) ([]byte, error) {
	if err := Validate(contract); err != nil {
		return nil, err
	}
	for _, b := range contract.GetBlueprints() {
		if b.GetId() != id {
			continue
		}
		if index < 0 || index >= len(b.GetReferences()) {
			return nil, fmt.Errorf("blueprint %q has no reference at index %d", id, index)
		}
		repo := contract.GetRepository()
		blob, err := referenceBlob(ctx, host, repo, b.GetReferences()[index], maxBytes)
		if err != nil {
			return nil, err
		}
		data, err := host.Git(ctx, hostexec.GitCall{
			Dir: repo, Args: []string{noReplaceObjects, noLazyFetch, "cat-file", "blob", blob},
		})
		if err != nil {
			return nil, fmt.Errorf("read blueprint %q reference %d: %w", id, index, err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("unknown blueprint %q", id)
}

// Query the commit and its literal tree entry together. Checking the resolved name also rejects
// an abbreviated SHA-256 or a ref masquerading as an object ID. Never follow links or run filters.
func referenceBlob(
	ctx context.Context,
	host hostexec.Host,
	repo string,
	ref *v1.EvidenceSource,
	maxBytes int64,
) (string, error) {
	if repo == "" {
		return "", fmt.Errorf("missing agreement repository")
	}
	commit, path := ref.GetCommit(), ref.GetPath()
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir: repo,
		Args: []string{noReplaceObjects, noLazyFetch, "cat-file",
			"--batch-check=%(objectname) %(objecttype) %(objectmode)|%(objectsize)"},
		Stdin: []byte(commit + "\n" + commit + ":" + path + "\n"),
	})
	if err != nil {
		return "", fmt.Errorf("inspect %s:%s: %w", commit, path, err)
	}
	head, entry, _ := strings.Cut(string(out), "\n")
	if !strings.HasPrefix(head, commit+" commit ") {
		return "", fmt.Errorf("%s is not an available commit in %s", commit, repo)
	}
	blob, kind, _ := strings.Cut(strings.TrimSuffix(entry, "\n"), " ")
	kind, rawSize, _ := strings.Cut(kind, "|")
	if !commitID.MatchString(blob) || (kind != "blob 100644" && kind != "blob 100755") {
		return "", fmt.Errorf("%s:%s is missing or is not a regular file", commit, path)
	}
	size, err := strconv.ParseInt(rawSize, 10, 64)
	if err != nil || size < 0 {
		return "", fmt.Errorf("invalid size for %s", path)
	}
	if maxBytes > 0 && size > maxBytes {
		return "", fmt.Errorf(
			"%s exceeds the inline file limit. Use orrery blueprint extract on the pinned package",
			path,
		)
	}
	return blob, nil
}

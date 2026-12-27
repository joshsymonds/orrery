package guidance

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Propose returns the complete text of a proposed guide as a patch against revision, and the links in it that name
// nothing there. It applies nothing, so somebody with write access can review the patch first.
func Propose(ctx context.Context, repo, revision, name, proposed string) (*v1.GuideProposal, error) {
	name = cmp.Or(name, Guide)
	if !local(name) {
		return nil, fmt.Errorf("%q is not a path in the repository", name)
	}
	files, err := workspace.Tracked(ctx, repo, revision)
	if err != nil {
		return nil, errors.Join(err)
	}
	if !strings.HasSuffix(proposed, "\n") {
		proposed += "\n"
	}
	var before *string
	if blob := files[name]; blob != "" {
		current, readErr := workspace.Blob(ctx, repo, blob)
		if readErr != nil {
			return nil, errors.Join(readErr)
		}
		before = &current
	}
	// The guide can be a link. The patch then changes the file that it reaches.
	file, err := workspace.Reached(ctx, repo, revision, name)
	if err != nil {
		return nil, errors.Join(err)
	}
	out := &v1.GuideProposal{Path: file, Revision: revision}
	if out.Patch, err = workspace.Patch(ctx, file, before, proposed); err != nil {
		return nil, errors.Join(err)
	}
	at := tree{revision: revision, files: files}
	for _, target := range Links(name, proposed) {
		if files[target] == "" && !at.holds(target) {
			out.Unresolved = append(out.Unresolved, target)
		}
	}
	return out, nil
}

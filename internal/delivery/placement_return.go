package delivery

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

func (s *state) remote(i *v1.Invocation) bool {
	return i.Host != "" && i.Host != s.controller.host
}

func (s *state) roleLocation(i *v1.Invocation) (portable.Location, error) {
	c := s.controller
	if i.Workspace == "" || i.Workspace != c.roleDir(s, i) {
		return portable.Location{}, errors.New("unexpected role workspace")
	}
	h, err := c.placementFiles(i.Host)
	return portable.Location{Host: h, Dir: i.Workspace}, err
}

// Transfer once at the return boundary. Never seal an execution on a
// transient transfer failure. Reconciliation can import the same commit.
func (s *state) importHead(ctx context.Context, i *v1.Invocation, repo string) (string, error) {
	if err := s.controller.checkRoleSource(ctx, s); err != nil {
		return "", err
	}
	from, err := s.roleLocation(i)
	if err != nil {
		return "", err
	}
	ctx, cancel := s.controller.steps.DeliveryContext(ctx, i.Host)
	defer cancel()
	head, dirty, err := roleHead(ctx, from)
	if err != nil {
		return "", err
	}
	if err = portable.Retain(ctx, from, localSource(repo), head); err != nil {
		return "", fmt.Errorf("retain role work: %w", err)
	}
	i.Uncommitted = dirty
	return head, nil
}

func (s *state) committed(
	ctx context.Context,
	i *v1.Invocation,
	repo, base string,
	paths []string,
) (workspace.Revision, error) {
	if !s.remote(i) {
		rev, err := workspace.RetainCommitted(ctx, repo, i.Workspace, base, paths)
		return rev, errors.Join(err)
	}
	head, err := s.importHead(ctx, i, repo)
	if err != nil {
		return workspace.Revision{}, err
	}
	rev, err := workspace.ArchiveCommit(ctx, repo, head, base, paths)
	if err != nil {
		return workspace.Revision{}, fmt.Errorf("check contribution: %w", err)
	}
	return rev, nil
}

func (s *state) archiveAt(
	ctx context.Context,
	i *v1.Invocation,
	repo, base, head string,
	paths []string,
) (workspace.Revision, error) {
	if head == "" {
		rev, err := workspace.Archive(ctx, repo, i.Workspace, base, paths)
		return rev, errors.Join(err)
	}
	rev, err := workspace.ArchiveCommit(ctx, repo, head, base, paths)
	return rev, errors.Join(err)
}

var errImport = errors.New("pending remote work transfer")

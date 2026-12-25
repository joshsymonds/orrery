package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

// A remote checkout and its independent copy belong to one invocation.
// Never force-remove a changed checkout or erase an unrelated repository.
func (c *Controller) releaseRemote(ctx context.Context, host, dir, base, retained string) {
	if filepath.Dir(dir) != c.root {
		return
	}
	if err := c.removeRemote(ctx, host, dir, base, retained); err != nil && ctx.Err() == nil {
		c.log.InfoContext(ctx, "kept remote delivery worktree", "host", host, "directory", dir, "reason", err)
	}
}

func (c *Controller) removeRemote(ctx context.Context, host, dir, base, retained string) error {
	h, err := c.placementFiles(host)
	if err != nil {
		return err
	}
	ctx, cancel := c.steps.DeliveryContext(ctx, host)
	defer cancel()
	l := portable.Location{Host: h, Dir: dir}
	head, dirty, err := roleHead(ctx, l)
	if err != nil {
		return err
	}
	if dirty || head != base && head != retained {
		return errors.New("unretained role work")
	}
	source := portable.Location{Host: h, Dir: dir + "-source"}
	marker, err := h.ReadRooted(ctx, source.Dir, ".git/orrery-copy")
	if err != nil || !strings.HasPrefix(string(marker), base+" ") {
		return errors.New("unrecognized role source")
	}
	if _, err = roleCommand(ctx, source, "worktree", "remove", dir); err != nil {
		return err
	}
	return discardSource(ctx, source, base)
}

func discardSource(ctx context.Context, source portable.Location, base string) error {
	value, err := roleCommand(ctx, source, "rev-parse", "HEAD")
	if err != nil || value != base {
		return errors.New("changed source HEAD")
	}
	status, err := roleCommand(ctx, source, "status", "--porcelain", "--ignored")
	if err != nil || status != "" {
		return errors.New("changed source checkout")
	}
	list, err := roleCommand(ctx, source, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(list, "worktree ") != 1 {
		return errors.New("other worktrees present")
	}
	refs, err := roleCommand(ctx, source, "for-each-ref", "--format=%(refname)")
	if err != nil {
		return err
	}
	for ref := range strings.SplitSeq(refs, "\n") {
		if ref != "" && !strings.HasPrefix(ref, "refs/orrery/retained/") {
			return errors.New("additional references present")
		}
	}
	if err = source.Host.RemoveAll(ctx, source.Dir); err != nil {
		return fmt.Errorf("remove role source: %w", err)
	}
	return nil
}

func (c *Controller) releasePreparation(ctx context.Context, s *state, i *v1.Invocation, a *v1.CommandAttempt) {
	c.cleanRole(ctx, s, i)
	if a.Host != "" && a.Host != c.host {
		c.releaseRemote(ctx, a.Host, c.preparedDir(a), i.Base, "")
	} else {
		c.cleanup(ctx, s.agreement().Repository, c.preparedDir(a))
	}
	i.EnvironmentVersion = ""
}

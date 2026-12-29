package delivery

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

// A private remote checkout and its independent copy belong to one invocation.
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
	if failure := discardSource(ctx, source, base); failure != nil {
		return failure
	}
	return c.forgetRole(host, dir)
}

// Only retire the association after successful removal. A retained tree
// (including a snapshot with other readers) still needs its identity.
func (c *Controller) forgetRole(host, dir string) error {
	path := c.roleRecord(host, dir)
	var copied copiedRole
	if err := readPrivate(path, &copied); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	id := &wire.CheckoutIdentity{CommonId: copied.Common, AdminId: copied.Admin}
	mapping := profilePath(c.root, "mapped-"+checkoutVersion(host, id))
	var bound mappedSource
	err := readPrivate(mapping, &bound)
	if err == nil && bound.Workspace == dir {
		err = os.Remove(mapping)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove checkout mapping: %w", err)
	}
	if err = os.Remove(path); err != nil {
		return fmt.Errorf("remove checkout record: %w", err)
	}
	return nil
}

func cleanSource(ctx context.Context, source portable.Location, base string) error {
	marker, err := source.Host.ReadRooted(ctx, source.Dir, ".git/orrery-copy")
	if err != nil || !strings.HasPrefix(string(marker), base+" ") {
		return errors.New("unrecognized role source")
	}
	value, err := roleCommand(ctx, source, "rev-parse", "HEAD")
	if err != nil || value != base {
		return errors.New("changed source HEAD")
	}
	status, err := roleCommand(ctx, source, "status", "--porcelain", "--untracked-files=all", "--ignored")
	if err != nil || status != "" {
		return errors.New("changed source checkout")
	}
	return nil
}

func discardSource(ctx context.Context, source portable.Location, base string) error {
	if err := cleanSource(ctx, source, base); err != nil {
		return err
	}
	list, err := roleCommand(ctx, source, "worktree", "list", "--porcelain")
	if err != nil || strings.Count(list, "worktree ") != 1 {
		return errors.New("other worktrees present")
	}
	if failure := checkSourceRefs(ctx, source); failure != nil {
		return failure
	}
	if err = source.Host.RemoveAll(ctx, source.Dir); err != nil {
		return fmt.Errorf("remove role source: %w", err)
	}
	return nil
}

func checkSourceRefs(ctx context.Context, source portable.Location) error {
	// The transfer installs the original reachable tags, including annotated tag objects.
	// Any other ref outside the retained namespace could represent local work.
	tags, err := source.Host.ReadRooted(ctx, source.Dir, ".git/orrery-tags")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read copied tags: %w", err)
	}
	refs, err := roleCommand(
		ctx,
		source,
		"for-each-ref",
		"--sort=refname",
		"--exclude=refs/orrery/retained/*",
		"--format=create %(refname) %(objectname)",
	)
	if err != nil {
		return err
	}
	if refs != strings.TrimSuffix(string(tags), "\n") {
		return errors.New("changed source references")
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

package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/portable"
)

func (s *state) observeHost(i *v1.Invocation, name string) {
	i.Host = name
	if p := s.Placement; p != nil {
		p.ObservedHost = name
		p.Status = "started"
	}
}

func localSource(repo string) portable.Location {
	return portable.Location{Host: hostexec.NewLocal(), Dir: repo}
}

func roleCommand(ctx context.Context, l portable.Location, args ...string) (string, error) {
	out, err := l.Host.Git(
		ctx,
		hostexec.GitCall{
			Dir: l.Dir,
			Args: append(
				[]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"},
				args...),
		},
	)
	if err != nil {
		return "", fmt.Errorf("role checkout: %w", err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (c *Controller) placeRole(ctx context.Context, s *state, i *v1.Invocation, start *enginehost.StepStart) error {
	if err := c.checkRoleSource(ctx, s); err != nil {
		return err
	}
	h, err := c.placementFiles(start.Host)
	if err != nil {
		return err
	}
	ctx, cancel := c.steps.DeliveryContext(ctx, start.Host)
	defer cancel()
	if ctx.Err() != nil {
		return enginehost.ErrHostUnreachable
	}
	dir := c.roleDir(s, i)
	checkout := portable.Location{Host: h, Dir: dir}
	a := s.latestPreparation(i, i.EnvironmentVersion)
	if a == nil && staticReviewer(i) {
		if failure := c.placeSnapshot(ctx, s, i, checkout, start.Host); failure != nil {
			return failure
		}
		start.Workspace, start.PreparedWorktree = dir, dir
		return nil
	}
	source := portable.Location{Host: h, Dir: dir + "-source"}
	if a == nil {
		track := c.trackRole(start.Host, dir, s.Environment)
		if failure := copyRole(ctx, source, s.agreement().Repository, dir, i.Base, track); failure != nil {
			return failure
		}
	} else if a.Host != start.Host || a.Status.Phase != passed {
		return errors.New("preparation belongs to another host or did not pass")
	}
	if failure := c.validateRole(ctx, checkout, start.Host, i.Base, s.Environment, false); failure != nil {
		return failure
	}
	if a != nil {
		if failure := refreshPreparedSource(ctx, source, s.roleRepository(i), i.Base); failure != nil {
			return failure
		}
	}
	start.Workspace = dir
	if start.ReadOnly {
		start.PreparedWorktree = dir
	}
	return c.sendInputs(ctx, s, i, checkout)
}

// A prepared worktree shares refs with a separate source checkout.
// validateRole checked the worktree, so check the source before writing refs.
func refreshPreparedSource(ctx context.Context, source portable.Location, repo, base string) error {
	if err := cleanSource(ctx, source, base); err != nil {
		return err
	}
	return refreshRoleTags(ctx, source, repo, base)
}

func validateRoleHead(ctx context.Context, l portable.Location, base string) error {
	head, dirty, err := roleHead(ctx, l)
	if err != nil {
		return err
	}
	if head != base || dirty {
		return errors.New("role checkout changed before launch")
	}
	return nil
}

func roleHead(ctx context.Context, l portable.Location) (string, bool, error) {
	info, err := roleCommand(
		ctx,
		l,
		"rev-parse",
		"--path-format=absolute",
		"--show-toplevel",
		"--git-common-dir",
		"HEAD",
	)
	if err != nil {
		return "", false, err
	}
	root, err := l.Host.EvalSymlinks(ctx, l.Dir)
	if err != nil {
		return "", false, fmt.Errorf("resolve role checkout: %w", err)
	}
	prefix := root + "\n" + filepath.Join(root+"-source", ".git") + "\n"
	head, ok := strings.CutPrefix(info, prefix)
	if !ok || strings.Contains(head, "\n") {
		return "", false, errors.New("foreign role checkout")
	}
	status, err := roleCommand(ctx, l, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=none")
	return head, status != "", err
}

func (c *Controller) sendInputs(ctx context.Context, s *state, i *v1.Invocation, to portable.Location) error {
	if i.Role != engineer {
		return nil
	}
	ch := s.change(i.Subject.Id)
	if prior := s.invocation(
		ch.PendingReturn,
	); prior != nil && prior.Generation == i.Generation && prior.CommissionVersion == i.CommissionVersion &&
		prior.Revision != i.Base {
		if err := portable.Retain(ctx, localSource(s.agreement().Repository), to, prior.Revision); err != nil {
			return fmt.Errorf("transfer pending contribution: %w", err)
		}
	}
	for _, id := range ch.Commission.Integrates {
		if input := s.change(id); input != nil && input.Generation == i.Generation && input.Revision != "" {
			if err := portable.Retain(ctx, localSource(s.agreement().Repository), to, input.Revision); err != nil {
				return fmt.Errorf("transfer integrated Change: %w", err)
			}
		}
	}
	return s.sendAssignments(ctx, i, ch, to)
}

func copyRole(ctx context.Context, source portable.Location, repo, dir, base string, track roleTracking) error {
	h := source.Host
	if err := portable.CopyTracked(ctx, localSource(repo), source, base, track.source()); err != nil {
		return fmt.Errorf("copy role base: %w", err)
	}
	if _, err := h.Lstat(ctx, dir); errors.Is(err, fs.ErrNotExist) {
		// Identify the new registration at its private staging path, before
		// the public workspace name can refer to it.
		stage := filepath.Join(filepath.Dir(dir), ".orrery-"+rand.Text())
		admin, failure := source.AddWorktree(ctx, stage, base)
		if failure != nil {
			return fmt.Errorf("add role worktree: %w", failure)
		}
		if failure = track.link(admin); failure == nil {
			_, failure = roleCommand(ctx, source, "worktree", "move", stage, dir)
		}
		if failure != nil {
			_, cleanup := roleCommand(ctx, source, "worktree", "remove", stage)
			return errors.Join(failure, cleanup)
		}
	} else if err != nil {
		return fmt.Errorf("inspect role directory: %w", err)
	}
	return nil
}

func (c *Controller) checkRoleSource(ctx context.Context, s *state) error {
	e := s.Environment
	if e.GetVersion() == "" {
		return nil
	}
	var p profile
	if readPrivate(profilePath(c.root, e.Version), &p) != nil || p.Public.GetVersion() != e.Version ||
		p.Source != sourceKey(c.source(ctx, s)) {
		return errors.New("restore the approved source checkout and profile or approve a new environment")
	}
	return nil
}

func (c *Controller) noticeInputs(ctx context.Context, s *state, i *v1.Invocation) error {
	if i.Role != engineer || !s.remote(i) {
		return nil
	}
	if err := c.checkRoleSource(ctx, s); err != nil {
		return err
	}
	to, err := s.roleLocation(i)
	if err != nil {
		return err
	}
	ctx, cancel := c.steps.DeliveryContext(ctx, i.Host)
	defer cancel()
	return c.sendInputs(ctx, s, i, to)
}

func (s *state) sendAssignments(ctx context.Context, i *v1.Invocation, ch *v1.Change, to portable.Location) error {
	for _, a := range s.Assignments {
		if a.Change == ch.Commission.Id {
			if work := s.invocation(
				a.Execution,
			); work.GetRevision() != "" && work.Generation == i.Generation &&
				!work.OutsideScope {
				if err := portable.Retain(ctx, localSource(s.agreement().Repository), to, work.Revision); err != nil {
					return fmt.Errorf("transfer Assignment: %w", err)
				}
			}
		}
	}
	return nil
}

// Creation and validation can be separated by preparation or a restart.
// Only the controller records the identities from the two staging paths.
type roleTracking struct {
	path      string
	sourceKey string
}

type copiedRole struct {
	Source, Common, Admin string
}

func (c *Controller) roleRecord(host, dir string) string {
	return profilePath(c.root, "copied-"+digestOf([]string{host, dir}))
}

func (c *Controller) trackRole(host, dir string, env *v1.ProjectEnvironment) roleTracking {
	t := roleTracking{path: c.roleRecord(host, dir)}
	if env.GetVersion() != "" {
		t.sourceKey = sourceKey(env)
	}
	return t
}

func (t roleTracking) source() func(string) error {
	if t.path == "" {
		return nil
	}
	return func(id string) error {
		if err := holder.PrepareDir(filepath.Dir(t.path)); err != nil {
			return fmt.Errorf("prepare checkout records: %w", err)
		}
		return persist(t.path, copiedRole{Source: t.sourceKey, Common: id, Admin: id})
	}
}

func (t roleTracking) link(admin string) error {
	if t.path == "" {
		return nil
	}
	var copyID copiedRole
	if err := readPrivate(t.path, &copyID); err != nil {
		return err
	}
	copyID.Admin = admin
	return persist(t.path, copyID)
}

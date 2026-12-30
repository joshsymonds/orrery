package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/portable"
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
	_, err := source.Host.Lstat(ctx, dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect role directory: %w", err)
	}
	if err == nil || track.path == "" {
		if failure := portable.Copy(ctx, localSource(repo), source, base); failure != nil {
			return fmt.Errorf("copy role base: %w", failure)
		}
		if err == nil {
			return nil
		}
		// Without a controller binding there is no identity to record before publication.
		if _, err = source.AddWorktree(ctx, dir, base); err != nil {
			return fmt.Errorf("add role worktree: %w", err)
		}
		return nil
	}
	stage, err := stageRole(ctx, source, repo, base, track)
	if err != nil {
		return err
	}
	// A lost reply can mean either path is live. Leave the registration
	// intact for the next attempt to resolve.
	_, err = roleCommand(ctx, source, "worktree", "move", stage, dir)
	return err
}

func stageRole(ctx context.Context, source portable.Location, repo, base string, track roleTracking) (string, error) {
	var saved copiedRole
	err := readPrivate(track.path, &saved)
	if err == nil {
		// A restart can also fall between recording the copy and publishing it.
		var info fs.FileInfo
		info, err = source.Host.Lstat(ctx, source.Dir)
		if err == nil {
			if !info.IsDir() {
				return "", stale("role source is not a directory")
			}
			return recoverRoleStage(ctx, source, repo, base, track, saved)
		}
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("inspect role source for recovery: %w", err)
	}
	name := ".vada-" + rand.Text()
	fresh := false
	record := func(id string) error {
		fresh = true
		return track.source(name)(id)
	}
	if err = portable.CopyTracked(ctx, localSource(repo), source, base, record); err != nil {
		return "", fmt.Errorf("copy role base: %w", err)
	}
	if !fresh {
		return "", stale("missing staging record for role source")
	}
	return addRoleStage(ctx, source, base, track, name)
}

// Record the new registration before the public workspace name can refer to it.
func addRoleStage(
	ctx context.Context, source portable.Location, base string, track roleTracking, name string,
) (string, error) {
	stage := filepath.Join(filepath.Dir(source.Dir), name)
	admin, err := source.StageWorktree(ctx, stage, base)
	if err != nil {
		return "", fmt.Errorf("add role worktree: %w", err)
	}
	return stage, track.link(admin)
}

// The controller records the stage name before add. Git remembers its path.
// A lost add reply leaves the worker's creation receipt in the original source.
func recoverRoleStage(
	ctx context.Context, source portable.Location, repo, base string, track roleTracking, saved copiedRole,
) (string, error) {
	stage, err := registeredRoleStage(ctx, source, base, track, saved)
	if err != nil {
		return "", err
	}
	// Only an intact registration may receive late tags. Then verify the
	// entire copy against the current snapshot before publishing the role.
	if failure := checkSourceRefs(ctx, source); failure != nil {
		return "", failure
	}
	if failure := refreshPreparedSource(ctx, source, repo, base); failure != nil {
		return "", failure
	}
	if err = portable.Copy(ctx, localSource(repo), source, base); err != nil {
		return "", fmt.Errorf("verify role base: %w", err)
	}
	if stage != "" {
		return stage, nil
	}
	if saved.Stage == "" { // Source copied before stage names were recorded.
		saved.Stage = ".vada-" + rand.Text()
		if failure := persist(track.path, saved); failure != nil {
			return "", failure
		}
	}
	return addRoleStage(ctx, source, base, track, saved.Stage)
}

func registeredRoleStage(
	ctx context.Context, source portable.Location, base string, track roleTracking, saved copiedRole,
) (string, error) {
	if saved.Source != track.sourceKey || saved.Common == "" || saved.Admin == "" {
		return "", stale("missing or mismatched staging record for role source")
	}
	list, err := roleCommand(ctx, source, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	// The first entry is the source itself. A restart can precede the add.
	entries := strings.Split(strings.TrimSuffix(list, "\x00\x00"), "\x00\x00")
	if len(entries) == 1 && saved.Common == saved.Admin {
		return "", checkStageIdentity(ctx, source, saved)
	}
	const sourceAndStage = 2
	if len(entries) != sourceAndStage {
		return "", errors.New("unexpected role worktree registrations")
	}
	if saved.Common != saved.Admin {
		return verifyRoleStage(ctx, source, entries[1], base, saved)
	}
	return recoverStageReply(ctx, source, entries[1], base, track, saved)
}

func recoverStageReply(
	ctx context.Context, source portable.Location, entry, base string, track roleTracking, saved copiedRole,
) (string, error) {
	var err error
	saved.Admin, err = source.StageIdentity(ctx, saved.Stage)
	if err != nil {
		return "", fmt.Errorf("recover role stage: %w", err)
	}
	stage, err := verifyRoleStage(ctx, source, entry, base, saved)
	if err == nil {
		err = track.link(saved.Admin)
	}
	return stage, err
}

func verifyRoleStage(
	ctx context.Context,
	source portable.Location,
	entry, base string,
	saved copiedRole,
) (string, error) {
	line, attrs, _ := strings.Cut(entry, "\x00")
	if attrs != "HEAD "+base+"\x00detached" {
		return "", errors.New("changed staged role registration")
	}
	stage, ok := strings.CutPrefix(line, "worktree ")
	root, err := source.Host.EvalSymlinks(ctx, source.Dir)
	if err != nil {
		return "", fmt.Errorf("resolve role source: %w", err)
	}
	if !ok || filepath.Clean(stage) != stage || filepath.Dir(stage) != filepath.Dir(root) ||
		!strings.HasPrefix(filepath.Base(stage), ".vada-") ||
		saved.Stage != "" && filepath.Base(stage) != saved.Stage {
		return "", errors.New("unexpected role staging path")
	}
	if _, failure := workspace.LinkedProject(ctx, source.Host, stage, root); failure != nil {
		return "", fmt.Errorf("verify staged role registration: %w", failure)
	}
	l := portable.Location{Host: source.Host, Dir: stage}
	if failure := checkStageIdentity(ctx, l, saved); failure != nil {
		return "", failure
	}
	return stage, nil
}

func checkStageIdentity(ctx context.Context, stage portable.Location, saved copiedRole) error {
	// Fleet file metadata omits device and inode. Use the same stat format
	// as portable.CopyTracked and AddWorktree on the worker.
	const ids = `alias.vada-stage=!stat -c '%d-%i' -- ` +
		`"$(git rev-parse --git-common-dir)" "$(git rev-parse --absolute-git-dir)"`
	got, err := roleCommand(ctx, stage, "-c", ids, "vada-stage")
	if err != nil {
		return err
	}
	if got != saved.Common+"\n"+saved.Admin {
		return stale("remote workspace identity changed during placement")
	}
	status, err := roleCommand(ctx, stage, "status", "--porcelain", "--untracked-files=all", "--ignored")
	if err != nil {
		return err
	}
	if status != "" {
		return errors.New("changed staged role checkout")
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
	return s.transfer(true, func() error {
		remote, cancel := c.steps.DeliveryContext(ctx, i.Host)
		defer cancel()
		return c.sendInputs(remote, s, i, to)
	})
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
	Stage                 string `json:"stage,omitempty"`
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

func (t roleTracking) source(stage string) func(string) error {
	if t.path == "" {
		return nil
	}
	return func(id string) error {
		if err := holder.PrepareDir(filepath.Dir(t.path)); err != nil {
			return fmt.Errorf("prepare checkout records: %w", err)
		}
		return persist(t.path, copiedRole{Source: t.sourceKey, Common: id, Admin: id, Stage: stage})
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
	copyID.Admin, copyID.Stage = admin, ""
	return persist(t.path, copyID)
}

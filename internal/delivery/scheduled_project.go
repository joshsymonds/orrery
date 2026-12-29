package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/portable"
)

// A project groups linked checkouts for placement and fairness. It carries
// no authority to use another worktree's environment or spend its budget.
func gitProject(host, commonID string) string {
	if host == "" || commonID == "" {
		return ""
	}
	return "git-" + digestOf([]string{host, commonID})
}

func projectOf(e *v1.ProjectEnvironment) string {
	if e.GetOriginVersion() != "" {
		project, _, _ := strings.Cut(e.OriginVersion, ".")
		return project
	}
	if strings.HasPrefix(e.GetVersion(), "git-") {
		project, _, _ := strings.Cut(e.Version, ".")
		return project
	}
	return gitProject(e.GetHost(), sourceID(e.GetRepository()))
}

// scheduledProjects is a local index for resolving names in Scheduler chat.
// Approved sources have a current pointer. Public host-tools snapshots carry
// the project reported by the source node in their version.
func (c *Controller) scheduledProjects() (map[string]string, error) {
	out := map[string]string{}
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list scheduled projects: %w", err)
	}
	for _, file := range files {
		if env, path := c.namedEnvironment(file.Name()); env != nil {
			if project := c.placementProject(env); project != "" && !legacyProject(project) {
				out[project] = path
			}
		}
	}
	return out, nil
}

// One damaged record should not hide unrelated projects from the owner.
func (c *Controller) namedEnvironment(name string) (*v1.ProjectEnvironment, string) {
	switch {
	case strings.HasPrefix(name, "source-"):
		var env v1.ProjectEnvironment
		if readPrivate(profilePath(c.root, name), &env) == nil && sourceKey(&env) == name {
			if env.CheckoutId != "" && env.Host != c.host {
				return &env, env.Repository
			}
			return &env, filepath.Dir(env.Repository)
		}
	case strings.HasPrefix(name, "name-git-"):
		// One current name per common directory, even if older linked
		// worktrees still have outstanding orders under the old path.
		var version string
		if readPrivate(profilePath(c.root, name), &version) != nil || !strings.HasPrefix(version, "git-") ||
			filepath.Base(version) != version {
			return nil, ""
		}
		if p, err := c.approvedProfile(version); err == nil && name == "name-"+projectOf(p.Public) {
			if p.CheckoutName != "" {
				return p.Public, p.CheckoutName
			}
			return p.Public, filepath.Dir(p.Public.Repository)
		}
	}
	return nil, ""
}

func identifyCheckout(ctx context.Context, dir string) (*wire.CheckoutIdentity, error) {
	common, admin, err := workspace.Source(ctx, dir)
	if err != nil {
		return nil, invalid("schedule needs a Git checkout")
	}
	id := &wire.CheckoutIdentity{Common: common, Admin: admin, CommonId: sourceID(common), AdminId: sourceID(admin)}
	if id.CommonId == "" || id.AdminId == "" {
		return nil, invalid("restore the source checkout")
	}
	return id, nil
}

// Record both ends while placing the workspace. This also lets a mapped
// worktree keep its association after a rename. Older nodes can still run
// roles, but a historical path alone cannot establish a scheduling grant.
type mappedSource struct {
	Workspace string
	Source    string
}

func checkoutVersion(host string, id *wire.CheckoutIdentity) string {
	return gitProject(host, id.CommonId) + "." + digestOf(id.AdminId)
}

// A current node returns the checked revision together with the identity.
// For older nodes retain the original validation without granting a mapping.
func (c *Controller) validateRole(
	ctx context.Context, l portable.Location, host, base string, env *v1.ProjectEnvironment, shared bool,
) error {
	repo := l.Dir + "-source"
	if shared {
		repo = l.Dir
	}
	if node, ok := l.Host.(commandNode); ok {
		answer, err := node.RunCommand(ctx, &wire.CommandWork{
			Operation: wire.CommandOperation_COMMAND_OPERATION_CHECKOUT,
			Execution: rand.Text(), Directory: l.Dir, Repository: repo, Comparison: base,
		})
		src := answer.GetSource()
		id := src.GetCheckout()
		if err == nil {
			if src.GetRevision() != base || id.GetCommonId() == "" || id.GetAdminId() == "" {
				return stale("incomplete checkout validation")
			}
			return c.bindRole(host, l.Dir, env, id)
		}
		// These are the pre-CHECKOUT wire replies. Never downgrade a
		// failed validation or a lost response to a check of HEAD alone.
		if !legacyCheckout(err) {
			return fmt.Errorf("validate remote checkout: %w", err)
		}
	}
	if shared {
		return cleanSource(ctx, l, base)
	}
	return validateRoleHead(ctx, l, base)
}

func legacyCheckout(err error) bool {
	for errors.Unwrap(err) != nil {
		err = errors.Unwrap(err)
	}
	return err.Error() == "node command: unknown command operation" || err.Error() == "command worker unavailable"
}

func (c *Controller) bindRole(host, dir string, env *v1.ProjectEnvironment, id *wire.CheckoutIdentity) error {
	var copied copiedRole
	err := readPrivate(c.roleRecord(host, dir), &copied)
	if errors.Is(err, os.ErrNotExist) {
		// An existing preparation or shared reader may predate tracking.
		// The node validated the role, but reuse cannot establish a grant.
		return nil
	}
	if err != nil {
		return err
	}
	if copied.Common != id.CommonId || copied.Admin != id.AdminId {
		return stale("remote workspace identity changed during placement")
	}
	if env.GetVersion() == "" || copied.Source == "" {
		return nil
	}
	p, failure := c.approvedProfile(env.Version)
	if failure != nil {
		return failure
	}
	if copied.Source != p.Source {
		return stale("remote workspace identity changed during placement")
	}
	return persist(
		profilePath(c.root, "mapped-"+checkoutVersion(host, id)),
		mappedSource{Workspace: dir, Source: p.Source},
	)
}

func (c *Controller) sessionEnvironment(
	ctx context.Context,
	host, dir string,
	id *wire.CheckoutIdentity,
) (*v1.ProjectEnvironment, error) {
	if id.GetCommonId() == "" || id.GetAdminId() == "" || !filepath.IsAbs(id.Common) || !filepath.IsAbs(id.Admin) {
		return nil, invalid("source node must report the Git checkout identity")
	}
	if host == "" || host == c.host {
		return c.localSessionProfile(ctx, id, dir, "")
	}
	var bound mappedSource
	err := readPrivate(profilePath(c.root, "mapped-"+checkoutVersion(host, id)), &bound)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	repo, err := c.mappedRepository(ctx, host, dir, bound)
	if err != nil {
		return nil, err
	}
	if repo == "" {
		return c.hostToolsProfile(host, id, filepath.Base(dir))
	}
	local, err := identifyCheckout(ctx, repo)
	if err != nil {
		return nil, err
	}
	return c.localSessionProfile(ctx, local, repo, bound.Source)
}

func (m mappedSource) matches(i *v1.Invocation, host, dir string) bool {
	return i.Host == host && i.Workspace != "" && (i.Workspace == dir || i.Workspace == m.Workspace)
}

func (c *Controller) mappedRepository(ctx context.Context, host, dir string, bound mappedSource) (string, error) {
	records, err := c.threadSources(ctx)
	if err != nil {
		return "", err
	}
	var repo string
	for _, r := range records {
		d := r.record.Design
		if len(d.GetAgreements()) == 0 {
			continue
		}
		for _, inv := range d.Invocations {
			if !bound.matches(inv, host, dir) {
				continue
			}
			if bound.Source == "" || bound.Workspace != inv.Workspace {
				return "", stale("remote workspace identity changed or predates checkout tracking")
			}
			path := c.approvalDirectory(d.Checkout, d.Agreements[len(d.Agreements)-1].Repository)
			if path == "" {
				return "", stale("restore the original project checkout")
			}
			if repo != "" && repo != path {
				return "", invalid("ambiguous remote workspace association")
			}
			repo = path
		}
	}
	return repo, nil
}

func (c *Controller) localSessionProfile(
	ctx context.Context,
	id *wire.CheckoutIdentity,
	dir, mapped string,
) (*v1.ProjectEnvironment, error) {
	env := &v1.ProjectEnvironment{Host: c.host, Repository: id.Common, Worktree: id.Admin}
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	key := sourceWithIDs(env, id.CommonId, id.AdminId)
	if key != sourceKey(env) || mapped != "" && mapped != key {
		return nil, stale("source checkout changed during capture")
	}
	if err := c.recoverSource(ctx, key); err != nil {
		return nil, err
	}
	if p := c.sourceProfile(key); p != nil {
		// A discovered Design recipe must not mask a new checkout
		// configuration or authorize its activation in an ordinary session.
		if mapped == "" && (p.FromCheckout || p.FromHost && exists(dir, projectFile)) {
			return c.hostToolsProfile(c.host, id, "")
		}
		return c.publicCommandProfile(p)
	}
	if _, err := os.Lstat(profilePath(c.root, key)); mapped != "" || !errors.Is(err, os.ErrNotExist) {
		return nil, stale("restore the approved project environment")
	}
	if err := c.checkNewSource(key, id); err != nil {
		return nil, err
	}
	return c.hostToolsProfile(c.host, id, "")
}

func (c *Controller) hostToolsProfile(
	host string,
	id *wire.CheckoutIdentity,
	name string,
) (*v1.ProjectEnvironment, error) {
	if id.GetCommonId() == "" || id.GetAdminId() == "" || !filepath.IsAbs(id.Common) || !filepath.IsAbs(id.Admin) {
		return nil, invalid("source node must report the Git checkout identity")
	}
	env := &v1.ProjectEnvironment{Host: host, Repository: id.Common, Worktree: id.Admin}
	env.Version = checkoutVersion(host, id)
	env.Recipe = &v1.ProjectRecipe{Activate: hostTools}
	if err := holder.PrepareDir(filepath.Join(c.root, "profiles")); err != nil {
		return nil, fmt.Errorf("prepare public profile: %w", err)
	}
	p := &profile{Public: env, Source: env.Version, CheckoutName: name}
	if err := persist(profilePath(c.root, env.Version), p); err != nil {
		return nil, err
	}
	if err := persist(profilePath(c.root, "name-"+projectOf(env)), env.Version); err != nil {
		return nil, err
	}
	return env, nil
}

// A missing pointer, or a move of the approved checkout, must not turn
// a known environment into an unconfigured checkout.
func (c *Controller) checkNewSource(key string, id *wire.CheckoutIdentity) error {
	if c.knownSources == nil {
		if failure := c.indexSources(); failure != nil {
			return failure
		}
	}
	for source, env := range c.knownSources {
		if source == key || source == sourceWithIDs(env, id.CommonId, id.AdminId) {
			return stale("restore or reapprove this checkout's environment before scheduling")
		}
	}
	return nil
}

// Index the paths in legacy approvals once per controller. Either the public
// pointer or a surviving version identifies a damaged approval. Never use
// this index to grant access. New publications update it under sourceMu.
func (c *Controller) indexSources() error {
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check existing environments: %w", err)
	}
	c.knownSources = make(map[string]*v1.ProjectEnvironment)
	for _, file := range files {
		name := file.Name()
		switch {
		case strings.HasPrefix(name, "source-"):
			var env v1.ProjectEnvironment
			if readPrivate(profilePath(c.root, name), &env) == nil {
				c.noteSource(name, &env)
			}
		case !strings.Contains(name, "-"):
			var p struct {
				Source string
				Public *v1.ProjectEnvironment
			}
			if readPrivate(profilePath(c.root, name), &p) == nil {
				c.noteSource(p.Source, p.Public)
			}
		}
	}
	return nil
}

func (c *Controller) noteSource(key string, env *v1.ProjectEnvironment) {
	if env.GetCheckoutId() != "" || env.GetOriginVersion() != "" ||
		env.GetHost() == c.host && env.Repository != "" && env.Worktree != "" {
		c.knownSources[key] = &v1.ProjectEnvironment{
			Host:          env.Host,
			Repository:    env.Repository,
			Worktree:      env.Worktree,
			CheckoutId:    env.CheckoutId,
			OriginVersion: c.originVersion(env),
		}
	}
}

// An ordinary request pinned before the first approval must be held
// instead of running with a now obsolete host-tools manifest.
func (c *Controller) checkHostTools(version string) error {
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	return c.hostToolsCurrent(version)
}

// The caller holds sourceMu until the ledger has committed the probe.
func (c *Controller) hostToolsCurrent(version string) error {
	p, err := c.approvedProfile(version)
	if err != nil {
		return err
	}
	if failure := c.checkOrigin(version, "", ""); failure != nil {
		return failure
	}
	if p.Public.Host != c.host {
		return nil
	}
	e := p.Public
	id := &wire.CheckoutIdentity{CommonId: sourceID(e.Repository), AdminId: sourceID(e.Worktree)}
	if id.CommonId == "" || id.AdminId == "" || checkoutVersion(c.host, id) != version {
		return stale("restore the source checkout")
	}
	key := sourceWithIDs(e, id.CommonId, id.AdminId)
	for _, name := range []string{key, publicationPrefix + key} {
		if _, failure := os.Lstat(profilePath(c.root, name)); !errors.Is(failure, os.ErrNotExist) {
			return stale("resubmit with the approved project environment")
		}
	}
	return c.checkNewSource(key, id)
}

func (p *profile) matchesSource(host string, scheduled bool) bool {
	if p.Public.GetCheckoutId() != "" {
		return scheduled && len(p.Files)+len(p.Values) == 0 && p.Source == sourceKey(p.Public)
	}
	if strings.HasPrefix(p.Public.GetVersion(), "git-") {
		return scheduled && p.Source == p.Public.Version && len(p.Values)+len(p.Files) == 0 &&
			p.Public.Recipe.GetActivate() == hostTools
	}
	return p.Public.GetHost() == host && p.Source == sourceKey(p.Public)
}

// Publication and the durable start decision share sourceMu. An unanswered
// probe can still start the old manifest, even across controller restart.
// Only the exact unconfigured checkout can delay its first approval.
func (c *Controller) checkFirstApproval(ctx context.Context, env *v1.ProjectEnvironment) error {
	version := env.OriginVersion
	if version == "" {
		id := &wire.CheckoutIdentity{CommonId: sourceID(env.Repository), AdminId: sourceID(env.Worktree)}
		version = checkoutVersion(c.host, id)
	}
	// A staged worker already has its manifest. Losing the local fallback
	// profile tells us nothing about a probe in flight.
	snap, err := c.ledger.Active(ctx)
	if err != nil {
		return fmt.Errorf("check outstanding host tools probes: %w", err)
	}
	for _, r := range snap.Live {
		if r.Phase != fleet.Launched || policyKey(r.Request) != version {
			continue
		}
		for _, h := range snap.Hosts {
			if h.Host.ID == r.Host && slices.Contains(h.Owner.Probes, r.Ticket) {
				return fmt.Errorf(
					"%w: waiting for %s to confirm host tools start or cancellation",
					fleet.ErrBusy,
					r.Host,
				)
			}
		}
	}
	return nil
}

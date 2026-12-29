package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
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
		name := file.Name()
		var env *v1.ProjectEnvironment
		switch {
		case strings.HasPrefix(name, "source-"):
			env = new(v1.ProjectEnvironment)
			if failure := readPrivate(profilePath(c.root, name), env); failure != nil {
				return nil, failure
			}
			if sourceKey(env) != name {
				continue
			}
		case strings.HasPrefix(name, "git-"):
			p, failure := c.approvedProfile(name)
			if failure != nil {
				return nil, failure
			}
			env = p.Public
		default:
			continue
		}
		if project := projectOf(env); project != "" {
			out[project] = filepath.Dir(env.Repository)
		}
	}
	return out, nil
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

func (c *Controller) rememberCheckout(ctx context.Context, h hostexec.Host, host, dir string, env *v1.ProjectEnvironment) {
	node, ok := h.(commandNode)
	if !ok || env.GetVersion() == "" {
		return
	}
	answer, err := node.RunCommand(ctx, &wire.CommandWork{
		Operation: wire.CommandOperation_COMMAND_OPERATION_CHECKOUT, Execution: rand.Text(), Directory: dir,
	})
	id := answer.GetSource().GetCheckout()
	if err == nil && id.GetCommonId() != "" && id.GetAdminId() != "" {
		err = persist(profilePath(c.root, "mapped-"+checkoutVersion(host, id)), mappedSource{Workspace: dir, Source: sourceKey(env)})
	}
	if err != nil {
		c.log.WarnContext(ctx, "could not bind remote checkout for ordinary scheduling", "error", err)
	}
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
		return c.localSessionProfile(ctx, id, "")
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
		return c.hostToolsProfile(host, id)
	}
	local, err := identifyCheckout(ctx, repo)
	if err != nil {
		return nil, err
	}
	return c.localSessionProfile(ctx, local, bound.Source)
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
			if inv.Host != host || inv.Workspace == "" || inv.Workspace != dir && inv.Workspace != bound.Workspace {
				continue
			}
			if bound.Source == "" || bound.Workspace != inv.Workspace {
				return "", stale("remote workspace identity changed or predates checkout tracking")
			}
			path := d.Agreements[len(d.Agreements)-1].Repository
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
	mapped string,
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
		return c.publicCommandProfile(p)
	}
	if _, err := os.Lstat(profilePath(c.root, key)); mapped != "" || !errors.Is(err, os.ErrNotExist) {
		return nil, stale("restore the approved project environment")
	}
	if err := c.checkNewSource(key, id); err != nil {
		return nil, err
	}
	return c.hostToolsProfile(c.host, id)
}

func (c *Controller) hostToolsProfile(host string, id *wire.CheckoutIdentity) (*v1.ProjectEnvironment, error) {
	if id.GetCommonId() == "" || id.GetAdminId() == "" || !filepath.IsAbs(id.Common) || !filepath.IsAbs(id.Admin) {
		return nil, invalid("source node must report the Git checkout identity")
	}
	env := &v1.ProjectEnvironment{Host: host, Repository: id.Common, Worktree: id.Admin}
	env.Version = checkoutVersion(host, id)
	env.Recipe = &v1.ProjectRecipe{Activate: hostTools}
	if err := holder.PrepareDir(filepath.Join(c.root, "profiles")); err != nil {
		return nil, fmt.Errorf("prepare public profile: %w", err)
	}
	if err := persist(profilePath(c.root, env.Version), &profile{Public: env, Source: env.Version}); err != nil {
		return nil, err
	}
	return env, nil
}

// A missing pointer, or a move of the approved checkout, must not turn
// a known environment into an unconfigured checkout.
func (c *Controller) checkNewSource(key string, id *wire.CheckoutIdentity) error {
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check existing environments: %w", err)
	}
	for _, file := range files {
		if strings.Contains(file.Name(), "-") {
			continue
		}
		var p struct {
			Source string
			Public *v1.ProjectEnvironment
		}
		if readPrivate(profilePath(c.root, file.Name()), &p) != nil || p.Public.GetHost() != c.host {
			continue
		}
		if p.Source == key || p.Source == sourceWithIDs(p.Public, id.CommonId, id.AdminId) {
			return stale("restore or reapprove this checkout's environment before scheduling")
		}
	}
	return nil
}

func (p *profile) matchesSource(host string, scheduled bool) bool {
	if strings.HasPrefix(p.Public.GetVersion(), "git-") {
		return scheduled && p.Source == p.Public.Version && len(p.Values)+len(p.Files) == 0 &&
			p.Public.Recipe.GetActivate() == hostTools
	}
	return p.Public.GetHost() == host && p.Source == sourceKey(p.Public)
}

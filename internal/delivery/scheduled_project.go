package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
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

// A recorded remote workspace inherits the controller's approved public
// inputs. A path match across hosts alone conveys no such association.
func (c *Controller) sessionEnvironment(
	ctx context.Context,
	host, dir string,
	id *wire.CheckoutIdentity,
) (*v1.ProjectEnvironment, error) {
	if host == "" {
		host = c.host
	}
	if host != c.host {
		loc, mapped, err := c.mappedCheckout(ctx, host, dir)
		if err != nil {
			return nil, err
		}
		if mapped {
			id, err = identifyCheckout(ctx, loc.dir)
			if err != nil {
				return nil, err
			}
			return c.localSessionProfile(ctx, id, true)
		}
	}
	if host == c.host {
		return c.localSessionProfile(ctx, id, false)
	}
	return c.hostToolsProfile(host, id)
}

func (c *Controller) mappedCheckout(ctx context.Context, host, dir string) (projectLocation, bool, error) {
	records, err := c.threadSources(ctx)
	if err != nil {
		return projectLocation{}, false, err
	}
	index := threadDirectory{roots: map[projectLocation]projectLocation{}, aliases: map[string]projectLocation{}}
	for _, record := range records {
		index.indexWorkspaces(c, record)
	}
	loc, ok := index.roots[c.location(host, dir)]
	if ok && loc.host != "" {
		return loc, false, invalid("ambiguous remote workspace association")
	}
	return loc, ok, nil
}

func (c *Controller) localSessionProfile(
	ctx context.Context,
	id *wire.CheckoutIdentity,
	mapped bool,
) (*v1.ProjectEnvironment, error) {
	env := &v1.ProjectEnvironment{Host: c.host, Repository: id.Common, Worktree: id.Admin}
	c.sourceMu.Lock()
	defer c.sourceMu.Unlock()
	key := sourceWithIDs(env, id.CommonId, id.AdminId)
	if key != sourceKey(env) {
		return nil, stale("source checkout changed during capture")
	}
	if err := c.recoverSource(ctx, key); err != nil {
		return nil, err
	}
	if p := c.sourceProfile(key); p != nil {
		return c.publicCommandProfile(p)
	}
	if _, err := os.Lstat(profilePath(c.root, key)); mapped || !errors.Is(err, os.ErrNotExist) {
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
	env.Version = gitProject(host, id.CommonId) + "." + digestOf(id.AdminId)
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

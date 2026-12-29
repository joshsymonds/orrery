package delivery

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/portable"
)

func (c *Controller) resolveSubmission(
	ctx context.Context,
	s *state,
	actor string,
	m *v1.DesignSubmission,
	a *v1.AgreeRequest,
) error {
	if m.Repository == "." {
		return c.selectCheckout(ctx, s, actor, a)
	}
	if s.Generation == 0 && a.Repository != s.GetCheckout().GetRepository() {
		s.Checkout = nil
	}
	return nil
}

// A Design needs reachable Git history for assembly, Review and Release.
// Ordinary scheduled commands never create this repository.
func (c *Controller) selectCheckout(ctx context.Context, s *state, actor string, a *v1.AgreeRequest) error {
	row, err := c.db.EngineSession(ctx, actor)
	if err != nil || row.Host == "" || row.Dir == "" {
		return denied("select the project in the originating conversation")
	}
	project, err := c.inspectProject(ctx, row.Host, row.Dir)
	if err != nil {
		return err
	}
	if project.CheckoutId == "" || project.Revision != a.Base {
		return invalid("supply the checkout's full HEAD commit with .orrery.toml")
	}
	repo := row.Dir
	if row.Host != c.host {
		key := sourceKey(&v1.ProjectEnvironment{Host: row.Host, CheckoutId: project.CheckoutId})
		repo = filepath.Join(c.root, "projects", key)
		if failure := c.retainProject(ctx, row.Host, row.Dir, repo, a.Base); failure != nil {
			return failure
		}
	}
	a.Repository = repo
	s.Checkout = &v1.ProjectCheckout{Host: row.Host, Directory: row.Dir, Repository: repo}
	return nil
}

func (c *Controller) retainProject(ctx context.Context, host, dir, repo, base string) error {
	h, err := c.placementFiles(host)
	if err != nil {
		return err
	}
	gate := c.gate("project/" + repo)
	gate.Lock()
	defer gate.Unlock()
	origin := portable.Location{Host: h, Dir: dir}
	target := localSource(repo)
	if !exists(repo, ".git") {
		err = portable.Copy(ctx, origin, target, base)
	} else if ok, failure := exactAncestor(ctx, repo, base, base); failure != nil || !ok {
		err = portable.Retain(ctx, origin, target, base)
	}
	if err != nil {
		return fmt.Errorf("retain the project's Git history: %w", err)
	}
	policy, err := loadPolicy(ctx, repo, base)
	if err != nil || policy == nil || policy.Base == "" {
		return err
	}
	if failure := portable.RetainBranch(ctx, origin, target, policy.Base); failure != nil {
		return fmt.Errorf("retain shipping base: %w", failure)
	}
	return nil
}

func (c *Controller) refreshCheckout(s *state, saved *v1.ProjectEnvironment) bool {
	if s.Checkout == nil || s.Checkout.Repository != s.agreement().Repository {
		return false
	}
	var prior profile
	return readPrivate(profilePath(c.root, saved.Version), &prior) == nil && prior.FromCheckout
}

// Use the agreed base even when the session has moved since the draft.
// Explicitly configured profiles take precedence at discovery.
func (c *Controller) configureCheckout(ctx context.Context, s *state, previous string) error {
	a := s.agreement()
	data, id, err := workspace.File(ctx, a.Repository, a.Base, projectFile)
	if err != nil || id == "" {
		return errors.New("read .orrery.toml at the agreed base or configure the environment explicitly")
	}
	config, err := parseProject(string(data))
	if err != nil {
		return err
	}
	recipe := config.recipe()
	recipe.ApprovedRevision = a.Base
	if prior := c.sourceProfile(sourceKey(s.Environment)); prior != nil && prior.FromCheckout {
		var next profile
		if failure := next.pinInputs(ctx, a.Repository, recipe); failure != nil {
			return failure
		}
		next.Public = &v1.ProjectEnvironment{Recipe: recipe}
		recipe.ApprovedRevision = ""
		if withinProject(prior, &next) && proto.Equal(prior.Public.Recipe.Scheduling, recipe.Scheduling) {
			s.Environment = prior.Public
			return nil
		}
		recipe.ApprovedRevision = a.Base
	}
	if failure := c.configureProfile(ctx, s, recipe, true); failure != nil {
		return failure
	}
	if s.publishProfile != nil {
		s.publishProfile.automatic = true
		s.publishProfile.replaces = previous
	}
	return nil
}

// A Shipper can display the original address. It never supplies a scheduling
// grant for a new checkout that happens to occupy that address later.
func (c *Controller) checkoutLocation(d *v1.Design) (projectLocation, string, bool) {
	src := d.GetCheckout()
	if src == nil || src.Host == c.host || len(d.Agreements) == 0 ||
		src.Repository != d.Agreements[len(d.Agreements)-1].Repository {
		return projectLocation{}, "", false
	}
	return c.location(src.Host, src.Directory), src.Repository, true
}

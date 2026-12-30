package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/portable"
	"github.com/joshsymonds/vada/internal/store"
)

func (c *Controller) resolveSubmission(
	ctx context.Context,
	s *state,
	actor string,
	m *v1.DesignSubmission,
	a *v1.AgreeRequest,
) error {
	if m.Repository == "." {
		if err := c.selectCheckout(ctx, s, actor, a); err != nil {
			return err
		}
		if s.Generation > 0 && a.Repository != s.agreement().Repository {
			return invalid("a different checkout needs a new Design")
		}
	}
	if err := c.checkSubmissionCheckout(ctx, s, m, a); err != nil {
		return err
	}
	if m.Decision != draftDecision && s.GetCheckout().GetBranch() != "" && a.Repository == s.Checkout.Repository &&
		(m.Repository == "." || s.Draft != nil) {
		s.publishBranch = s.Checkout
	}
	if s.Generation == 0 && a.Repository != s.GetCheckout().GetRepository() {
		s.Checkout = nil
	}
	return nil
}

func (c *Controller) checkSubmissionCheckout(
	ctx context.Context, s *state, m *v1.DesignSubmission, a *v1.AgreeRequest,
) error {
	// Draft terms belong to the original checkout, even when another
	// checkout has the same path and HEAD. Compare only resolved identities.
	if prior := s.Draft.GetRepository(); prior != "" && prior != a.Repository {
		a.Publication, a.Audience = m.Publication, m.Audience
	}
	if !filepath.IsAbs(a.Repository) || a.Repository == s.GetCheckout().GetRepository() {
		return nil
	}
	id := workspace.CheckoutID(a.Repository)
	if s.Generation > 0 && a.Repository == s.agreement().Repository && !c.agreedCheckout(ctx, s, id) {
		return stale("restore the agreed checkout or use a new Design for a different repository")
	}
	if s.Draft.GetRepository() == a.Repository && (id == "" || id != s.record.DraftCheckoutId) {
		if m.Repository == "" {
			return stale("draft checkout changed or unverified; submit complete content and publication terms")
		}
		a.Publication, a.Audience = m.Publication, m.Audience
	}
	if m.Decision == draftDecision {
		s.record.DraftCheckoutId = id
	} else {
		if id == "" {
			return stale("verify the local Git checkout before agreement")
		}
		s.agreementPath = a.Repository
		s.record.AgreementCheckoutId = id
	}
	return nil
}

func (c *Controller) agreedCheckout(ctx context.Context, s *state, id string) bool {
	if id == "" {
		return false
	}
	if prior := s.record.AgreementCheckoutId; prior != "" {
		return prior == id
	}
	// Before registration was recorded, the saved source profile
	// can still establish that this is the agreed checkout.
	if s.Environment == nil {
		return false
	}
	_, err := c.currentProfile(ctx, s)
	return err == nil
}

// A Design needs reachable Git history for assembly, Review and Release.
// Ordinary scheduled commands never create this repository.
func (c *Controller) selectCheckout(ctx context.Context, s *state, actor string, a *v1.AgreeRequest) error {
	row, err := c.db.EngineSession(ctx, actor)
	if err != nil || row.Host == "" || row.Dir == "" {
		return denied("select the project in the originating conversation")
	}
	project, err := c.readCheckout(ctx, row.Host, row.Dir, projectCommand)
	if err != nil {
		return err
	}
	if project.CheckoutId == "" || project.Checkout.GetCommonId() == "" || project.Configuration == "" ||
		project.Revision != a.Base {
		return invalid("supply the checkout's full HEAD commit with .vada.toml")
	}
	checkout := &v1.ProjectCheckout{
		Host:          row.Host,
		Directory:     row.Dir,
		CheckoutId:    project.CheckoutId,
		OriginVersion: checkoutVersion(row.Host, project.Checkout),
		Repository:    row.Dir,
	}
	// Use the same identity boundary on the controller. A new Git
	// checkout at an old path must never inherit a repository mandate.
	key := sourceKey(&v1.ProjectEnvironment{Host: row.Host, CheckoutId: project.CheckoutId})
	checkout.Repository = filepath.Join(c.root, "projects", key)
	if failure := c.retainProject(ctx, checkout, a.Base); failure != nil {
		return failure
	}
	a.Repository = checkout.Repository
	s.Checkout = checkout
	return nil
}

func (c *Controller) retainedSource(key string) string {
	admin := filepath.Join(c.root, "projects", key, ".git")
	return sourceKey(&v1.ProjectEnvironment{Host: c.host, Repository: admin, Worktree: admin})
}

func (c *Controller) retainProject(ctx context.Context, checkout *v1.ProjectCheckout, base string) error {
	dir, repo := checkout.Directory, checkout.Repository
	h, err := c.placementFiles(checkout.Host)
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
	checkout.Branch = policy.Base
	checkout.Tip, err = portable.RetainBranch(ctx, origin, target, policy.Base)
	if err != nil {
		return fmt.Errorf("retain shipping base: %w", err)
	}
	return nil
}

func (c *Controller) refreshCheckout(s *state, saved *v1.ProjectEnvironment) bool {
	if s.Checkout == nil || s.Checkout.Repository != s.agreement().Repository {
		return false
	}
	var prior profile
	return readPrivate(profilePath(c.root, saved.Version), &prior) == nil && (prior.FromCheckout || prior.FromHost)
}

// Use the agreed base even when the session has moved since the draft.
// Explicitly configured profiles take precedence at discovery.
func (c *Controller) configureCheckout(ctx context.Context, s *state, previous string) error {
	a := s.agreement()
	data, id, err := workspace.File(ctx, a.Repository, a.Base, projectFile)
	if err != nil || id == "" {
		return errors.New("read .vada.toml at the agreed base or configure the environment explicitly")
	}
	config, err := parseProject(string(data))
	if err != nil {
		return err
	}
	recipe := config.recipe()
	recipe.ApprovedRevision = a.Base
	// The checkout supplies activation and scheduling. Direct command and
	// binding destinations are owner decisions independent of that file.
	prior := c.sourceProfile(sourceKey(s.Environment))
	if prior != nil && (prior.FromCheckout || prior.FromHost) {
		recipe.CommandHosts = prior.Public.Recipe.CommandHosts
		recipe.BindingHosts = prior.Public.Recipe.BindingHosts
	}
	if prior != nil && prior.FromCheckout {
		var next profile
		if failure := next.pinInputs(ctx, a.Repository, recipe); failure != nil {
			return failure
		}
		next.Public = &v1.ProjectEnvironment{Recipe: recipe}
		recipe.ApprovedRevision = ""
		if prior.Public.OriginVersion == s.Environment.OriginVersion && withinProject(prior, &next) &&
			proto.Equal(prior.Public.Recipe.Scheduling, recipe.Scheduling) {
			s.Environment = prior.Public
			s.observedSource = prior.Public
			return nil
		}
		recipe.ApprovedRevision = a.Base
	}
	if failure := c.configureProfile(ctx, s, recipe, projectFile); failure != nil {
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
	if src == nil || len(d.Agreements) == 0 ||
		src.Repository != d.Agreements[len(d.Agreements)-1].Repository {
		return projectLocation{}, "", false
	}
	return c.location(src.Host, src.Directory), src.Repository, true
}

func branchKey(checkout *v1.ProjectCheckout) string {
	return "source-branch-" + digestOf(checkout.Repository)
}

func (c *Controller) stageBranch(ctx context.Context, s *state, row store.DeliveryRecord, history []byte) error {
	b := s.publishBranch
	key := branchKey(b)
	if err := c.recoverSource(ctx, key); err != nil {
		return err
	}
	if err := portable.AdvanceBranch(ctx, localSource(b.Repository), b.Branch, b.Tip, false); err != nil {
		return fmt.Errorf("verify shipping branch: %w", err)
	}
	if err := holder.PrepareDir(filepath.Join(c.root, "profiles")); err != nil {
		return fmt.Errorf("prepare shipping journal: %w", err)
	}
	batch := sha256.Sum256(history)
	pending := sourcePublication{
		Design:       s.id,
		Version:      row.Version,
		Snapshot:     sha256.Sum256(row.Data),
		ReceiptBatch: batch[:],
		Branch:       b,
	}
	return persist(profilePath(c.root, publicationPrefix+key), pending)
}

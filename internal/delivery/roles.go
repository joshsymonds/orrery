package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func projectRole(i *v1.Invocation) bool {
	return i.Role == engineer || i.Role == implementer || i.GetReviewTask().GetStage() == experiment
}

// Prepare before the step takes the read-only fingerprint or enters a
// writable tree. The reserved invocation survives an unmet prerequisite.
func (c *Controller) roleReady(ctx context.Context, s *state, i *v1.Invocation) (bool, error) {
	if !projectRole(i) {
		return true, nil
	}
	e := s.Environment
	r := e.GetRecipe()
	if r == nil || !c.preparationAvailable(ctx, s, i) {
		return false, nil
	}
	if plainRole(e) && s.latestPreparation(i, e.Version) == nil {
		i.EnvironmentVersion = e.Version
		return true, nil
	}
	id := "prepare/" + i.Id + "/" + e.Version
	previous := ""
	if a := s.latestPreparation(i, e.Version); a != nil {
		if a.Ended != 0 && (a.Status.Phase != passed || a.Host != c.placementHost(s)) {
			previous = a.Id
			id += fmt.Sprintf("/r%d", len(s.Attempts)+1)
		} else {
			if a.Status.Phase == passed {
				i.EnvironmentVersion = e.Version
				return true, nil
			}
			return false, nil
		}
	}
	now := c.now().UnixMilli()
	a := &v1.CommandAttempt{
		Id:    id,
		Actor: i.Id, Previous: previous,
		Agreement: s.Generation,
		Host:      c.placementHost(s),
		Submitted: now,
		Subject:   i.Subject,
		Origin:    prepareRole,
		Status: status(
			pending,
			"prepare workspace",
			id,
			now,
		),
		Manifest: &v1.InputManifest{
			Revision:    i.Base,
			Directory:   ".",
			Environment: e.Version,
		},
	}
	s.Attempts = append(s.Attempts, a)
	return false, c.dispatch(ctx, s, a)
}

func (s *state) usingWorkspace(i *v1.Invocation) bool {
	return slices.ContainsFunc(s.Attempts, func(a *v1.CommandAttempt) bool {
		return a.Actor == i.Id && a.Origin == workspaceCapture && a.Schedule == nil && a.Ended == 0
	})
}

func (c *Controller) releaseWorkspace(ctx context.Context, s *state, i *v1.Invocation) {
	if i == nil || i.State != ended || s.usingWorkspace(i) {
		return
	}
	if staticReviewer(i) && i.Workspace == c.snapshotDir(s, i) {
		defer c.lockSnapshot(i.Workspace)()
		c.releaseSnapshot(ctx, s.roleRepository(i), i.Host, i.Workspace, i.Base)
		return
	}
	c.cleanRole(ctx, s, i)
	if s.remote(i) {
		if i.Workspace == c.roleDir(s, i) || i.Workspace == filepath.Join(c.root, i.Id) {
			c.releaseRemote(ctx, i.Host, i.Workspace, i.Base, i.Revision)
		}
		return
	}
	if i.Revision != "" || i.Role == reviewer {
		c.cleanup(ctx, s.roleRepository(i), i.Workspace)
	}
}

func (c *Controller) cleanRole(ctx context.Context, s *state, i *v1.Invocation) {
	if !projectRole(i) || i.EnvironmentVersion == "" {
		return
	}
	if a := s.latestPreparation(i, i.EnvironmentVersion); a != nil && a.Ended != 0 {
		if a.Host != "" && a.Host != c.host {
			c.cleanRoleOnHost(ctx, a)
			return
		}
		eraseFiles(c.preparedDir(a), c.spool(a))
		c.dropTemporary(a)
	}
}

func (c *Controller) prepared(s *state, a *v1.CommandAttempt, r *receipt) {
	i := s.invocation(a.Actor)
	if s.Environment.Version != a.Manifest.Environment || s.closed() || i.State != queued {
		return
	}
	if r.Result.ExitCode != 0 {
		c.holdPreparation(s, a, r, fmt.Sprintf("prepare %s at %s: %s", i.Role, i.Base, r.Limit))
	} else {
		i.EnvironmentVersion = a.Manifest.Environment
		if s.Environment.Status.Phase != waiting {
			s.Environment.Status.Condition.Source = a.Id
		}
	}
	c.history(s, controllerActor, "", "workspace preparation", a.Id, i.Subject)
}

// Replacement bindings must never race a previous preparation in the
// reserved invocation's directory. Release old materials before reuse.
func (c *Controller) preparationAvailable(ctx context.Context, s *state, i *v1.Invocation) bool {
	for _, a := range s.Attempts {
		if a.Origin != prepareRole || a.Actor != i.Id ||
			a.Manifest.Environment == s.Environment.Version && a.Host == c.placementHost(s) {
			continue
		}
		if a.Ended == 0 {
			return false
		}
		if i.EnvironmentVersion == a.Manifest.Environment && s.latestPreparation(i, i.EnvironmentVersion) == a {
			c.releasePreparation(ctx, s, i, a)
		}
	}
	return true
}

func (c *Controller) clearMaterials(ctx context.Context, s *state, i *v1.Invocation) {
	if i != nil && i.State != running && i.State != queued && !s.usingWorkspace(i) {
		c.cleanRole(ctx, s, i)
	}
}

func (s *state) latestPreparation(i *v1.Invocation, version string) *v1.CommandAttempt {
	for _, a := range slices.Backward(s.Attempts) {
		if a.Actor == i.Id && a.Origin == prepareRole && a.Manifest.Environment == version {
			return a
		}
	}
	return nil
}
func (c *Controller) preparedDir(a *v1.CommandAttempt) string {
	return filepath.Join(c.root, "prepared-"+a.Execution)
}
func (c *Controller) roleDir(s *state, i *v1.Invocation) string {
	if a := s.latestPreparation(i, i.EnvironmentVersion); a != nil {
		return c.preparedDir(a)
	}
	if staticReviewer(i) {
		return c.snapshotDir(s, i)
	}
	return filepath.Join(c.root, i.Id)
}

func plainRole(e *v1.ProjectEnvironment) bool {
	r := e.Recipe
	return r.Activate == hostTools && len(r.Files) == 0 && len(r.Dependencies) == 0 && len(r.Inputs) == 0 &&
		r.Recipe == "" && len(r.Export) == 0 &&
		(e.Provenance == "source approval" || e.Provenance == defaultHostProvenance)
}

package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func projectRole(i *v1.Invocation) bool {
	return i.Role == engineer || i.Role == implementer || i.Role == reviewer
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
	if r.Activate == hostTools && len(r.Files) == 0 && len(r.Dependencies) == 0 && len(r.Inputs) == 0 &&
		r.Recipe == "" && len(r.Export) == 0 &&
		e.Provenance == "source approval" {
		i.EnvironmentVersion = e.Version
		return true, nil
	}
	id := "prepare/" + i.Id + "/" + e.Version
	if a := s.attempt(id); a != nil {
		if a.Status.Phase == passed {
			i.EnvironmentVersion = e.Version
			return true, nil
		}
		return false, nil
	}
	now := c.now().UnixMilli()
	a := &v1.CommandAttempt{
		Id:        id,
		Actor:     i.Id,
		Agreement: s.Generation,
		Host:      c.host,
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
			Revision:       i.Base,
			Directory:      ".",
			Environment:    e.Version,
			TimeoutSeconds: int64(s.agreement().CheckTimeoutSeconds),
		},
	}
	s.Attempts = append(s.Attempts, a)
	return false, c.dispatch(ctx, s, a)
}

func (s *state) usingWorkspace(i *v1.Invocation) bool {
	return slices.ContainsFunc(s.Attempts, func(a *v1.CommandAttempt) bool {
		return a.Actor == i.Id && a.Origin == workspaceCapture && a.Ended == 0
	})
}

func (c *Controller) releaseWorkspace(ctx context.Context, s *state, i *v1.Invocation) {
	if i == nil || i.State != ended || s.usingWorkspace(i) {
		return
	}
	c.cleanRole(s, i)
	if i.Revision != "" || i.Role == reviewer {
		c.cleanup(ctx, s.agreement().Repository, i.Workspace)
	}
}

func (c *Controller) cleanRole(s *state, i *v1.Invocation) {
	if !projectRole(i) || i.EnvironmentVersion == "" {
		return
	}
	if a := s.attempt("prepare/" + i.Id + "/" + i.EnvironmentVersion); a != nil && a.Ended != 0 {
		eraseFiles(filepath.Join(c.root, i.Id), c.spool(a))
		c.dropTemporary(a)
	}
}

func (c *Controller) prepared(s *state, a *v1.CommandAttempt, r *receipt) {
	i := s.invocation(a.Actor)
	if s.Environment.Version != a.Manifest.Environment || s.closed() || i.State != queued {
		return
	}
	if r.Result.ExitCode != 0 {
		c.prerequisite(s, fmt.Sprintf("prepare %s at %s: %s", i.Role, i.Base, r.Limit))
	} else {
		i.EnvironmentVersion = a.Manifest.Environment
		s.Environment.Status.Condition.Source = a.Id
	}
	c.history(s, "controller", "", "workspace preparation", a.Id, i.Subject)
}

// Replacement bindings must never race a previous preparation in the
// reserved invocation's directory. Release old materials before reuse.
func (c *Controller) preparationAvailable(ctx context.Context, s *state, i *v1.Invocation) bool {
	for _, a := range s.Attempts {
		if a.Origin != prepareRole || a.Actor != i.Id || a.Manifest.Environment == s.Environment.Version {
			continue
		}
		if a.Ended == 0 {
			return false
		}
		if i.EnvironmentVersion == a.Manifest.Environment {
			c.cleanRole(s, i)
			c.cleanup(ctx, s.agreement().Repository, filepath.Join(c.root, i.Id))
			i.EnvironmentVersion = ""
		}
	}
	return true
}

func (c *Controller) clearMaterials(s *state, i *v1.Invocation) {
	if i != nil && i.State != running && i.State != queued && !s.usingWorkspace(i) {
		c.cleanRole(s, i)
	}
}

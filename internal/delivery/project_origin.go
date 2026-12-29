package delivery

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// A remote standalone approval and its retained Delivery copy name the
// same checkout. Base profiles lack OriginVersion. Never stat a remote
// path on the controller or use the retained clone for fleet policy.
func (c *Controller) remoteKey(e *v1.ProjectEnvironment) string {
	if e.CheckoutId != "" && e.Host != c.host {
		return sourceKey(e)
	}
	dir := filepath.Dir(e.Repository)
	if filepath.Dir(dir) == filepath.Join(c.root, "projects") && strings.HasPrefix(filepath.Base(dir), projectPrefix) {
		return filepath.Base(dir)
	}
	return ""
}

func (c *Controller) originVersion(e *v1.ProjectEnvironment) string {
	if e.OriginVersion != "" {
		return e.OriginVersion
	}
	if e.CheckoutId != "" && e.Host == c.host && workspace.RegistrationID(e.Repository, e.Worktree) == e.CheckoutId {
		return checkoutVersion(
			c.host,
			&wire.CheckoutIdentity{CommonId: sourceID(e.Repository), AdminId: sourceID(e.Worktree)},
		)
	}
	return c.savedOrigin(c.remoteKey(e))
}

func (c *Controller) savedOrigin(key string) string {
	if key != "" {
		var version string
		if readPrivate(profilePath(c.root, "origin-"+key), &version) == nil && strings.HasPrefix(version, "git-") {
			return version
		}
	}
	return ""
}

func (c *Controller) placementProject(e *v1.ProjectEnvironment) string {
	if e == nil || e.OriginVersion != "" || strings.HasPrefix(e.Version, "git-") ||
		e.CheckoutId == "" && c.remoteKey(e) == "" {
		return projectOf(e)
	}
	if v := c.originVersion(e); v != "" {
		project, _, _ := strings.Cut(v, ".")
		return project
	}
	// The ledger holds unresolved pre-upgrade sources for restoration.
	return sourceKey(e)
}

// Recover identity outside the ledger and publication locks. The verified
// association survives a disconnected source without changing grants, payer
// keys, input versions or already recorded orders.
func (c *Controller) legacyOrigins(ctx context.Context) map[string]*v1.ProjectCheckout {
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if err != nil {
		return nil
	}
	pending := map[string]*v1.ProjectCheckout{}
	for _, file := range files {
		if !strings.HasPrefix(file.Name(), projectPrefix) {
			continue
		}
		if e, _ := c.namedEnvironment(
			file.Name(),
		); e != nil && e.Host != c.host && e.OriginVersion == "" &&
			e.CheckoutId != "" {
			pending[file.Name()] = &v1.ProjectCheckout{Host: e.Host, Directory: e.Repository, CheckoutId: e.CheckoutId}
		}
	}
	if records, failure := c.threadSources(ctx); failure == nil {
		for _, record := range records {
			src := record.record.GetDesign().GetCheckout()
			if src == nil || src.Host == c.host || src.OriginVersion != "" || src.CheckoutId == "" {
				continue
			}
			key := sourceKey(&v1.ProjectEnvironment{Host: src.Host, CheckoutId: src.CheckoutId})
			if src.Repository == filepath.Join(c.root, "projects", key) {
				pending[key] = src
			}
		}
	}
	return pending
}

func (c *Controller) recoverOrigins(ctx context.Context) map[string]*v1.ProjectCheckout {
	pending := c.legacyOrigins(ctx)
	ctx, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	for key, src := range pending {
		if c.savedOrigin(key) != "" {
			delete(pending, key)
			continue
		}
		p, failure := c.readCheckout(ctx, src.Host, src.Directory, checkoutCommand)
		if failure != nil || p.CheckoutId != src.CheckoutId || p.Checkout.GetCommonId() == "" ||
			p.Checkout.GetAdminId() == "" {
			continue
		}
		c.sourceMu.Lock()
		err := c.saveOrigin(key, checkoutVersion(src.Host, p.Checkout))
		c.sourceMu.Unlock()
		if err != nil {
			c.log.ErrorContext(ctx, "recover remote checkout identity", "error", err)
			continue
		}
		delete(pending, key)
	}
	return pending
}

func missingOrigin(e *v1.ProjectEnvironment) bool {
	return e != nil && e.OriginVersion == ""
}

// Publication can precede reconnection of a legacy source. Keep the
// approval index in sync when a later inspection establishes its identity.
// The caller holds sourceMu.
func (c *Controller) saveOrigin(key, version string) error {
	if err := persist(profilePath(c.root, "origin-"+key), version); err != nil {
		return err
	}
	for _, k := range []string{key, c.retainedSource(key)} {
		if e := c.knownSources[k]; missingOrigin(e) {
			e.OriginVersion = version
		}
	}
	return nil
}

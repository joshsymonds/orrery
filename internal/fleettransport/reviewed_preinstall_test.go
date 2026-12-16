package fleettransport

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// withEvidence wraps a read so that one controller reply is tampered with.
func withEvidence(read EvidenceSource, mutate func(*OwnerEvidence)) EvidenceSource {
	return func(ctx context.Context, key Key) (OwnerEvidence, error) {
		ev, err := read(ctx, key)
		if err == nil {
			mutate(&ev)
		}
		return ev, err
	}
}

// controllerSource is the controller's own read. The controller holds the
// approved binding, so the existing projectReviewed carries the pair and the
// revision. The destination's Site never sees that binding.
func (c *reviewedOwnerCase) controllerSource() EvidenceSource {
	held := *c
	held.access.Policy.Reviewed = c.binding
	held.access.Policy.ReviewedPermission = &c.perm
	return held.source(nil)
}

// localReleaseCase is a reviewed attempt as the destination sees it before any
// private binding is preloaded: the Site releases the output ceiling and its
// permission, and the controller evidence is the existing projectReviewed read.
// No Policy.Reviewed is set, so Install must rebuild the binding itself.
func localReleaseCase(t *testing.T, kit paperKit) *reviewedOwnerCase {
	t.Helper()
	c := newReviewedOwnerCase(t, kit)
	c.access.Policy.Reviewed = nil
	c.access.Policy.ReviewedPermission = nil
	c.access.Policy.ReviewedOutputs = slices.Clone(c.binding.Outputs)
	c.auth.Evidence = c.controllerSource()
	return c
}

// TestFleetR9_ReviewedPreinstallAuthorize proves the pre-install boundary: a
// genuine DestinationAuthority.Authorize admits reviewed work from the local
// release, the Site permission, the manifest descriptor and fresh evidence,
// without any preloaded private binding.
func TestFleetR9_ReviewedPreinstallAuthorize(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("local-release-admitted-without-binding", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		policy, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence))
		if err != nil {
			t.Fatalf("reviewed attempt with local release and no preloaded binding refused: %v", err)
		}
		if policy.ReviewedPermission == nil || *policy.ReviewedPermission != c.perm {
			t.Fatalf("authorized policy permission = %v, want the Site permission", policy.ReviewedPermission)
		}
		if policy.reviewedInstall == nil {
			t.Fatal("authorized policy carries no verified install snapshot for Install to rebuild")
		}
		if policy.Reviewed != nil {
			t.Fatal("authorization preloaded a private binding; Install must rebuild it")
		}
	})

	// Each tampered input is refused by the same genuine Authorize path.
	refused := map[string]func(*reviewedOwnerCase){
		"evidence-permission-missing": func(c *reviewedOwnerCase) {
			c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) { ev.Reviewed = nil })
		},
		"evidence-permission-tampered": func(c *reviewedOwnerCase) {
			c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) { ev.Reviewed = otherPermission(c) })
		},
		"evidence-revision-tampered": func(c *reviewedOwnerCase) {
			c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) {
				ev.ReviewedRevision = strings.Repeat("a", 40)
			})
		},
		"released-output-bound-changed": func(c *reviewedOwnerCase) {
			c.access.Policy.ReviewedOutputs[0].MaxBytes++
		},
		"released-output-path-changed": func(c *reviewedOwnerCase) {
			c.access.Policy.ReviewedOutputs[0].Path = "other/output"
		},
		"released-tool-changed": func(c *reviewedOwnerCase) {
			c.access.Policy.Tool.ClosureSHA256 = strings.Repeat("8", 64)
		},
		"permission-for-other-attempt": func(c *reviewedOwnerCase) {
			other := otherPermission(c)
			c.access.Reviewed = other
			c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) { ev.Reviewed = other })
		},
		"permission-policy-mismatch": func(c *reviewedOwnerCase) {
			other := otherPermission(c)
			c.access.Policy.ReviewedPermission = other
		},
	}
	for name, prep := range refused {
		t.Run(name+"-refused", func(t *testing.T) {
			c := localReleaseCase(t, kit)
			prep(c)
			if _, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence)); err == nil {
				t.Fatal("tampered pre-install input was admitted")
			}
		})
	}

	t.Run("outputs-without-permission-refused", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		c.access.Reviewed = nil
		if _, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence)); err == nil {
			t.Fatal("released outputs without the Site permission were admitted")
		}
	})

	t.Run("permission-without-outputs-refused", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		c.access.Policy.ReviewedOutputs = nil
		if _, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence)); err == nil {
			t.Fatal("permission without released outputs was admitted")
		}
	})
}

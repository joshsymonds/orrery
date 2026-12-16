package fleettransport

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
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
	// The destination's worker is pinned by its boot and mapping, as the live
	// sample reports it. Identify, the access and the evidence binding must all
	// describe the same pin, so the pin is set before the controller's read copies it.
	for _, endpoint := range []*Endpoint{&c.p.access.Endpoint, &c.access.Endpoint} {
		endpoint.Worker.BootID, endpoint.Worker.Mapping = "boot", "private"
		endpoint.Observation.BootID, endpoint.Observation.Mapping = "boot", "private"
	}
	c.auth.Evidence = c.controllerSource()
	live := true
	c.auth.Continuity = connected(&live)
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
			c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) {
				ev.Reviewed = otherPermission(c)
			})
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

	// Malformed evidence with every link intact but no grant request must be
	// refused by the authority, never panic while checking the request's pins.
	t.Run("evidence-grant-request-nil-refused", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		c.auth.Evidence = withEvidence(c.controllerSource(), func(ev *OwnerEvidence) {
			ev.Intent.Grant.Request = nil
		})
		var err error
		var panicked any
		func() {
			defer func() { panicked = recover() }()
			_, err = c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence))
		}()
		if panicked != nil {
			t.Fatalf("authorize panicked on nil grant request: %v", panicked)
		}
		if err == nil {
			t.Fatal("evidence with nil grant request was admitted")
		}
	})
}

// connected is a Continuity capture whose link stays up while held is true.
func connected(held *bool) func() func() bool {
	return func() func() bool { return func() bool { return *held } }
}

// TestFleetR9_PreinstallControllerBoundPlan proves the controller's shared
// boundPlan stays strict: without a preloaded binding a reviewed plan is never
// bound, even with the Site's permission and the released pre-install approval.
func TestFleetR9_PreinstallControllerBoundPlan(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	c := localReleaseCase(t, kit)
	x := exchange{Intent: c.intent}
	if x.boundPlan(c.access) {
		t.Fatal("controller bound a reviewed plan without its preloaded binding")
	}
}

// TestFleetR9_PreinstallDestinationGate proves the destination's pre-install
// admission needs its live Continuity, the actual Evidence source and a fixed
// worker. Each refusal is by the genuine Authorize path, never a fallback.
func TestFleetR9_PreinstallDestinationGate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	refused := map[string]func(*reviewedOwnerCase){
		"continuity-absent": func(c *reviewedOwnerCase) { c.auth.Continuity = nil },
		"connection-invalidated": func(c *reviewedOwnerCase) {
			dead := false
			c.auth.Continuity = connected(&dead)
		},
		"evidence-source-absent": func(c *reviewedOwnerCase) {
			lookup := c.intent
			c.auth.Evidence = nil
			c.auth.Lookup = func(context.Context, Key) (Intent, error) { return lookup, nil }
		},
		// The evidence binding must describe the unpinned endpoint too, so only the pin refuses.
		"worker-not-pinned-boot": func(c *reviewedOwnerCase) {
			c.access.Endpoint.Worker.BootID = ""
			c.auth.Evidence = c.controllerSource()
		},
		"worker-not-pinned-mapping": func(c *reviewedOwnerCase) {
			c.access.Endpoint.Worker.Mapping = ""
			c.auth.Evidence = c.controllerSource()
		},
	}
	for name, prep := range refused {
		t.Run(name+"-refused", func(t *testing.T) {
			c := localReleaseCase(t, kit)
			prep(c)
			if _, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence)); err == nil {
				t.Fatal("pre-install work was admitted without its live gate")
			}
		})
	}
}

// preinstallBlobs frames the approved plan's transfer as the controller does:
// the exact encoding of the approved binding, which the destination verifies
// against the descriptor it rebuilds and never preloads.
func preinstallBlobs(t *testing.T, c *reviewedOwnerCase) (Plan, reviewedBlobs) {
	t.Helper()
	access := c.p.access
	access.Reviewed = &c.perm
	access.Policy.Reviewed = c.binding
	access.Policy.ReviewedPermission = &c.perm
	exec := c.p.exec
	exec.Reviewed = c.binding
	plan, blobs, err := c.p.controller.cfg.Builder.Build(t.Context(), exec, access)
	isoMust(t, err)
	t.Cleanup(func() { isoMust(t, blobs.Close()) })
	_, exact, err := c.binding.Encoded()
	isoMust(t, err)
	return plan, reviewedBlobs{Blobs: blobs, exact: exact}
}

// TestFleetR9_PreinstallInstall proves a real Authorize policy is installed by
// rebuilding the binding from the exact verified bytes, that a substituted input
// is refused, and that the reviewed plan is never downgraded to ordinary work.
func TestFleetR9_PreinstallInstall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	newWorkspace := func(t *testing.T, c *reviewedOwnerCase) (Workspace, reviewedBlobs) {
		t.Helper()
		policy, err := c.auth.Authorize(c.p.t.Context(), ownerInspect(c.fence))
		isoMust(t, err)
		plan, blobs := preinstallBlobs(t, c)
		if !proto.Equal(plan.Manifest, c.intent.Plan.Manifest) {
			t.Fatal("transfer manifest differs from the authorized plan")
		}
		perm := *policy.ReviewedPermission
		return Workspace{Plan: c.intent.Plan, Root: t.TempDir(), Policy: policy, Reviewed: &perm}, blobs
	}

	t.Run("authorized-policy-installs-verified-bytes", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		ws, blobs := newWorkspace(t, c)
		installed, err := NewInstaller().Install(t.Context(), ws, blobs)
		isoMust(t, err)
		got := installed.Workspace.Policy.Reviewed
		if got == nil {
			t.Fatal("installed workspace carries no rebuilt binding")
		}
		exchange, _, err := got.Encoded()
		isoMust(t, err)
		if !proto.Equal(exchange, c.intent.Plan.Manifest.GetReviewed()) {
			t.Fatal("rebuilt binding does not reproduce the manifest descriptor")
		}
	})

	t.Run("substituted-permission-refused", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		ws, blobs := newWorkspace(t, c)
		ws.Reviewed = otherPermission(c)
		if _, err := NewInstaller().Install(t.Context(), ws, blobs); err == nil {
			t.Fatal("install accepted a permission other than the authorized one")
		}
	})

	t.Run("substituted-bytes-refused", func(t *testing.T) {
		c := localReleaseCase(t, kit)
		ws, blobs := newWorkspace(t, c)
		tampered := reviewedBlobs{Blobs: blobs.Blobs, exact: map[string][]byte{}}
		for digest, data := range blobs.exact {
			tampered.exact[digest] = append(slices.Clone(data), '\n')
		}
		if _, err := NewInstaller().Install(t.Context(), ws, tampered); err == nil {
			t.Fatal("install accepted bytes that differ from the verified blobs")
		}
	})
}

// TestFleetR9_PreinstallFixedWorkerOnly proves the destination's live gate for
// pre-install work admits only a fixed worker. A spot worker, even one pinned by
// boot and mapping with a live Continuity, is never live-admitted for it.
func TestFleetR9_PreinstallFixedWorkerOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	c := localReleaseCase(t, kit)
	live := func() bool { return true }
	if !c.auth.preinstallLive(c.access, live) {
		t.Fatal("fixed pinned worker refused by the pre-install live gate")
	}
	c.access.Endpoint.Worker.LaunchedClass = "spot"
	if c.auth.preinstallLive(c.access, live) {
		t.Fatal("spot worker admitted for pre-install work")
	}
}

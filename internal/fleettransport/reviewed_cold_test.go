package fleettransport

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"
)

// coldInput is the Site's current build input for the cold bootstrap.
func coldInput() string { return fixtureHash("approved inputs") }

// coldPreparation turns the reviewed case into the cold bootstrap plan of the
// same grant and attempt: input-only, with no descriptor and no tool. The Site
// answers with its approved build input and the same independent permission.
// It returns the final reviewed intent so that promotion can be checked.
func coldPreparation(t *testing.T, c *reviewedOwnerCase) Intent {
	t.Helper()
	final := c.intent
	plan, err := PreparationPlan(final.Grant, coldInput())
	if err != nil {
		t.Fatalf("preparation plan: %v", err)
	}
	c.access.Policy.Cold = true
	c.access.Policy.BuildInput = coldInput()
	c.intent = Intent{Plan: plan, Binding: final.Binding, Route: final.Route, Grant: final.Grant}
	c.fence = plan.Fence
	return final
}

func TestFleetR9_ReviewedColdPreparation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	challenge := make([]byte, 32)

	t.Run("projection-carries-approval-before-descriptor", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		permission, revision, err := projectReviewed(c.intent, c.access)
		if err != nil {
			t.Fatalf("approved cold preparation refused before its descriptor exists: %v", err)
		}
		if permission == nil || *permission != c.perm || revision != c.binding.Source.Revision {
			t.Fatal("cold preparation does not carry the approved permission and revision")
		}
	})

	t.Run("reply-round-trip-carries-preparation-pair", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		reply, err := replyFor(reviewedRead(t, c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		got, err := throughWire(t, reply).read(keyOf(c.intent))
		if err != nil {
			t.Fatalf("cold preparation reply refused on read: %v", err)
		}
		if got.Reviewed == nil || *got.Reviewed != c.perm || got.ReviewedRevision != c.binding.Source.Revision {
			t.Fatal("cold preparation pair lost in the reply round trip")
		}
	})

	t.Run("build-evidence-admits-approved-preparation", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		c.buildSource(nil)
		got, err := c.auth.BuildEvidence(c.p.t.Context(), keyOf(c.intent))
		if err != nil {
			t.Fatalf("build evidence for the approved cold preparation refused: %v", err)
		}
		if !proto.Equal(got.Intent.Plan.Fence, c.intent.Plan.Fence) || got.Intent.Plan.Manifest.GetTool() != nil ||
			got.Intent.Plan.Manifest.GetInstalledTreeSha256() != coldInput() {
			t.Fatal("build evidence does not carry the fresh cold preparation identity")
		}
		want, err := (OwnerConnection{c.access.Endpoint, c.intent.Plan.Fence, c.intent.Grant}).digest()
		if err != nil || got.Binding != want {
			t.Fatalf("build evidence binding is not the cold preparation binding: %v", err)
		}
		if got.Reviewed == nil || *got.Reviewed != c.perm || got.ReviewedRevision != c.binding.Source.Revision {
			t.Fatal("build evidence does not carry the approved permission and revision")
		}
	})

	t.Run("promotion-to-final-descriptor-admitted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		final := coldPreparation(t, c)
		c.intent, c.fence = final, final.Plan.Fence
		c.access.Policy.Cold, c.access.Policy.BuildInput = false, ""
		permission, revision, err := projectReviewed(c.intent, c.access)
		if err != nil || permission == nil || *permission != c.perm || revision != c.binding.Source.Revision {
			t.Fatalf("final reviewed plan with its descriptor not admitted after promotion: %v", err)
		}
	})

	refused := map[string]func(*testing.T, *reviewedOwnerCase, Intent){
		"permission-absent": func(_ *testing.T, c *reviewedOwnerCase, _ Intent) {
			c.access.Reviewed = nil
		},
		"other-build-input": func(t *testing.T, c *reviewedOwnerCase, _ Intent) {
			t.Helper()
			plan, err := PreparationPlan(c.intent.Grant, fixtureHash("other inputs"))
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			c.intent.Plan, c.fence = plan, plan.Fence
		},
		"grant-substituted": func(t *testing.T, c *reviewedOwnerCase, _ Intent) {
			t.Helper()
			grant := c.intent.Grant
			request := proto.CloneOf(grant.Request)
			request.Argv = append(slices.Clone(request.Argv), "substituted")
			grant.Request = request
			plan, err := PreparationPlan(grant, coldInput())
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			c.intent = Intent{Plan: plan, Binding: c.intent.Binding, Route: c.intent.Route, Grant: grant}
			c.fence = plan.Fence
		},
		"attempt-substituted": func(_ *testing.T, c *reviewedOwnerCase, _ Intent) {
			perm := c.perm
			perm.Attempt = "other-attempt"
			c.access.Reviewed, c.access.Policy.ReviewedPermission = &perm, &perm
		},
		"descriptor-on-preparation": func(_ *testing.T, c *reviewedOwnerCase, final Intent) {
			c.intent.Plan.Manifest = proto.CloneOf(c.intent.Plan.Manifest)
			c.intent.Plan.Manifest.Reviewed = proto.CloneOf(final.Plan.Manifest.GetReviewed())
		},
		"binding-substituted": func(_ *testing.T, c *reviewedOwnerCase, _ Intent) {
			c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
				b.Source.Files[0].SHA256 = "9999999999999999999999999999999999999999999999999999999999999999"
			})
		},
	}
	for name, change := range refused {
		t.Run(name+"-refused", func(t *testing.T) {
			c := newReviewedOwnerCase(t, kit)
			final := coldPreparation(t, c)
			change(t, c, final)
			if _, _, err := projectReviewed(c.intent, c.access); err == nil {
				t.Fatal("cold preparation projected without exact independent approval")
			}
		})
	}

	t.Run("final-without-descriptor-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.intent.Plan.Manifest = proto.CloneOf(c.intent.Plan.Manifest)
		c.intent.Plan.Manifest.Reviewed = nil
		if _, _, err := projectReviewed(c.intent, c.access); err == nil {
			t.Fatal("final reviewed plan without its descriptor was projected")
		}
	})

	t.Run("ordinary-preparation-with-forged-pair-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		perm := c.perm
		c.access.Reviewed, c.access.Policy.Reviewed, c.access.Policy.ReviewedPermission = nil, nil, nil
		c.buildSource(func(ev *OwnerEvidence) {
			ev.Reviewed, ev.ReviewedRevision = &perm, c.binding.Source.Revision
		})
		if _, err := c.auth.BuildEvidence(c.p.t.Context(), keyOf(c.intent)); err == nil {
			t.Fatal("forged reviewed pair accepted for ordinary cold preparation")
		}
	})

	t.Run("reply-tampered-preparation-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		reply, err := replyFor(reviewedRead(t, c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		wire := throughWire(t, reply)
		wire.Reviewed.Permission.Attempt = "other-attempt"
		digest, err := wire.Reviewed.digest()
		if err != nil {
			t.Fatalf("digest: %v", err)
		}
		wire.Reviewed.Digest = digest
		if _, err := throughWire(t, wire).read(keyOf(c.intent)); err == nil {
			t.Fatal("substituted attempt in a preparation reply was accepted")
		}
	})
}

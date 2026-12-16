package fleettransport

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// source is the controller's read of this fixture's current state, projected
// by the production rule and bound to this destination's pin. mutate, when set,
// tampers with the read the way a substituted or stale controller reply would.
func (c *reviewedOwnerCase) source(mutate func(*OwnerEvidence)) EvidenceSource {
	return func(ctx context.Context, _ Key) (OwnerEvidence, error) {
		intent := c.intent
		binding, err := (OwnerConnection{c.access.Endpoint, intent.Plan.Fence, intent.Grant}).digest()
		if err != nil {
			return OwnerEvidence{}, err
		}
		permission, revision, err := projectReviewed(intent, c.access)
		if err != nil {
			return OwnerEvidence{}, err
		}
		read := OwnerEvidence{
			Intent:           intent,
			History:          fleet.History{Request: intent.Grant.Request, Records: []*fv.FleetRecord{intent.Grant.Attempt}},
			Binding:          binding,
			Reviewed:         permission,
			ReviewedRevision: revision,
		}
		if mutate != nil {
			mutate(&read)
		}
		return read, nil
	}
}

// buildSource is the pre-preparation read: the same projected pair, but with
// the journal's own history, which the build path scans and the frame path does
// not, and continuity held so that the recheck runs.
func (c *reviewedOwnerCase) buildSource(mutate func(*OwnerEvidence)) {
	c.auth.Continuity = func() func() bool { return func() bool { return true } }
	c.auth.Evidence = func(ctx context.Context, key Key) (OwnerEvidence, error) {
		read, err := c.source(mutate)(ctx, key)
		if err != nil {
			return OwnerEvidence{}, err
		}
		read.History, err = c.auth.Journal.ReadFleetHistory(ctx, c.intent.Grant.Request.GetRequestId())
		return read, err
	}
}

// otherPermission is an approved permission for a different attempt.
func otherPermission(c *reviewedOwnerCase) *ReviewedPermission {
	other := c.perm
	other.Attempt = "other-attempt"
	return &other
}

func TestFleetR9_ReviewedDestinationPair(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("approved-pair-admitted-on-every-frame", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		if err := c.admit(); err != nil {
			t.Fatalf("matching reviewed pair refused: %v", err)
		}
		if err := c.admit(); err != nil {
			t.Fatalf("matching reviewed pair refused on reconnect: %v", err)
		}
	})

	t.Run("ordinary-nil-pair-unaffected", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.intent, c.fence = c.ordinary, c.ordinary.Plan.Fence
		c.access.Reviewed, c.access.Policy.Reviewed, c.access.Policy.ReviewedPermission = nil, nil, nil
		if err := c.admit(); err != nil {
			t.Fatalf("ordinary attempt with nil pair refused: %v", err)
		}
	})

	tampered := map[string]struct {
		mutate func(*reviewedOwnerCase, *OwnerEvidence)
		prep   func(*reviewedOwnerCase)
	}{
		"permission-missing-refused": {mutate: func(_ *reviewedOwnerCase, ev *OwnerEvidence) {
			ev.Reviewed = nil
		}},
		"revision-missing-refused": {mutate: func(_ *reviewedOwnerCase, ev *OwnerEvidence) {
			ev.ReviewedRevision = ""
		}},
		"permission-tampered-refused": {mutate: func(c *reviewedOwnerCase, ev *OwnerEvidence) {
			ev.Reviewed = otherPermission(c)
		}},
		"revision-tampered-refused": {mutate: func(_ *reviewedOwnerCase, ev *OwnerEvidence) {
			ev.ReviewedRevision = strings.Repeat("a", 40)
		}},
		"ordinary-evidence-with-pair-refused": {
			prep: func(c *reviewedOwnerCase) {
				c.intent, c.fence = c.ordinary, c.ordinary.Plan.Fence
				c.access.Reviewed, c.access.Policy.Reviewed, c.access.Policy.ReviewedPermission = nil, nil, nil
			},
			mutate: func(c *reviewedOwnerCase, ev *OwnerEvidence) {
				perm := c.perm
				ev.Reviewed, ev.ReviewedRevision = &perm, c.binding.Source.Revision
			},
		},
	}
	for name, tc := range tampered {
		t.Run(name, func(t *testing.T) {
			c := newReviewedOwnerCase(t, kit)
			if tc.prep != nil {
				tc.prep(c)
			}
			c.auth.Evidence = c.source(func(ev *OwnerEvidence) { tc.mutate(c, ev) })
			if err := c.admit(); err == nil {
				t.Fatal("reviewed pair not matching the local approval was admitted")
			}
		})
	}

	t.Run("stale-local-permission-refused", func(t *testing.T) {
		// The controller read predates a permission change at the Site.
		c := newReviewedOwnerCase(t, kit)
		stale, err := c.source(nil)(t.Context(), Key{})
		if err != nil {
			t.Fatalf("read before change: %v", err)
		}
		c.auth.Evidence = func(context.Context, Key) (OwnerEvidence, error) { return stale, nil }
		other := otherPermission(c)
		c.access.Reviewed, c.access.Policy.ReviewedPermission = other, other
		if err := c.admit(); err == nil {
			t.Fatal("stale pair admitted after the local permission changed")
		}
	})

	t.Run("stale-local-revision-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		stale, err := c.source(nil)(t.Context(), Key{})
		if err != nil {
			t.Fatalf("read before change: %v", err)
		}
		c.auth.Evidence = func(context.Context, Key) (OwnerEvidence, error) { return stale, nil }
		c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
			b.Source.Revision = strings.Repeat("b", 40)
		})
		if err := c.admit(); err == nil {
			t.Fatal("stale revision admitted after the local source revision changed")
		}
	})

	t.Run("pair-changed-across-recheck-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		reads := 0
		c.auth.Continuity = func() func() bool { return func() bool { return true } }
		c.auth.Evidence = c.source(func(ev *OwnerEvidence) {
			reads++
			if reads > 1 {
				ev.ReviewedRevision = strings.Repeat("c", 40)
			}
		})
		if err := c.admit(); err == nil {
			t.Fatal("pair that changed between the read and its recheck was admitted")
		}
	})

	t.Run("pair-stable-across-recheck-admitted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.auth.Continuity = func() func() bool { return func() bool { return true } }
		if err := c.admit(); err != nil {
			t.Fatalf("unchanged pair refused across recheck: %v", err)
		}
	})

	t.Run("build-evidence-tampered-pair-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.buildSource(func(ev *OwnerEvidence) { ev.ReviewedRevision = strings.Repeat("d", 40) })
		if _, err := c.auth.BuildEvidence(c.p.t.Context(), keyOf(c.intent)); err == nil {
			t.Fatal("build evidence with a tampered reviewed pair was accepted")
		}
	})

	t.Run("build-evidence-matching-pair-accepted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		c.buildSource(nil)
		if _, err := c.auth.BuildEvidence(c.p.t.Context(), keyOf(c.intent)); err != nil {
			t.Fatalf("build evidence with the matching reviewed pair refused: %v", err)
		}
	})
}

// TestFleetR9_ReviewedPairMatches pins the join itself, independent of the
// frame path that calls it.
func TestFleetR9_ReviewedPairMatches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	c := newReviewedOwnerCase(t, kit)
	perm := c.perm
	revision := c.binding.Source.Revision
	local := c.access
	cases := []struct {
		name string
		in   OwnerEvidence
		want bool
	}{
		{"matching", OwnerEvidence{Reviewed: &perm, ReviewedRevision: revision}, true},
		{"nil-pair-with-binding", OwnerEvidence{}, false},
		{"permission-only", OwnerEvidence{Reviewed: &perm}, false},
		{"revision-only", OwnerEvidence{ReviewedRevision: revision}, false},
		{"other-revision", OwnerEvidence{Reviewed: &perm, ReviewedRevision: strings.Repeat("e", 40)}, false},
		{"other-permission", OwnerEvidence{Reviewed: otherPermission(c), ReviewedRevision: revision}, false},
	}
	for _, tc := range cases {
		if got := reviewedPairMatches(local, tc.in); got != tc.want {
			t.Errorf("%s: reviewedPairMatches = %v, want %v", tc.name, got, tc.want)
		}
	}
	ordinary := Access{}
	if !reviewedPairMatches(ordinary, OwnerEvidence{}) {
		t.Error("ordinary nil pair refused")
	}
	if reviewedPairMatches(ordinary, OwnerEvidence{Reviewed: &perm, ReviewedRevision: revision}) {
		t.Error("ordinary access admitted a reviewed pair")
	}
}

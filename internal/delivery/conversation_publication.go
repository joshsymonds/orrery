package delivery

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/ownerintent"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A submission replaces Design content, not the owner's execution settings.
// Preserve older file grants only for the same audience. Once delivery is
// delegated, those destinations limit it instead of authorizing a second path.
func (s *state) keepSettings(a *v1.AgreeRequest) {
	current := s.agreement()
	keepScope(current, a)
	a.Profiles, a.ReviewLimits, a.SingleReviewer = current.Profiles, current.ReviewLimits, current.SingleReviewer
	a.Artifact = current.Artifact
	a.Destinations, a.DeliveryBounds = nil, nil
	if a.Publication != acceptanceOnly && a.Audience == current.Audience {
		a.Destinations = current.Destinations
		a.DeliveryBounds = proto.CloneOf(current.DeliveryBounds)
	}
}

// A route change is an owner amendment, never a side effect of changing
// repository defaults. Keep the existing exclusions in force.
func amendRoutes(m *v1.DesignSubmission, a *v1.AgreeRequest) error {
	if len(m.Destinations) == 0 {
		return nil
	}
	if m.Decision == draftDecision || a.Publication == acceptanceOnly {
		return invalid("name replacement destinations when agreeing publication")
	}
	for _, dest := range m.Destinations {
		if strings.TrimSpace(dest) == "" || !ownerintent.Names(m.OwnerInstruction, dest) {
			return denied("name each replacement destination in the current owner instruction")
		}
	}
	a.Publication = publicationRequired
	a.Destinations = slices.Clone(m.Destinations)
	if b := a.DeliveryBounds; b.GetDestinationsAreAudience() && !sameDestinations(b.Destinations, m.Destinations) {
		if m.Audience != "" {
			return invalid("resolve the replacement destinations with the stated audience")
		}
		// An explicit replacement changes the derived audience too.
		a.Audience = ""
	}
	return nil
}

func (c *Controller) publicationAgreement(ctx context.Context, s *state, a *v1.AgreeRequest) error {
	if a.Publication == acceptanceOnly || !filepath.IsAbs(a.Repository) {
		return nil // validateAgreement checks the path and any contradictory audience.
	}
	snapshot, err := c.submissionSnapshot(ctx, a.Repository, s.Checkout)
	if err != nil {
		return err
	}
	if a.Publication == unstated && a.AuthorizeWork && s.Generation > 0 &&
		obligation.Decision(s.Design) == publicationRequired {
		a.Publication = publicationRequired
	}
	if snapshot.Project != "" {
		s.ownerPrompt.Repository = "repository/" + snapshot.Project
		s.ownerPrompt.RepositoryVersion = snapshot.Version
	}
	return reconcilePublication(a, snapshot.Policy, s.Generation == 0)
}

func reconcilePublication(a *v1.AgreeRequest, p repositoryPolicy, first bool) error {
	if a.Publication == unstated {
		switch {
		case a.Audience != "":
			return invalid("agree that publication is required to name an audience")
		case !first:
			return nil // Existing unstated agreements retain their Change and artifact semantics.
		case p.Mandate && !p.Revoked:
			a.Publication = publicationRequired
		default:
			a.Publication = acceptanceOnly
		}
	}
	if a.Publication != publicationRequired {
		return nil
	}
	if p.Revoked && a.AuthorizeWork {
		return denied(
			"repository delivery was revoked; resolve publication with the owner or agree to stop at acceptance",
		)
	}
	bounds := proto.CloneOf(a.DeliveryBounds)
	if bounds == nil {
		bounds = new(v1.DeliveryBounds)
	}
	if err := publicationAudience(a, p, bounds); err != nil {
		return err
	}
	if err := limitAgreement(a, p, bounds); err != nil {
		return err
	}
	a.DelegateDelivery = a.AuthorizeWork
	return nil
}

func publicationAudience(a *v1.AgreeRequest, p repositoryPolicy, bounds *v1.DeliveryBounds) error {
	if len(a.Destinations) > 0 {
		bounds.Destinations = slices.Clone(a.Destinations)
	} else if len(bounds.Destinations) == 0 {
		bounds.Destinations = slices.Clone(p.Destinations)
	}
	if a.Audience == "" && len(a.Destinations) == 0 && p.Mandate {
		a.Audience = p.Audience
	}
	if a.Audience == "" && (len(a.Destinations) > 0 || p.Mandate) && len(bounds.Destinations) > 0 {
		a.Audience = strings.Join(bounds.Destinations, ", ")
		bounds.DestinationsAreAudience = true
	}
	if a.AuthorizeWork && strings.TrimSpace(a.Audience) == "" {
		return invalid("who should receive the accepted work? supply the agreed audience or end at acceptance")
	}
	return nil
}

func limitAgreement(a *v1.AgreeRequest, p repositoryPolicy, bounds *v1.DeliveryBounds) error {
	for _, excluded := range p.Exclusions {
		if !slices.Contains(bounds.Exclusions, excluded) {
			bounds.Exclusions = append(bounds.Exclusions, excluded)
		}
	}
	if slices.Contains(bounds.Exclusions, a.Audience) {
		return denied("the agreed audience is excluded; resolve the exception with the owner")
	}
	if count := len(bounds.Destinations); count > 0 {
		bounds.Destinations = slices.DeleteFunc(bounds.Destinations, func(dest string) bool {
			return slices.Contains(bounds.Exclusions, dest) ||
				len(p.Destinations) > 0 && !slices.Contains(p.Destinations, dest)
		})
		if len(bounds.Destinations) < count && (bounds.DestinationsAreAudience || len(a.Destinations) > 0) {
			return denied("resolve the excluded destination with the owner before agreeing publication")
		}
		if len(bounds.Destinations) == 0 {
			return denied(
				"no agreed destination remains within repository limits; resolve the exception with the owner",
			)
		}
	}
	if p.Provenance != "" && !proto.Equal(a.DeliveryBounds, bounds) {
		bounds.Provenance = p.Provenance
	}
	a.DeliveryBounds = bounds
	a.Destinations = nil
	return nil
}

func permitsDestination(bounds *v1.DeliveryBounds, dest string) bool {
	return !slices.Contains(bounds.GetExclusions(), dest) &&
		(len(bounds.GetDestinations()) == 0 || slices.Contains(bounds.Destinations, dest))
}

// A role can resolve the owner's words into members, but cannot turn an
// excluded member into an allowed route or vice versa.
func withinAudience(bounds *v1.DeliveryBounds, members []*v1.AudienceMember) error {
	for _, m := range members {
		if m.State != v1.AudienceState_AUDIENCE_STATE_REQUIRED {
			continue
		}
		if slices.Contains(bounds.GetExclusions(), m.Target) {
			return denied("audience member excluded by publication terms: " + m.Target)
		}
		for _, dest := range obligation.Destinations(m) {
			if !permitsDestination(bounds, dest) {
				return denied("destination outside publication terms: " + dest)
			}
		}
	}
	return nil
}

// Read on preparation, dispatch and confirmation for each source, even when
// another Design hosts the Release. A read failure is never an empty policy.
func (s *state) currentPublication(ctx context.Context, m *v1.ShippingMember, r *v1.Release) error {
	p, err := s.controller.submissionDefaults(ctx, s.agreement().Repository, s.Checkout)
	if err != nil {
		return err
	}
	return s.releasePolicy(p, m, r)
}

func (s *state) releasePolicy(p repositoryPolicy, m *v1.ShippingMember, r *v1.Release) error {
	if failure := s.checkPublicationPolicy(p); failure != nil {
		return failure
	}
	if err := s.combinedBounds(r); err != nil {
		return err
	}
	// Earlier private agreements can have concrete targets without a
	// resolved audience. Check the actual destinations of this source too.
	current := &v1.DeliveryBounds{Destinations: p.Destinations, Exclusions: p.Exclusions}
	for _, d := range r.Destinations {
		if servesDestination(m, d) && !slices.Contains(r.Dropped, d) && !permitsDestination(current, d) {
			return denied("repository no longer authorizes delivery to " + d)
		}
	}
	return nil
}

// A combined revision contains every source, even at a destination only
// one member owes. Membership cannot override another source's limits.
func (s *state) combinedBounds(r *v1.Release) error {
	for _, d := range r.Destinations {
		if !slices.Contains(r.Dropped, d) && !permitsDestination(s.agreement().DeliveryBounds, d) {
			return denied(s.id + " excludes publication of this revision to " + d)
		}
	}
	return nil
}

func (s *state) checkPublicationPolicy(p repositoryPolicy) error {
	if p.Revoked {
		return denied("repository delivery revoked for " + s.id)
	}
	a := s.agreement()
	if slices.Contains(p.Exclusions, a.Audience) {
		return denied("repository excludes the audience of " + s.id)
	}
	members := obligation.Members(s.Design)
	if err := withinAudience(a.DeliveryBounds, members); err != nil {
		return err
	}
	return withinAudience(&v1.DeliveryBounds{Destinations: p.Destinations, Exclusions: p.Exclusions}, members)
}

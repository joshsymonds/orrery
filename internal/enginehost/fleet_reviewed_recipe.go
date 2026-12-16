package enginehost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

// The reporter's private recipe is the full proof.RecipeRequest the reporter decodes, with every host location replaced by a
// logical sandbox name: the work root, the reports artifacts and the reviewed checkout. Nothing else is rewritten.
const (
	reviewedRecipeRoot       = "work"
	reviewedRecipeArtifacts  = "reports/members"
	reviewedRecipeRepository = "reviewed"
)

// Recipe returns the canonical private recipe JSON of this reservation, the request blob of ft.ReviewedRequest. It is the
// authorized proof.RecipeRequest the reopened check resolved, carrying the attempt the caller verified. The attempt is taken
// from attemptID only when the carried request has none; a different carried attempt is a substitution and nothing is guessed.
// The reservation is refused with ErrReviewedAuthority when the carried identity is incomplete, and the recipe is refused when
// a host location of the reservation would be disclosed. The reservation itself is never changed.
func (r ReviewedReservation) Recipe(attemptID string) ([]byte, error) {
	req := r.exchange.req
	if err := proof.CheckVersion(req.Version); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReviewedAuthority, err)
	}
	if attemptID == "" || req.Pin.Base == "" || r.Source != req.Pin.Base || req.Pin.Repository == "" ||
		req.Manifest == nil || len(req.Expected) == 0 {
		return nil, ErrReviewedAuthority
	}
	if req.AttemptID != "" && req.AttemptID != attemptID {
		return nil, ErrReviewedSubstitution
	}
	doc := req
	doc.Root = reviewedRecipeRoot
	doc.Artifacts = reviewedRecipeArtifacts
	doc.Pin.Repository = reviewedRecipeRepository
	doc.Pin.Original = slices.Clone(req.Pin.Original)
	doc.AttemptID = attemptID
	doc.Delivery = slices.Clone(req.Delivery)
	doc.Expected = slices.Clone(req.Expected)
	doc.Recheck = slices.Clone(req.Recheck)
	doc.Claims = slices.Clone(req.Claims)
	doc.Manifest = proto.CloneOf(req.Manifest)
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode reviewed recipe: %w", err)
	}
	for _, host := range []string{req.Root, req.Artifacts, req.Pin.Repository} {
		if discloses(data, host) {
			return nil, fmt.Errorf("%w: recipe would disclose a host location", ErrReviewedAuthority)
		}
	}
	return data, nil
}

// discloses reports whether the encoded recipe contains the host location, in the form json.Marshal writes it.
func discloses(data []byte, host string) bool {
	if host == "" {
		return false
	}
	quoted, err := json.Marshal(host)
	if err != nil {
		return true
	}
	return bytes.Contains(data, quoted[1:len(quoted)-1])
}

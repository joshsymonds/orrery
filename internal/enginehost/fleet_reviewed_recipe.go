package enginehost

import (
	"encoding/json"
	"fmt"
)

// The reporter's private recipe names only logical sandbox paths and a logical repository. The work root, the reports
// artifacts and the reviewed pin are fixed names. No host path, repository path or secret enters the recipe.
const (
	reviewedRecipeRoot       = "work"
	reviewedRecipeArtifacts  = "reports/members"
	reviewedRecipeRepository = "reviewed"
)

// reviewedRecipePin is the logical pin of the reviewed recipe.
type reviewedRecipePin struct {
	Repository string `json:"repository"`
}

// reviewedRecipeDoc is the canonical private recipe document. Its field order is fixed by its declaration.
type reviewedRecipeDoc struct {
	Root      string            `json:"root"`
	Artifacts string            `json:"artifacts"`
	Pin       reviewedRecipePin `json:"pin"`
}

// Recipe returns the canonical private recipe JSON of this reservation, the request blob of ft.ReviewedRequest. It is produced
// only from the identity the reopened check resolved: the reviewed source must be the pin base the check resolved, the pin must
// name its repository, the selected manifest must be present, and the expected witnesses must be non-empty. A reservation that
// lacks any of them is refused with ErrReviewedAuthority, and nothing is guessed to fill the gap.
func (r ReviewedReservation) Recipe() ([]byte, error) {
	req := r.exchange.req
	if req.Pin.Base == "" || r.Source != req.Pin.Base || req.Pin.Repository == "" || req.Manifest == nil ||
		len(req.Expected) == 0 {
		return nil, ErrReviewedAuthority
	}
	data, err := json.Marshal(reviewedRecipeDoc{
		Root:      reviewedRecipeRoot,
		Artifacts: reviewedRecipeArtifacts,
		Pin:       reviewedRecipePin{Repository: reviewedRecipeRepository},
	})
	if err != nil {
		return nil, fmt.Errorf("encode reviewed recipe: %w", err)
	}
	return data, nil
}

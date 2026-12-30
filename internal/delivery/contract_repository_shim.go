package delivery

import (
	"context"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Isolated co-contract build only. Remove when assembling co-repository.
type repositoryPolicy struct {
	Audience, Provenance     string
	Destinations, Exclusions []string
	Mandate, Revoked         bool
}

func (*Controller) submissionDefaults(context.Context, string, *v1.ProjectCheckout) (repositoryPolicy, error) {
	return repositoryPolicy{}, nil
}

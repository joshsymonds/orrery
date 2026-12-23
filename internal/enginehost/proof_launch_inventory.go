package enginehost

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type discoveredRecipe struct {
	actual    *v1.ProofRecord_Manifest
	expected  []proof.RecipeExpected
	atRuntime bool
}

func (x *projectExchange) snapshot(actual *v1.ProofRecord_Manifest) discoveredRecipe {
	check := slices.ContainsFunc(actual.Config, func(c *v1.ProofRecord_Input) bool {
		return c.GetName() == proof.RuntimeCheckSeal && c.Identity == proof.RuntimeCheckIdentity &&
			c.Provenance == proof.RuntimeCheckProvenance && c.State == proofIntact &&
			c.Sha256 == fmt.Sprintf("%x", sha256.Sum256([]byte(c.Identity)))
	})
	return discoveredRecipe{
		actual:    proto.CloneOf(actual),
		expected:  slices.Clone(x.req.Expected),
		atRuntime: check && len(x.req.Recheck) != 0 && !x.emptySelection && len(proof.InputGaps(actual)) == 0,
	}
}

type launchKey struct{}

type reservedInventory struct {
	inventory discoveryResults
	fence     proof.Fence
	stage     proof.StageKey
}

func (inv *RecipeInventory) launchContext(
	ctx context.Context,
	auth proof.RunAuthority,
	fence proof.Fence,
) context.Context {
	if inv == nil || inv.first == nil || inv.first.Stage != auth.Access.Stage || fence.WorkID == "" {
		return ctx
	}
	return context.WithValue(ctx, launchKey{}, reservedInventory{inv.first.inventory, fence, auth.Access.Stage})
}

func (r reservedInventory) matches(auth proof.RunAuthority, fence proof.Fence) bool {
	return r.fence == fence && r.stage == auth.Access.Stage && !auth.Fresh && !auth.Independent &&
		auth.FreshnessID == ""
}

// The digest lookup includes the full reviewed request. Check the review
// pin and revision availability again. Each launch owns the slice it filters.
// The reporter compares its runtime discovery with both the manifest and
// selected expectations before executing. No discovery directory survives.
func (x *projectExchange) restoreLaunch(
	ctx context.Context,
	stored discoveredRecipe,
) (*v1.ProofRecord_Manifest, error) {
	if _, err := x.verifiedHost(ctx); err != nil {
		return nil, err
	}
	x.req.Recheck = x.req.Expected
	x.req.Expected = slices.Clone(stored.expected)
	x.req.Manifest = proto.CloneOf(stored.actual)
	return x.req.Manifest, nil
}

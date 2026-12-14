package main

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func discover(_ context.Context, r Request, recipe proof.Recipe, _ Execute) (Result, error) {
	m := &v1.ProofRecord_Manifest{
		Recipe: recipe.ID, Argv: recipe.Argv, Directory: recipe.Directory, DeclarationSha256: r.DeclarationSHA256,
		Coverage: &v1.ProofRecord_Coverage{Kind: r.Phase, Basis: r.Base, Gaps: []string{"discovery unavailable"}},
	}
	return Result{Manifest: m, Expected: r.Expected}, nil
}

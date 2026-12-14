package main

import (
	"context"

	"github.com/joshsymonds/orrery/internal/proof"
)

func goBatch(_ context.Context, r Request, _ proof.Recipe, _ Execute) (Result, error) {
	return unavailable(r, "Go batch unavailable"), nil
}

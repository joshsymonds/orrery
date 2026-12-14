package main

import (
	"context"

	"github.com/joshsymonds/orrery/internal/proof"
)

func auxiliary(_ context.Context, r Request, _ proof.Recipe, _ Execute) (Result, error) {
	return unavailable(r, "auxiliary batch unavailable"), nil
}

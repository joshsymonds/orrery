package main

import (
	"context"
	"path/filepath"
	"testing"
)

// syntheticFleetRuntime is the installed runtime the daemon tests give an activated fleet (see options.fleetRuntime). It
// is installedArtifacts' runtime, whose output the controller's executable names as bin/orreryd beneath it, so the
// controller verifies that output and nothing the test binary or the installed profile holds.
func syntheticFleetRuntime(t *testing.T) *fleetRuntimeSeam {
	t.Helper()
	reader, _ := installedArtifacts(t)
	return &fleetRuntimeSeam{
		executable: func() (string, error) {
			root, err := reader.Deployment(context.Background())
			if err != nil {
				return "", err
			}
			return filepath.Join(root, "bin", "orreryd"), nil
		},
		release: reader.Release,
	}
}

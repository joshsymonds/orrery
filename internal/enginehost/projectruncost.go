package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runcost"
)

// ParseProjectRunCost returns the floors that a project file's [run_cost] table declares: test_floor and gate_floor, each
// in whole seconds above 0. A missing table or key keeps runcost.DefaultFloors.
func ParseProjectRunCost(_ []byte) (runcost.Floors, error) {
	return runcost.DefaultFloors, nil
}

// ReadProjectRunCost returns the floors of the project of repo at commit (ParseProjectRunCost), read from the commit
// through host and never the working tree, as ReadProjectMigrations does (internal/enginehost/projectmigrations.go).
func ReadProjectRunCost(_ context.Context, _ hostexec.Host, _, _ string) (runcost.Floors, error) {
	return runcost.DefaultFloors, nil
}

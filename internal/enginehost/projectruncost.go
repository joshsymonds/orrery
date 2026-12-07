package enginehost

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/runcost"
)

// projectRunCostKey is the top-level key of a project file's run_cost table, and the keys under it that set the floor of
// a test and the floor of a gate, in whole seconds.
const (
	projectRunCostKey   = "run_cost"
	projectTestFloorKey = "test_floor"
	projectGateFloorKey = "gate_floor"
)

// maxRunCostFloorSeconds is the largest floor whose duration fits in a time.Duration.
const maxRunCostFloorSeconds = math.MaxInt64 / int64(time.Second)

// ParseProjectRunCost returns the floors that a project file in data declares in its run_cost table: test_floor and
// gate_floor, each a whole number of seconds above 0. Each one given replaces that field of runcost.DefaultFloors; a
// file with no run_cost table, or a table with no key, keeps the defaults. A file that is not TOML comes back wrapped.
// Any other key under the table, a value that is not a TOML integer, and an integer that is 0 or less or too large for
// a duration are refused with an *epicFieldError naming the field.
func ParseProjectRunCost(data []byte) (runcost.Floors, error) {
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return runcost.Floors{}, fmt.Errorf("parse project run cost: %w", err)
	}
	raw, found := doc[projectRunCostKey]
	if !found {
		return runcost.DefaultFloors, nil
	}
	table, isTable := raw.(map[string]any)
	if !isTable {
		return runcost.Floors{}, &epicFieldError{field: projectRunCostKey, reason: reasonNotTable}
	}
	// The keys are checked in name order, so the refusal for a table with several wrong keys is the same every time.
	for _, key := range slices.Sorted(maps.Keys(table)) {
		if key != projectTestFloorKey && key != projectGateFloorKey {
			return runcost.Floors{}, &epicFieldError{field: projectRunCostKey + "." + key, reason: reasonUnknownKey}
		}
	}
	floors := runcost.DefaultFloors
	for _, key := range slices.Sorted(maps.Keys(table)) {
		floor, err := runCostFloor(projectRunCostKey+"."+key, table[key])
		if err != nil {
			return runcost.Floors{}, err
		}
		if key == projectTestFloorKey {
			floors.Test = floor
		} else {
			floors.Gate = floor
		}
	}
	return floors, nil
}

// runCostFloor returns value, the value of field, as a floor: a TOML integer from 1 to maxRunCostFloorSeconds, in
// seconds. Any other value is refused naming the field.
func runCostFloor(field string, value any) (time.Duration, error) {
	seconds, isInteger := value.(int64)
	if !isInteger {
		return 0, &epicFieldError{field: field, reason: reasonNotInteger}
	}
	if seconds < 1 || seconds > maxRunCostFloorSeconds {
		return 0, &epicFieldError{
			field:  field,
			reason: fmt.Sprintf("outside 1 to %d seconds", maxRunCostFloorSeconds),
		}
	}
	return time.Duration(seconds) * time.Second, nil
}

// ReadProjectRunCost returns the floors that the project of repo declares at commit (ParseProjectRunCost), read from the
// commit through host and never the working tree, as ReadProjectMigrations does. A commit with no project file gives
// runcost.DefaultFloors. It returns an error when the commit does not resolve or the file's run_cost table does not
// parse.
func ReadProjectRunCost(ctx context.Context, host hostexec.Host, repo, commit string) (runcost.Floors, error) {
	resolved, err := stepGitResolve(ctx, host, repo, commit)
	if err != nil {
		return runcost.Floors{}, fmt.Errorf("resolve commit: %w", err)
	}
	data, found, err := baseReader(ctx, host, repo, resolved)(projectFileRel)
	if err != nil {
		return runcost.Floors{}, err
	}
	if !found {
		return runcost.DefaultFloors, nil
	}
	return ParseProjectRunCost(data)
}

package gates

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// blueprintKinds is the one list of the blueprint language's artifact kinds, the kinds of sheet the round 11 drawings
// name: a web page (web), a phone screen (phone), a terminal screen (tui), command output (cli), a request and answer
// (api), who calls whom (seq), a fault step by step (fault), config (config), schema (schema), a code shape (code), a
// measure (measure) and a scenario (scenario). A [blueprints] table names a capture command for each of them.
func blueprintKinds() []string {
	return []string{
		"web", "phone", "tui", "cli", "api", "seq", "fault", "config", "schema", "code", "measure", "scenario",
	}
}

const (
	// blueprintArgvKey, blueprintLimitKey and blueprintPathsKey are the keys a [blueprints.KIND] table holds: the
	// capture command, the longest it may run in whole seconds, and the harness paths it needs.
	blueprintArgvKey  = "argv"
	blueprintLimitKey = "limit"
	blueprintPathsKey = "paths"
	// momentToken is the text that, in an argv element, marks its kind as one that reads the running system.
	momentToken = "{moment}"
)

// blueprintKeys lists the keys a [blueprints.KIND] table may hold.
func blueprintKeys() []string {
	return []string{blueprintArgvKey, blueprintLimitKey, blueprintPathsKey}
}

// Blueprint is one artifact kind's capture command as a project file declares it. Kind is one of blueprintKinds. Argv
// names the command and its arguments; Limit bounds how long it may run; Paths names the harness paths it needs, and is
// nil when it needs none. ReadsRunningSystem is true when an argv element holds {moment}, which marks a kind that reads
// the running system.
type Blueprint struct {
	Kind               string
	Argv               []string
	Limit              time.Duration
	Paths              []string
	ReadsRunningSystem bool
}

// blueprintFile is one [blueprints.KIND] table as the file spells it. Whether a key is present is read from the
// metadata, as gateFile's is.
type blueprintFile struct {
	Argv  []string `toml:"argv"`
	Limit int64    `toml:"limit"`
	Paths []string `toml:"paths"`
}

type blueprintDocument struct {
	Blueprints map[string]blueprintFile `toml:"blueprints"`
}

// ParseBlueprints reads the [blueprints] table of a project file: a capture command for each artifact kind the file
// names, in kind order. path names the file in errors; data is its contents. A file with no blueprints table declares
// none, and a nil slice comes back with a nil error. A kind that is not in blueprintKinds, a key under a kind that is
// not argv, limit or paths, and any other unknown top-level key of the file are refused naming it. The other tables of
// the project file are left to their own readers.
func ParseBlueprints(path string, data []byte) ([]Blueprint, error) {
	var doc blueprintDocument
	md, err := toml.Decode(string(data), &doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err = checkFile(md, true); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return toBlueprints(path, md, doc)
}

// checkBlueprintKeys refuses a key under the blueprints table that the format does not define: a kind that is not one of
// blueprintKinds, or a key under a kind that is not one of blueprintKeys. The table itself and each kind's table pass.
func checkBlueprintKeys(md toml.MetaData) error {
	for _, key := range md.Keys() {
		switch {
		case len(key) == 1 && key[0] == sectionBlueprints:
		case len(key) == 2 && key[0] == sectionBlueprints && slices.Contains(blueprintKinds(), key[1]):
		case len(key) == 3 && key[0] == sectionBlueprints && slices.Contains(blueprintKinds(), key[1]) &&
			slices.Contains(blueprintKeys(), key[2]):
		case key[0] != sectionBlueprints:
		case !slices.Contains(blueprintKinds(), key[1]):
			return fmt.Errorf("unknown blueprint kind %q", key[1])
		default:
			return fmt.Errorf("unknown key %s", strings.Join(key, "."))
		}
	}
	return nil
}

// toBlueprints checks every kind's table and returns the capture commands sorted by kind.
func toBlueprints(path string, md toml.MetaData, doc blueprintDocument) ([]Blueprint, error) {
	var out []Blueprint
	for _, kind := range slices.Sorted(maps.Keys(doc.Blueprints)) {
		b, err := toBlueprint(md, kind, doc.Blueprints[kind])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, b)
	}
	return out, nil
}

// toBlueprint checks one kind's table and returns it as a Blueprint. The argv and limit must be present; the argv must
// hold at least one element and none may be empty, the limit must be 1 second or more and fit a duration, and no path
// may be empty.
func toBlueprint(md toml.MetaData, kind string, raw blueprintFile) (Blueprint, error) {
	for _, key := range []string{blueprintArgvKey, blueprintLimitKey} {
		if !md.IsDefined(sectionBlueprints, kind, key) {
			return Blueprint{}, fmt.Errorf("blueprints.%s: missing key %q", kind, key)
		}
	}
	if len(raw.Argv) == 0 {
		return Blueprint{}, fmt.Errorf("blueprints.%s: argv is empty", kind)
	}
	if slices.Contains(raw.Argv, "") {
		return Blueprint{}, fmt.Errorf("blueprints.%s: argv has an empty element", kind)
	}
	if raw.Limit < 1 || raw.Limit > maxLimitSeconds {
		return Blueprint{}, fmt.Errorf(
			"blueprints.%s: limit %d is outside 1 to %d seconds", kind, raw.Limit, maxLimitSeconds,
		)
	}
	if slices.Contains(raw.Paths, "") {
		return Blueprint{}, fmt.Errorf("blueprints.%s: paths has an empty element", kind)
	}
	return Blueprint{
		Kind:  kind,
		Argv:  raw.Argv,
		Limit: time.Duration(raw.Limit) * time.Second,
		Paths: raw.Paths,
		ReadsRunningSystem: slices.ContainsFunc(raw.Argv, func(arg string) bool {
			return strings.Contains(arg, momentToken)
		}),
	}, nil
}

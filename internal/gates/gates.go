// Package gates reads gate definitions: the [gates] tables of an epic's gates file and of a project file. Each
// [gates.NAME] table names one gate: either an argv that runs it with the pool members it needs, or an agent that
// checks its must and must_not assertions. Either way the table names the longest the gate may run, and it may say what
// the gate covers in a note. An argv gate may be declared always, so it runs on every verification of a candidate
// whatever the verification choice picks.
package gates

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// DefaultPool is the pool a gate takes its member from when it names no needs.
const DefaultPool = "gate"

// Need is a count of members a gate takes from one pool.
type Need struct {
	Pool  string
	Count int
}

// Kinds of assertion: a must is confirmed when it holds, a must not when it does not.
const (
	KindMust    = "must"
	KindMustNot = "must not"
)

// Assertion is one statement an agent gate checks, with its Kind.
type Assertion struct {
	Text string
	Kind string
}

// Requirement is an amount of each resource a gate declares it starts with: Cores of its CPUs, MemBytes of its memory,
// GPU of its GPUs and VRAMBytes of its video memory. It has the fields of grants.Requirement, to which it converts.
type Requirement struct {
	Cores     float64
	MemBytes  int64
	GPU       float64
	VRAMBytes int64
}

// Gate is one named gate as a file defines it. Argv names the program and its arguments; Limit bounds how long
// the program may run; Needs names the pool members the gate holds while it runs. An agent gate instead names
// Agent, which checks Assertions, and holds no argv or needs. Note says what the gate covers, for the judge that picks a
// candidate's verification to read, and is empty when the definition gives none. Always marks an argv gate that runs on
// every verification whatever that choice says, such as a lint or a repo-wide scan a narrow check misses. An agent gate
// is never always, since it is never a Done gate. Starting is the amount of cores, memory, GPUs and video memory the gate
// declares it starts with, zero in each amount it does not declare; an agent gate declares none.
type Gate struct {
	// PlanBaseline authorizes one measured cost run at this project revision across compatible Plan members.
	PlanBaseline bool `json:"planBaseline,omitempty"`
	Name         string
	Argv         []string
	Limit        time.Duration
	Needs        []Need
	Agent        string
	Assertions   []Assertion
	Always       bool
	Note         string
	Starting     Requirement
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// maxLimitSeconds is the largest limit whose duration fits in a time.Duration.
const maxLimitSeconds = math.MaxInt64 / int64(time.Second)

const (
	// sectionGates is the top-level table that holds every gate.
	sectionGates = "gates"
	// sectionPools is the top-level table of a project file that internal/pools reads.
	sectionPools = "pools"
	// sectionReviewers is the top-level array of tables of a project file that internal/reviewers reads.
	sectionReviewers = "reviewers"
	// sectionRelease is the top-level table of a project file that internal/enginehost reads.
	sectionRelease = "release"
	// sectionMigrations is the top-level table of a project file, which declares its migrations, that
	// internal/enginehost reads.
	sectionMigrations = "migrations"
	// sectionReports is the top-level table of a project file, which declares each gate's test report, that
	// internal/testreport reads.
	sectionReports = "reports"
	// sectionRunCost is the top-level table of a project file, which sets the run-cost floors, that internal/enginehost
	// reads.
	sectionRunCost = "run_cost"
	// sectionBlueprints is the top-level table of a project file, which declares each artifact kind's capture command.
	// Its keys are checked here, and ParseBlueprints reads it.
	sectionBlueprints = "blueprints"
	// keyAgent is the gate key that names the agent an agent gate runs.
	keyAgent = "agent"
	// keyNeeds is the gate key that names the pool members a gate takes.
	keyNeeds = "needs"
	// keyMust and keyMustNot are the gate keys that name the assertions of an agent gate.
	keyMust    = "must"
	keyMustNot = "must_not"
	// keyAlways is the gate key that marks an argv gate as run on every verification, and keyNote the key that says
	// what a gate covers.
	keyAlways = "always"
	keyNote   = "note"
	// keyCores, keyMemory, keyGPU and keyVRAM are the gate keys that declare the starting requirement of an argv gate.
	keyCores  = "cores"
	keyMemory = "memory"
	keyGPU    = "gpu"
	keyVRAM   = "vram"
)

// startingKeys returns the keys that declare a command gate's starting requirement.
func startingKeys() []string {
	return []string{keyCores, keyMemory, keyGPU, keyVRAM}
}

// gateFile is one [gates.NAME] table as the file spells it. Whether a key is present is read from the metadata,
// since a zero value cannot tell a missing key from one set to zero.
type gateFile struct {
	PlanBaseline bool             `toml:"plan_baseline"`
	Argv         []string         `toml:"argv"`
	Limit        int64            `toml:"limit"`
	Needs        map[string]int64 `toml:"needs"`
	Agent        string           `toml:"agent"`
	Must         []string         `toml:"must"`
	MustNot      []string         `toml:"must_not"`
	Always       bool             `toml:"always"`
	Note         string           `toml:"note"`
	Cores        float64          `toml:"cores"`
	Memory       string           `toml:"memory"`
	GPU          float64          `toml:"gpu"`
	VRAM         string           `toml:"vram"`
}

type gateDocument struct {
	Gates map[string]gateFile `toml:"gates"`
}

// definedKeys lists the keys a [gates.NAME] table may hold.
func definedKeys(project bool) []string {
	keys := []string{
		"argv", keyAgent, "limit", keyNeeds, keyMust, keyMustNot, keyAlways, keyNote,
		keyCores, keyMemory, keyGPU, keyVRAM,
	}
	if project {
		keys = append(keys, "plan_baseline")
	}
	return keys
}

// ParseFile reads an epic gates file. path names the file in errors; data is its contents. The [gates] table must
// exist, though it may hold no gates. The gates come back sorted by name.
func ParseFile(path string, data []byte) ([]Gate, error) {
	md, doc, err := decode(path, data, false)
	if err != nil {
		return nil, err
	}
	if !md.IsDefined(sectionGates) {
		return nil, fmt.Errorf("%s: missing [gates] table", path)
	}
	return toGates(path, md, doc)
}

// ParseProject reads a project file. path names the file in errors; data is its contents. The [gates] table may be
// absent. The pools table and every key under it are left to internal/pools, the release and migrations tables and
// every key under them to internal/enginehost, which reads them, the reports tables to internal/testreport, and the
// run_cost table and every key under it to internal/enginehost too, and the blueprints table to ParseBlueprints, whose
// keys are checked here. The gates come back sorted by name.
func ParseProject(path string, data []byte) ([]Gate, error) {
	md, doc, err := decode(path, data, true)
	if err != nil {
		return nil, err
	}
	return toGates(path, md, doc)
}

// decode reads the file and refuses any key it does not define. project admits the pools, reviewers, release,
// migrations, reports, run_cost and blueprints tables of a project file.
func decode(path string, data []byte, project bool) (toml.MetaData, gateDocument, error) {
	var doc gateDocument
	md, err := toml.Decode(string(data), &doc)
	if err != nil {
		return toml.MetaData{}, gateDocument{}, fmt.Errorf("%s: %w", path, err)
	}
	if err = checkFile(md, project); err != nil {
		return toml.MetaData{}, gateDocument{}, fmt.Errorf("%s: %w", path, err)
	}
	return md, doc, nil
}

// checkFile refuses a file's keys the format does not define (checkKeys) and, in project mode, a kind or key under the
// blueprints table that it does not define (checkBlueprintKeys).
func checkFile(md toml.MetaData, project bool) error {
	if err := checkKeys(md, project); err != nil {
		return err
	}
	if !project {
		return nil
	}
	return checkBlueprintKeys(md)
}

// checkKeys refuses any key the format does not define. Keys match exactly, so ARGV is refused rather than read as
// argv. The keys of a needs table are pool names, checked with the needs. In project mode the pools, reviewers,
// release, migrations, reports, run_cost and blueprints tables and every key under them pass here, since
// internal/pools, internal/reviewers, internal/enginehost, internal/testreport and ParseBlueprints read them; a gates
// file refuses them. The kinds and keys under blueprints are checked by checkBlueprintKeys.
func checkKeys(md toml.MetaData, project bool) error {
	keys := definedKeys(project)
	for _, key := range md.Keys() {
		switch {
		case len(key) == 1 && key[0] == sectionGates:
		case len(key) == 2 && key[0] == sectionGates:
			if !namePattern.MatchString(key[1]) {
				return fmt.Errorf("gate %q: name must match [a-z][a-z0-9_]*", key[1])
			}
		case len(key) == 3 && key[0] == sectionGates && slices.Contains(keys, key[2]):
		case len(key) == 4 && key[0] == sectionGates && key[2] == keyNeeds:
		case project && slices.Contains(
			[]string{
				sectionPools, sectionReviewers, sectionRelease, sectionMigrations, sectionReports, sectionRunCost,
				sectionBlueprints,
			},
			key[0],
		):
		default:
			return fmt.Errorf("unknown key %s", key)
		}
	}
	return nil
}

// toGates checks every gate and returns them sorted by name.
func toGates(path string, md toml.MetaData, doc gateDocument) ([]Gate, error) {
	var out []Gate
	for _, name := range slices.Sorted(maps.Keys(doc.Gates)) {
		g, err := toGate(md, name, doc.Gates[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, g)
	}
	return out, nil
}

// toGate checks one gate's table and returns it as a Gate. A table with an agent key is an agent gate; any other is
// an argv gate.
func toGate(md toml.MetaData, name string, raw gateFile) (Gate, error) {
	if md.IsDefined(sectionGates, name, keyAgent) {
		return toAgentGate(md, name, raw)
	}
	return toArgvGate(md, name, raw)
}

// toArgvGate checks an argv gate's table and returns it as a Gate.
func toArgvGate(md toml.MetaData, name string, raw gateFile) (Gate, error) {
	if raw.PlanBaseline && raw.Always {
		return Gate{}, fmt.Errorf("gate %q cannot combine always with plan_baseline", name)
	}
	if err := requireKeys(md, name, "argv", "limit"); err != nil {
		return Gate{}, err
	}
	for _, key := range []string{keyMust, keyMustNot} {
		if md.IsDefined(sectionGates, name, key) {
			return Gate{}, fmt.Errorf("gate %q: %s cannot sit beside argv", name, key)
		}
	}
	if err := checkArgv(name, raw.Argv); err != nil {
		return Gate{}, err
	}
	limit, err := toLimit(name, raw.Limit)
	if err != nil {
		return Gate{}, err
	}
	needs, err := toNeeds(md, name, raw.Needs)
	if err != nil {
		return Gate{}, err
	}
	note, err := toNote(md, name, raw.Note)
	if err != nil {
		return Gate{}, err
	}
	starting, err := toStarting(md, name, raw)
	if err != nil {
		return Gate{}, err
	}
	return Gate{
		PlanBaseline: raw.PlanBaseline,
		Name:         name,
		Argv:         raw.Argv,
		Limit:        limit,
		Needs:        needs,
		Always:       raw.Always,
		Note:         note,
		Starting:     starting,
	}, nil
}

// toAgentGate checks an agent gate's table and returns it as a Gate. It takes no argv, no needs, no always and no
// starting requirement, since an agent gate is never a Done gate and so never runs on a verification.
func toAgentGate(md toml.MetaData, name string, raw gateFile) (Gate, error) {
	for _, key := range append([]string{"argv", keyNeeds, keyAlways, "plan_baseline"}, startingKeys()...) {
		if md.IsDefined(sectionGates, name, key) {
			return Gate{}, fmt.Errorf("gate %q: %s cannot sit beside agent", name, key)
		}
	}
	if err := requireKeys(md, name, keyAgent, "limit"); err != nil {
		return Gate{}, err
	}
	if raw.Agent == "" {
		return Gate{}, fmt.Errorf("gate %q: agent is empty", name)
	}
	limit, err := toLimit(name, raw.Limit)
	if err != nil {
		return Gate{}, err
	}
	assertions, err := toAssertions(name, raw)
	if err != nil {
		return Gate{}, err
	}
	note, err := toNote(md, name, raw.Note)
	if err != nil {
		return Gate{}, err
	}
	return Gate{Name: name, Agent: raw.Agent, Limit: limit, Assertions: assertions, Note: note}, nil
}

// toNote returns a gate's note, trimmed of surrounding white space. A table with no note key has none, and a note
// whose value is blank is refused, since it says nothing of what the gate covers.
func toNote(md toml.MetaData, name, note string) (string, error) {
	if !md.IsDefined(sectionGates, name, keyNote) {
		return "", nil
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return "", fmt.Errorf("gate %q: note is empty", name)
	}
	return note, nil
}

// requireKeys refuses the first of keys that the [gates.NAME] table does not define.
func requireKeys(md toml.MetaData, name string, keys ...string) error {
	for _, key := range keys {
		if !md.IsDefined(sectionGates, name, key) {
			return fmt.Errorf("gate %q: missing key %q", name, key)
		}
	}
	return nil
}

// toAssertions checks an agent gate's must and must_not entries and returns them as Assertions: the musts first, then
// the must_nots, each in its file order. A gate needs at least one entry between them.
func toAssertions(name string, raw gateFile) ([]Assertion, error) {
	if len(raw.Must)+len(raw.MustNot) == 0 {
		return nil, fmt.Errorf("gate %q: an agent gate needs a must or must_not assertion", name)
	}
	var out []Assertion
	for _, list := range []struct {
		key   string
		kind  string
		texts []string
	}{{keyMust, KindMust, raw.Must}, {keyMustNot, KindMustNot, raw.MustNot}} {
		if slices.Contains(list.texts, "") {
			return nil, fmt.Errorf("gate %q: %s has an empty element", name, list.key)
		}
		for _, text := range list.texts {
			out = append(out, Assertion{Text: text, Kind: list.kind})
		}
	}
	return out, nil
}

// checkArgv refuses an empty argv, an empty element of one, and a program name without a slash. argv[0] is a path:
// the gate never looks it up on PATH.
func checkArgv(name string, argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("gate %q: argv is empty", name)
	}
	if slices.Contains(argv, "") {
		return fmt.Errorf("gate %q: argv has an empty element", name)
	}
	if !strings.Contains(argv[0], "/") {
		return fmt.Errorf("gate %q: argv[0] %q must be a path with a / in it, never looked up on PATH", name, argv[0])
	}
	return nil
}

// toLimit converts a limit in whole seconds to a duration, refusing one below 1 second or too large for a duration.
func toLimit(name string, seconds int64) (time.Duration, error) {
	if seconds < 1 || seconds > maxLimitSeconds {
		return 0, fmt.Errorf("gate %q: limit %d is outside 1 to %d seconds", name, seconds, maxLimitSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

// toNeeds checks one gate's needs and returns them sorted by pool. A gate with no needs key takes one member of
// DefaultPool.
func toNeeds(md toml.MetaData, name string, raw map[string]int64) ([]Need, error) {
	if !md.IsDefined(sectionGates, name, keyNeeds) {
		return []Need{{Pool: DefaultPool, Count: 1}}, nil
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("gate %q: needs is empty", name)
	}
	var out []Need
	for _, pool := range slices.Sorted(maps.Keys(raw)) {
		if !namePattern.MatchString(pool) {
			return nil, fmt.Errorf("gate %q: pool %q in needs must match [a-z][a-z0-9_]*", name, pool)
		}
		count := raw[pool]
		if count < 1 || count > math.MaxInt32 {
			return nil, fmt.Errorf("gate %q: needs %s count %d is outside 1 to %d", name, pool, count, math.MaxInt32)
		}
		out = append(out, Need{Pool: pool, Count: int(count)})
	}
	return out, nil
}

// byteSizePattern is a byte size: a whole number and a binary K, M, G or T suffix, such as 3G.
var byteSizePattern = regexp.MustCompile(`^([0-9]+)([KMGT])$`)

// The shifts that turn a count of each binary byte size suffix into bytes: each unit is 1024 times the one below it.
const (
	shiftK = 10
	shiftM = 20
	shiftG = 30
	shiftT = 40
)

// byteSuffixShift returns the shift that turns a count of a byte size suffix into bytes. T is the only suffix left
// after K, M and G, since byteSizePattern admits no other.
func byteSuffixShift(suffix string) uint {
	switch suffix {
	case "K":
		return shiftK
	case "M":
		return shiftM
	case "G":
		return shiftG
	default:
		return shiftT
	}
}

// parseByteSize returns the bytes a byte size such as 3G names. It refuses text that is not a whole number with a K, M,
// G or T suffix, a count of zero, and one too large for an int64; key names the field in the refusal.
func parseByteSize(name, key, text string) (int64, error) {
	match := byteSizePattern.FindStringSubmatch(text)
	if match == nil {
		return 0, fmt.Errorf(
			"gate %q: %s %q is not a byte size with a binary K, M, G or T suffix, such as 3G", name, key, text,
		)
	}
	count, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("gate %q: %s %q is too large", name, key, text)
	}
	if count < 1 {
		return 0, fmt.Errorf("gate %q: %s %q must name a size above zero", name, key, text)
	}
	shift := byteSuffixShift(match[2])
	if count > math.MaxInt64>>shift {
		return 0, fmt.Errorf("gate %q: %s %q is too large", name, key, text)
	}
	return count << shift, nil
}

// toStarting checks the starting keys of a gate's table and returns the requirement they declare. A key the table names
// must hold an amount: a number above zero, or a byte size. A key it does not name declares nothing.
func toStarting(md toml.MetaData, name string, raw gateFile) (Requirement, error) {
	empty := map[string]bool{
		keyCores: raw.Cores == 0, keyGPU: raw.GPU == 0, keyMemory: raw.Memory == "", keyVRAM: raw.VRAM == "",
	}
	for _, key := range startingKeys() {
		if empty[key] && md.IsDefined(sectionGates, name, key) {
			return Requirement{}, fmt.Errorf("gate %q: %s is empty, it must name an amount", name, key)
		}
	}
	return startingOf(name, raw.Cores, raw.Memory, raw.GPU, raw.VRAM)
}

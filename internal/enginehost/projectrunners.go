package enginehost

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ProjectRunner is one runner a project names: the name a capture asks for it by, the argv it runs, a note on what it is
// for, the state argv it names, if any, whose first line of stdout says the runner's state, and the machines and the
// machine_env variable it names, if any. A runner's machines name the classes of classes.toml it carries runs to, and
// machine_env is the variable it reads the machine's address from.
type ProjectRunner struct {
	Name       string
	Argv       []string
	Note       string
	State      []string
	Machines   []string
	MachineEnv string
}

// projectRunnersKey is the key under the release table that holds the project's runners, an array of tables. The
// release table is where orreryd accepts a key of the project file, so the runners sit there.
const projectRunnersKey = "runners"

// localRunnerName is the runner name no runner may take, since it names the machine a capture runs on.
const localRunnerName = "local"

// runnerNamePattern is the form a runner's name takes.
var runnerNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// runnerKeys lists the keys a runner table holds. Any other key is refused.
func runnerKeys() []string {
	return []string{"name", "argv", "note", "state", "machines", "machine_env"}
}

// ParseProjectRunners returns the runners that a project's runners file in data names, in the order the file lists
// them. A file with no release table, or a release table with no runners, names none. Each runner is a table under
// release.runners with three keys: name, which matches [a-z][a-z0-9_]* and is neither "local" nor a name another
// runner has; argv, a non-empty array of non-blank strings; and note, non-blank text. A runner may also name state,
// an argv of the same form as argv, whose first line of stdout gives the runner's state; machines, a non-empty array
// of non-blank strings naming classes; and machine_env, non-blank text naming a variable. No class may be named by two
// runners. A file that is not TOML comes back wrapped. Any other key, and any value that is not of the form above, is
// refused with an *epicFieldError naming the field.
func ParseProjectRunners(data []byte) ([]ProjectRunner, error) {
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, fmt.Errorf("parse project runners: %w", err)
	}
	raw, found := doc[projectReleaseKey]
	if !found {
		return nil, nil
	}
	release, isTable := raw.(map[string]any)
	if !isTable {
		return nil, &epicFieldError{field: projectReleaseKey, reason: reasonNotTable}
	}
	value, found := release[projectRunnersKey]
	if !found {
		return nil, nil
	}
	tables, err := runnerTables(value)
	if err != nil {
		return nil, err
	}
	var runners []ProjectRunner
	seen := make(map[string]bool, len(tables))
	for i, table := range tables {
		runner, runnerErr := parseProjectRunner(i, table)
		if runnerErr != nil {
			return nil, runnerErr
		}
		if seen[runner.Name] {
			return nil, &epicFieldError{field: runnerPath(i) + ".name", reason: epicReasonDuplicate}
		}
		seen[runner.Name] = true
		for _, class := range runner.Machines {
			if _, taken := runnerNamingClass(runners, class); taken {
				return nil, &epicFieldError{
					field:  runnerPath(i) + ".machines",
					reason: fmt.Sprintf("duplicate class %q", class),
				}
			}
		}
		runners = append(runners, runner)
	}
	return runners, nil
}

// runnerNamingClass returns the runner among runners whose machines name class, and whether one does.
func runnerNamingClass(runners []ProjectRunner, class string) (ProjectRunner, bool) {
	for _, runner := range runners {
		if slices.Contains(runner.Machines, class) {
			return runner, true
		}
	}
	return ProjectRunner{}, false
}

// ReadProjectRunners returns the runners that the project of repo names at commit, read from the commit through host and
// never the working tree. A commit with no project file, or a project file with no runners, names none. It returns an
// error when the commit does not resolve or the file's runners do not parse.
func ReadProjectRunners(ctx context.Context, host hostexec.Host, repo, commit string) ([]ProjectRunner, error) {
	base, err := stepGitResolve(ctx, host, repo, commit)
	if err != nil {
		return nil, fmt.Errorf("resolve commit: %w", err)
	}
	data, found, err := baseReader(ctx, host, repo, base)(projectFileRel)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return ParseProjectRunners(data)
}

// runnerPath returns the path of the runner table at index i, for the field a refusal names.
func runnerPath(i int) string {
	return fmt.Sprintf("%s.%s[%d]", projectReleaseKey, projectRunnersKey, i)
}

// runnerTables returns the runner tables of the runners key. The key must be an array of tables; an empty array counts
// as none.
func runnerTables(value any) ([]map[string]any, error) {
	if list, isList := value.([]any); isList && len(list) == 0 {
		return []map[string]any{}, nil
	}
	tables, isTables := value.([]map[string]any)
	if !isTables {
		return nil, &epicFieldError{
			field:  projectReleaseKey + "." + projectRunnersKey,
			reason: "not an array of tables",
		}
	}
	return tables, nil
}

// parseProjectRunner reads the table of the runner at index i. The keys are checked in name order, so the refusal for
// a table with several wrong keys is the same every time.
func parseProjectRunner(i int, table map[string]any) (ProjectRunner, error) {
	path := runnerPath(i)
	for _, key := range slices.Sorted(maps.Keys(table)) {
		if !slices.Contains(runnerKeys(), key) {
			return ProjectRunner{}, &epicFieldError{field: path + "." + key, reason: reasonUnknownKey}
		}
	}
	name, err := runnerText(path, table, "name")
	if err != nil {
		return ProjectRunner{}, err
	}
	if name == localRunnerName {
		return ProjectRunner{}, &epicFieldError{field: path + ".name", reason: `"local" is reserved`}
	}
	if !runnerNamePattern.MatchString(name) {
		return ProjectRunner{}, &epicFieldError{field: path + ".name", reason: "must match [a-z][a-z0-9_]*"}
	}
	argv, err := runnerArgv(path, table)
	if err != nil {
		return ProjectRunner{}, err
	}
	note, err := runnerText(path, table, "note")
	if err != nil {
		return ProjectRunner{}, err
	}
	state, err := runnerState(path, table)
	if err != nil {
		return ProjectRunner{}, err
	}
	machines, err := runnerMachines(path, table)
	if err != nil {
		return ProjectRunner{}, err
	}
	machineEnv, err := runnerMachineEnv(path, table)
	if err != nil {
		return ProjectRunner{}, err
	}
	return ProjectRunner{
		Name: name, Argv: argv, Note: note, State: state, Machines: machines, MachineEnv: machineEnv,
	}, nil
}

// runnerMachines returns the machines of the runner table at path, or nil when the table names none. A machines key
// that is present must be a non-empty array of non-blank strings, and is refused naming the key otherwise.
func runnerMachines(path string, table map[string]any) ([]string, error) {
	raw, has := table["machines"]
	if !has {
		return nil, nil
	}
	return nonBlankStrings(path+".machines", raw)
}

// runnerMachineEnv returns the machine_env of the runner table at path, or "" when the table names none. A machine_env
// key that is present must be text that is not blank after trimming, and is refused naming the key otherwise.
func runnerMachineEnv(path string, table map[string]any) (string, error) {
	if _, has := table["machine_env"]; !has {
		return "", nil
	}
	return runnerText(path, table, "machine_env")
}

// runnerText returns the text at key of the runner table at path. The key must be present, must be a string, and must
// not be blank after trimming; a missing key counts as blank.
func runnerText(path string, table map[string]any, key string) (string, error) {
	field := path + "." + key
	raw, has := table[key]
	if !has {
		return "", &epicFieldError{field: field, reason: epicReasonMissing}
	}
	text, isString := raw.(string)
	if !isString {
		return "", &epicFieldError{field: field, reason: reasonNotString}
	}
	if isBlank(text) {
		return "", &epicFieldError{field: field, reason: epicReasonEmpty}
	}
	return text, nil
}

// runnerArgv returns the argv of the runner table at path. The key must be present and must be an array of strings
// that holds at least one, and each string must not be blank after trimming.
func runnerArgv(path string, table map[string]any) ([]string, error) {
	field := path + ".argv"
	raw, has := table["argv"]
	if !has {
		return nil, &epicFieldError{field: field, reason: epicReasonMissing}
	}
	return runnerList(field, raw)
}

// runnerState returns the state argv of the runner table at path, or nil when the table names none. A state that is
// present is checked as argv is.
func runnerState(path string, table map[string]any) ([]string, error) {
	raw, has := table["state"]
	if !has {
		return nil, nil
	}
	return runnerList(path+".state", raw)
}

// nonBlankStrings returns raw, the value of the key at field, as a non-empty array of strings none of which is blank
// after trimming. Every refusal names field itself, not the element that fails.
func nonBlankStrings(field string, raw any) ([]string, error) {
	items, isList := raw.([]any)
	if !isList {
		return nil, &epicFieldError{field: field, reason: reasonNotStrings}
	}
	if len(items) == 0 {
		return nil, &epicFieldError{field: field, reason: epicReasonEmpty}
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, isString := item.(string)
		if !isString {
			return nil, &epicFieldError{field: field, reason: reasonNotStrings}
		}
		if isBlank(text) {
			return nil, &epicFieldError{field: field, reason: epicReasonEmpty}
		}
		list = append(list, text)
	}
	return list, nil
}

// runnerList returns the strings of raw, the value of the key at field. It must be an array of strings that holds at
// least one, and each string must not be blank after trimming.
func runnerList(field string, raw any) ([]string, error) {
	list, isList := raw.([]any)
	if !isList {
		return nil, &epicFieldError{field: field, reason: reasonNotStrings}
	}
	if len(list) == 0 {
		return nil, &epicFieldError{field: field, reason: epicReasonEmpty}
	}
	argv := make([]string, 0, len(list))
	for j, item := range list {
		text, isString := item.(string)
		if !isString {
			return nil, &epicFieldError{field: fmt.Sprintf("%s[%d]", field, j), reason: reasonNotString}
		}
		if isBlank(text) {
			return nil, &epicFieldError{field: fmt.Sprintf("%s[%d]", field, j), reason: epicReasonEmpty}
		}
		argv = append(argv, text)
	}
	return argv, nil
}

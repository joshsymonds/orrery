package enginehost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// projectReleaseKey is the top-level key of a project file's release table.
const projectReleaseKey = "release"

// projectFileRel is the path of the project file in a repository, relative to its root.
const projectFileRel = ".orrery/project.toml"

// reasonNotString, reasonNotStrings, reasonNotInteger, reasonNotTable and reasonUnknownKey are the reasons a project file
// refuses a value that is not a string where one is due, one that is not an array of strings where one is due, one
// that is not an integer where one is due, a key that is not a table where one is due, and a key the format does not
// define.
const (
	reasonNotString  = "not a string"
	reasonNotStrings = "not an array of strings"
	reasonNotInteger = "not an integer"
	reasonNotTable   = "not a table"
	reasonUnknownKey = "unknown key"
)

// parseProjectRelease reads the [release] table of a project file: an optional then, and the steps of the release in
// file order. found reports whether the file has a release key; it is false, with a nil error, when it does not. It is
// parseProjectReleaseEnv without the env the commands key declares.
func parseProjectRelease(data []byte) (steps []*v1.EpicReleaseStep, then string, found bool, err error) {
	steps, then, _, found, err = parseProjectReleaseEnv(data)
	return steps, then, found, err
}

// parseProjectReleaseEnv reads the [release] table of a project file as parseProjectRelease does, and also returns
// env, the argv the commands key declares, or nil when it declares none. The other top-level keys belong to their own
// readers and are ignored, and so is the runners key under release, which ParseProjectRunners reads. A file that is
// not TOML comes back wrapped. A release table that is malformed is refused with an *epicFieldError naming the field.
func parseProjectReleaseEnv(
	data []byte,
) (steps []*v1.EpicReleaseStep, then string, env []string, found bool, err error) {
	var doc map[string]any
	if _, decodeErr := toml.Decode(string(data), &doc); decodeErr != nil {
		return nil, "", nil, false, fmt.Errorf("parse project release: %w", decodeErr)
	}
	raw, found := doc[projectReleaseKey]
	if !found {
		return nil, "", nil, false, nil
	}
	table, isTable := raw.(map[string]any)
	if !isTable {
		return nil, "", nil, true, &epicFieldError{field: projectReleaseKey, reason: reasonNotTable}
	}
	// The keys are checked in name order, so the refusal for a file with several wrong keys is the same every time.
	var tables []map[string]any
	for _, key := range slices.Sorted(maps.Keys(table)) {
		switch key {
		case projectRunnersKey:
			// The runners belong to ParseProjectRunners, so the steps and the then parse the same without them.
		case "commands":
			env, err = releaseCommands(table[key])
			if err != nil {
				return nil, "", nil, true, err
			}
		case "steps":
			tables, err = releaseStepTables(table[key])
			if err != nil {
				return nil, "", nil, true, err
			}
		case "then":
			text, isString := table[key].(string)
			if !isString {
				return nil, "", nil, true, &epicFieldError{field: projectReleaseKey + ".then", reason: reasonNotString}
			}
			then = text
		default:
			return nil, "", nil, true, &epicFieldError{field: projectReleaseKey + "." + key, reason: reasonUnknownKey}
		}
	}
	if _, has := table["steps"]; !has {
		return nil, "", nil, true, &epicFieldError{field: projectReleaseKey + ".steps", reason: epicReasonMissing}
	}
	for i, stepTable := range tables {
		step, stepErr := parseReleaseStep(i, stepTable)
		if stepErr != nil {
			return nil, "", nil, true, stepErr
		}
		steps = append(steps, step)
	}
	return steps, then, env, true, nil
}

// releaseCommands returns the env that value, the value of the release's commands key, declares. value must be a table,
// and its only key is env, an argv of non-blank strings that may be left out: env is returned as written, and nil is
// returned when it is left out. Any other key is refused as release.commands.<key>, and the keys are checked in name
// order before env is read.
func releaseCommands(value any) ([]string, error) {
	table, isTable := value.(map[string]any)
	if !isTable {
		return nil, &epicFieldError{field: projectReleaseKey + ".commands", reason: reasonNotTable}
	}
	for _, key := range slices.Sorted(maps.Keys(table)) {
		if key != "env" {
			return nil, &epicFieldError{field: projectReleaseKey + ".commands." + key, reason: reasonUnknownKey}
		}
	}
	if env, has := table["env"]; has {
		return nonBlankStrings(projectReleaseKey+".commands.env", env)
	}
	return nil, nil
}

// releaseStepTables returns the step tables of the release's steps key. The key must be an array of tables, and it
// must hold at least one table; an empty array counts as none.
func releaseStepTables(value any) ([]map[string]any, error) {
	if list, isList := value.([]any); isList && len(list) == 0 {
		return nil, &epicFieldError{field: projectReleaseKey + ".steps", reason: epicReasonNone}
	}
	tables, isTables := value.([]map[string]any)
	if !isTables {
		return nil, &epicFieldError{field: projectReleaseKey + ".steps", reason: "not an array of tables"}
	}
	return tables, nil
}

// parseReleaseStep reads the table of the step at index i. It holds step, target and undo, each a string, and
// optionally the step's kind and the parameters of that kind: branch, prefix and on, each a string, run and check, each
// an array of strings, and limit, an integer (see releasestep.Params). The step
// and the undo must not be blank after trimming, and a missing one counts as blank. A table that holds any key the step
// does not define is refused before any value is read, with every such key named in name order, as
// release.steps[0].when, and release.steps[0].alpha, release.steps[0].zeta when there are two. The other keys are read
// in name order. The kind and its parameters must fit together as releasestep.Problem says, and a parameter is named by
// its key, as release.steps[0].branch.
func parseReleaseStep(i int, table map[string]any) (*v1.EpicReleaseStep, error) {
	step := &v1.EpicReleaseStep{Params: &v1.EpicReleaseParams{}}
	path := fmt.Sprintf("%s.steps[%d]", projectReleaseKey, i)
	texts := map[string]*string{
		"step": &step.Step, "target": &step.Target, "undo": &step.Undo, "kind": &step.Kind,
		releasestep.ParamBranch: &step.Params.Branch, releasestep.ParamPrefix: &step.Params.Prefix,
		releasestep.ParamOn: &step.Params.On,
	}
	lists := map[string]*[]string{
		releasestep.ParamRun: &step.Params.Run, releasestep.ParamCheck: &step.Params.Check,
	}
	if unknown := unknownStepKeys(path, table, texts, lists); len(unknown) > 0 {
		return nil, &epicFieldError{field: strings.Join(unknown, ", "), reason: reasonUnknownKey}
	}
	for _, key := range slices.Sorted(maps.Keys(table)) {
		field := path + "." + key
		if dst, isText := texts[key]; isText {
			text, isString := table[key].(string)
			if !isString {
				return nil, &epicFieldError{field: field, reason: reasonNotString}
			}
			*dst = text
			continue
		}
		if key == releasestep.ParamLimit {
			limit, err := stepLimit(field, table[key])
			if err != nil {
				return nil, err
			}
			step.Params.Limit = limit
			continue
		}
		list, err := stringList(field, table[key])
		if err != nil {
			return nil, err
		}
		*lists[key] = list
	}
	if isBlank(step.Step) {
		return nil, &epicFieldError{field: path + ".step", reason: epicReasonEmpty}
	}
	if isBlank(step.Undo) {
		return nil, &epicFieldError{field: path + ".undo", reason: epicReasonEmpty}
	}
	if field, reason := releasestep.Problem(step.GetKind(), storeReleaseStep(step).Params); field != "" {
		return nil, &epicFieldError{field: path + "." + field, reason: reason}
	}
	if proto.Equal(step.Params, &v1.EpicReleaseParams{}) {
		step.Params = nil
	}
	return step, nil
}

// unknownStepKeys returns each key of a step's table that the step does not define, as path.key, in name order. A key the
// step defines is one of texts or lists, or limit.
func unknownStepKeys(
	path string, table map[string]any, texts map[string]*string, lists map[string]*[]string,
) []string {
	var unknown []string
	for _, key := range slices.Sorted(maps.Keys(table)) {
		_, isText := texts[key]
		_, isList := lists[key]
		if !isText && !isList && key != releasestep.ParamLimit {
			unknown = append(unknown, path+"."+key)
		}
	}
	return unknown
}

// stepLimit returns value, the value of field, as a command step's limit in seconds. It must be a TOML integer, and is
// refused naming the field otherwise.
func stepLimit(field string, value any) (int64, error) {
	limit, isInteger := value.(int64)
	if !isInteger {
		return 0, &epicFieldError{field: field, reason: reasonNotInteger}
	}
	return limit, nil
}

// stringList returns value, the value of field, as a list of strings. It must be an array whose every element is a
// string, and is refused naming the field otherwise.
func stringList(field string, value any) ([]string, error) {
	items, isList := value.([]any)
	if !isList {
		return nil, &epicFieldError{field: field, reason: reasonNotStrings}
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, isString := item.(string)
		if !isString {
			return nil, &epicFieldError{field: field, reason: reasonNotStrings}
		}
		list = append(list, text)
	}
	return list, nil
}

// ErrReleaseStepsUnread marks a read of the project file's release steps that failed on the host, before the file could
// be parsed: the commit did not resolve, or the file could not be read. A file that refuses its steps does not match it.
var ErrReleaseStepsUnread = errors.New("the project file's release steps could not be read")

// ProjectReleaseSteps reads .orrery/project.toml at commit, never the working tree, and returns its release steps in
// file order with Source project, and its then. commit is resolved to a commit, and the file is read as
// applyProjectRelease reads the base. found is false, with a nil error, for a commit with no project file or a file with
// no release table. A commit that does not resolve, or a file that cannot be read, is an error that matches
// ErrReleaseStepsUnread. A file that is not TOML, or whose release is malformed, is refused with its parse error, and
// one that names a removed kind with that kind's refusal.
func ProjectReleaseSteps(
	ctx context.Context, host hostexec.Host, repository, commit string,
) ([]store.EpicReleaseStep, string, bool, error) {
	resolved, err := stepGitResolve(ctx, host, repository, commit)
	if err != nil {
		return nil, "", false, fmt.Errorf("resolve commit: %w: %w", ErrReleaseStepsUnread, err)
	}
	data, found, err := baseReader(ctx, host, repository, resolved)(projectFileRel)
	if err != nil {
		return nil, "", false, fmt.Errorf("read the project file: %w: %w", ErrReleaseStepsUnread, err)
	}
	if !found {
		return nil, "", false, nil
	}
	parsed, then, hasRelease, err := parseProjectRelease(data)
	if err != nil || !hasRelease {
		return nil, "", false, err
	}
	stepsErr := checkEpicReleaseSteps(parsed)
	if stepsErr != nil {
		return nil, "", false, stepsErr
	}
	steps := epicMap(parsed, func(step *v1.EpicReleaseStep) store.EpicReleaseStep {
		stored := storeReleaseStep(step)
		stored.Source = store.ReleaseSourceProject
		return stored
	})
	return steps, then, true, nil
}

// applyProjectRelease gives a contract that names no release step the project's release at the contract's base. It
// reads the project file at the commit the base names, never the working tree. A base that holds no project file, or a
// file with no release table, leaves the contract unchanged. Otherwise the release is parsed, and a malformed one is
// returned as its parse error, even when the contract names its own steps. A contract that names one or more steps
// keeps its steps and its then as written. A contract that names none takes the file's steps in file order and the
// file's then, so its steps and its then come from one source. The base is read through host. It reports whether it
// took the file's steps: false when the contract was left unchanged, whether or not it names steps of its own.
func applyProjectRelease(ctx context.Context, host hostexec.Host, contract *v1.EpicContract) (bool, error) {
	base, err := stepGitResolve(ctx, host, contract.GetRepository(), contract.GetBase())
	if err != nil {
		return false, fmt.Errorf("resolve base: %w", err)
	}
	data, found, err := baseReader(ctx, host, contract.GetRepository(), base)(projectFileRel)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	steps, then, hasRelease, err := parseProjectRelease(data)
	if err != nil {
		return false, err
	}
	if !hasRelease || len(contract.GetReleaseSteps()) > 0 {
		return false, nil
	}
	stepsErr := checkEpicReleaseSteps(steps)
	if stepsErr != nil {
		return false, stepsErr
	}
	contract.ReleaseSteps = steps
	contract.ReleaseThen = then
	return true, nil
}

// markProjectReleaseSteps sets the source of row's release steps to the project file when applied is true, because
// applyProjectRelease took them from that file. Otherwise the steps keep the contract source epicRowOf gave them.
func markProjectReleaseSteps(row *store.ChangeRow, applied bool) {
	if !applied {
		return
	}
	for i := range row.ReleaseSteps {
		row.ReleaseSteps[i].Source = store.ReleaseSourceProject
	}
}

// ReadProjectReleaseStep returns the parameters of the release step of kind in the project file at commit of repo,
// read through host, never the working tree. The step at the 1-based position is taken when it names kind; otherwise
// the only step in the file that names kind is. found is false, with a nil error, when commit holds no project file,
// the file has no release table, no step names kind, or more than one step names kind and the one at position does
// not. A file that does not parse is returned as its parse error.
func ReadProjectReleaseStep(
	ctx context.Context, host hostexec.Host, repo, commit string, position int64, kind string,
) (releasestep.Params, bool, error) {
	resolved, err := stepGitResolve(ctx, host, repo, commit)
	if err != nil {
		return releasestep.Params{}, false, fmt.Errorf("resolve commit: %w", err)
	}
	data, found, err := baseReader(ctx, host, repo, resolved)(projectFileRel)
	if err != nil {
		return releasestep.Params{}, false, err
	}
	if !found {
		return releasestep.Params{}, false, nil
	}
	steps, _, hasRelease, err := parseProjectRelease(data)
	if err != nil {
		return releasestep.Params{}, false, err
	}
	if !hasRelease {
		return releasestep.Params{}, false, nil
	}
	if position >= 1 && position <= int64(len(steps)) && steps[position-1].GetKind() == kind {
		return storeReleaseStep(steps[position-1]).Params, true, nil
	}
	var named []*v1.EpicReleaseStep
	for _, step := range steps {
		if step.GetKind() == kind {
			named = append(named, step)
		}
	}
	if len(named) != 1 {
		return releasestep.Params{}, false, nil
	}
	return storeReleaseStep(named[0]).Params, true, nil
}

// ProjectReleaseStepsOnController is ProjectReleaseSteps for a release step that runs on the controller. The candidate
// reaches the controller's checkout through origin once a release has pushed it, so when repository on host lacks
// commit, origin is fetched into it first (fetchMissingRevision), as a check on the controller fetches its revision. A
// fetch that fails is an unread, as a commit that does not resolve is.
func ProjectReleaseStepsOnController(
	ctx context.Context, host hostexec.Host, repository, commit string,
) ([]store.EpicReleaseStep, string, bool, error) {
	if err := fetchMissingRevision(ctx, host, repository, commit); err != nil {
		return nil, "", false, fmt.Errorf("fetch the candidate: %w: %w", ErrReleaseStepsUnread, err)
	}
	return ProjectReleaseSteps(ctx, host, repository, commit)
}

// ReadProjectReleaseStepOnController is ReadProjectReleaseStep for a release step that runs on the controller: commit
// is fetched into repo on host first when the checkout lacks it (see ProjectReleaseStepsOnController).
func ReadProjectReleaseStepOnController(
	ctx context.Context, host hostexec.Host, repo, commit string, position int64, kind string,
) (releasestep.Params, bool, error) {
	if err := fetchMissingRevision(ctx, host, repo, commit); err != nil {
		return releasestep.Params{}, false, fmt.Errorf("fetch the candidate: %w", err)
	}
	return ReadProjectReleaseStep(ctx, host, repo, commit, position, kind)
}

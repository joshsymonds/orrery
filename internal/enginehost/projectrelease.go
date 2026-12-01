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
// file order. The other top-level keys belong to their own readers and are ignored, and so is the runners key under
// release, which ParseProjectRunners reads. found reports whether the file has a release key; it is false, with a nil
// error, when it does not. A file that is not TOML comes back wrapped. A release table that is malformed is refused
// with an *epicFieldError naming the field.
func parseProjectRelease(data []byte) (steps []*v1.EpicReleaseStep, then string, found bool, err error) {
	var doc map[string]any
	if _, decodeErr := toml.Decode(string(data), &doc); decodeErr != nil {
		return nil, "", false, fmt.Errorf("parse project release: %w", decodeErr)
	}
	raw, found := doc[projectReleaseKey]
	if !found {
		return nil, "", false, nil
	}
	table, isTable := raw.(map[string]any)
	if !isTable {
		return nil, "", true, &epicFieldError{field: projectReleaseKey, reason: reasonNotTable}
	}
	// The keys are checked in name order, so the refusal for a file with several wrong keys is the same every time.
	var tables []map[string]any
	for _, key := range slices.Sorted(maps.Keys(table)) {
		switch key {
		case projectRunnersKey:
			// The runners belong to ParseProjectRunners, so the steps and the then parse the same without them.
		case "steps":
			tables, err = releaseStepTables(table[key])
			if err != nil {
				return nil, "", true, err
			}
		case "then":
			text, isString := table[key].(string)
			if !isString {
				return nil, "", true, &epicFieldError{field: projectReleaseKey + ".then", reason: reasonNotString}
			}
			then = text
		default:
			return nil, "", true, &epicFieldError{field: projectReleaseKey + "." + key, reason: reasonUnknownKey}
		}
	}
	if _, has := table["steps"]; !has {
		return nil, "", true, &epicFieldError{field: projectReleaseKey + ".steps", reason: epicReasonMissing}
	}
	for i, stepTable := range tables {
		step, stepErr := parseReleaseStep(i, stepTable)
		if stepErr != nil {
			return nil, "", true, stepErr
		}
		steps = append(steps, step)
	}
	return steps, then, true, nil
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
// optionally the step's kind and the parameters of that kind: branch, prefix, flake, input, url, package and on, each a
// string, run, units, nix and check, each an array of strings, and limit, an integer (see releasestep.Params). The step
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
		releasestep.ParamFlake: &step.Params.Flake, releasestep.ParamInput: &step.Params.Input,
		releasestep.ParamURL: &step.Params.Url, releasestep.ParamPackage: &step.Params.Package,
		releasestep.ParamOn: &step.Params.On,
	}
	lists := map[string]*[]string{
		releasestep.ParamRun: &step.Params.Run, releasestep.ParamUnits: &step.Params.Units,
		releasestep.ParamNix: &step.Params.Nix, releasestep.ParamCheck: &step.Params.Check,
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

// errProjectReleaseStepsNotImplemented is what ProjectReleaseSteps returns until it is built.
var errProjectReleaseStepsNotImplemented = errors.New(
	"enginehost: reading project release steps is not implemented yet")

// ProjectReleaseSteps reads .orrery/project.toml at commit, never the working tree, and returns its release steps with
// Source project, and its then. found reports whether the file has a release table.
func ProjectReleaseSteps(
	_ context.Context, _ hostexec.Host, _, _ string,
) (steps []store.EpicReleaseStep, then string, found bool, err error) {
	return nil, "", false, errProjectReleaseStepsNotImplemented
}

// applyProjectRelease gives a contract that names no release step the project's release at the contract's base. It
// reads the project file at the commit the base names, never the working tree. A base that holds no project file, or a
// file with no release table, leaves the contract unchanged. Otherwise the release is parsed, and a malformed one is
// returned as its parse error, even when the contract names its own steps. A contract that names one or more steps
// keeps its steps and its then as written. A contract that names none takes the file's steps in file order and the
// file's then, so its steps and its then come from one source. The base is read through host.
func applyProjectRelease(ctx context.Context, host hostexec.Host, contract *v1.EpicContract) error {
	base, err := stepGitResolve(ctx, host, contract.GetRepository(), contract.GetBase())
	if err != nil {
		return fmt.Errorf("resolve base: %w", err)
	}
	data, found, err := baseReader(ctx, host, contract.GetRepository(), base)(projectFileRel)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	steps, then, hasRelease, err := parseProjectRelease(data)
	if err != nil {
		return err
	}
	if !hasRelease || len(contract.GetReleaseSteps()) > 0 {
		return nil
	}
	stepsErr := checkEpicReleaseSteps(steps)
	if stepsErr != nil {
		return stepsErr
	}
	contract.ReleaseSteps = steps
	contract.ReleaseThen = then
	return nil
}

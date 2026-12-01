// Package releasestep is the built-in mechanics of a release step. A release step that names a kind is not handed to an
// agent: orreryd runs `orrery release-step <kind>` under a holder, and that command carries out the step's fixed
// mechanics and then checks the step's postcondition in code. It exits 0 only when the postcondition holds, with the
// facts that show it on its stdout. A postcondition that already holds when the command starts is not carried out
// again, so a release whose target has moved past its candidate never moves the target back.
//
// The kinds are push-main, which fast-forwards origin's branch to the candidate; tag, which pushes a signed annotated
// version tag at it; and command, which runs the check and run argvs its parameters name. A project's deploy commands,
// such as the ones that pin a flake or switch a machine, are its own, and a command step runs them.
//
// The kind command carries out no fixed mechanics of its own: it runs the check argv its parameters name, and when that
// does not hold, the run argv, and checks again. Its postcondition is whatever the check reads.
package releasestep

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// The kinds of a release step, as a project file or a contract names them.
const (
	// KindPushMain fast-forwards origin's branch to the candidate and pushes it. Its postcondition is that origin's
	// branch contains the candidate: the candidate is the branch's commit or an ancestor of it, so a branch that has
	// since moved past the candidate still meets it.
	KindPushMain = "push-main"
	// KindTag pushes a signed annotated tag at the candidate, named the next patch version above the newest version tag
	// on origin. Its postcondition is that a version tag on origin peels to a commit that contains the candidate: the
	// tag it pushed, which peels to the candidate itself, or a newer one a later release pushed.
	KindTag = "tag"
	// KindCommand is a step whose work is the command its parameters name, rather than one of the built-in mechanics: its
	// Check is the argv whose exit 0 means the step's postcondition holds, and its Run is the argv that brings it about
	// when the check does not hold.
	KindCommand = "command"
)

// removedKind reports whether kind is one the engine no longer carries out. A project runs the work such a kind did as
// command steps.
func removedKind(kind string) bool {
	return slices.Contains([]string{"pin-flake", "update", "hosts"}, kind)
}

// OnController reports whether a step of kind with params does the controller's work, and so runs on the controller's
// own host rather than on the host its epic lives on. A command step does the controller's work when its On is
// OnControllerValue. The other kinds push the candidate, which until it is pushed lies only in the epic's host's
// repository.
func OnController(kind string, params Params) bool {
	return kind == KindCommand && params.On == OnControllerValue
}

// Kinds returns every kind, in the order a release runs them.
func Kinds() []string {
	return []string{KindPushMain, KindTag, KindCommand}
}

// Remote is the remote every kind reads and pushes.
const Remote = "origin"

// CandidateSlot is the placeholder a command step's check holds where the candidate commit goes.
const CandidateSlot = "{candidate}"

// OnControllerValue is the On of a command step that runs on the controller's own host.
const OnControllerValue = "controller"

// Command is the subcommand of orrery that carries out a step of a kind: `orrery release-step <kind> <flags>`.
const Command = "release-step"

// The limits a step of each kind runs under. A push or a tag reaches origin a few times.
const (
	pushLimit = 10 * time.Minute
	tagLimit  = 10 * time.Minute
)

// DefaultCommandLimit is how long a command step runs when its Limit is 0.
const DefaultCommandLimit = 1800 * time.Second

// Params are the parameters of a release step's kind. Each kind reads only its own, and Problem refuses any other one
// a step sets.
type Params struct {
	// Branch is the branch of origin a push-main step fast-forwards.
	Branch string `json:"branch,omitempty"`
	// Prefix is what every version tag starts with, before MAJOR.MINOR.PATCH: the tags a tag step reads and names.
	Prefix string `json:"prefix,omitempty"`
	// Run is the argv of a command step that runs when its check does not hold, with CandidateSlot where the candidate
	// commit goes.
	Run []string `json:"run,omitempty"`
	// Check is the argv of a command step whose exit 0 means the step's postcondition holds, with CandidateSlot where the
	// candidate commit goes.
	Check []string `json:"check,omitempty"`
	// On is where a command step runs: OnControllerValue for the controller's own host, or empty for the epic's host.
	On string `json:"on,omitempty"`
	// Limit is how many seconds a command step may run before its holder stops it, or DefaultCommandLimit when 0.
	Limit int64 `json:"limit,omitempty"`
}

// The names of the parameters, as a project file and a contract's params name them.
const (
	ParamBranch = "branch"
	ParamPrefix = "prefix"
	ParamRun    = "run"
	ParamCheck  = "check"
	ParamOn     = "on"
	ParamLimit  = "limit"
)

// kindParams names the parameters kind needs, in the order Problem checks them, and the ones it may set without needing
// them, and reports whether kind is a kind. A kind sets every one of its needed parameters and none of the others but
// its optional ones.
func kindParams(kind string) (needed, optional []string, known bool) {
	switch kind {
	case KindPushMain:
		return []string{ParamBranch}, nil, true
	case KindTag:
		return []string{ParamPrefix}, nil, true
	case KindCommand:
		return []string{ParamCheck, ParamRun}, []string{ParamOn, ParamLimit}, true
	default:
		return nil, nil, false
	}
}

// allParams names every parameter, in the order Problem checks them.
func allParams() []string {
	return []string{ParamBranch, ParamPrefix, ParamRun, ParamCheck, ParamOn, ParamLimit}
}

// prefixPattern is the form of a tag prefix: letters, digits, dots, dashes, underscores and slashes, so a prefix never
// holds a glob character or white space.
var prefixPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// The reasons Problem refuses a step with.
const (
	reasonUnknownKind = "unknown kind %q: a release step's kind is one of %s, or empty for an agent step"
	reasonRemovedKind = `kind %q is no longer one of the engine's: kind command runs the project's own deploy commands`
	reasonMissing     = "missing: a %s step needs it"
	reasonNotKind     = "not a parameter of a %s step"
	reasonNoKind      = "a step with no kind sets no parameters"
	reasonBlank       = "holds a blank element"
	reasonPrefix      = "holds a character other than a letter, digit, dot, dash, underscore or slash"
	reasonOn          = `is neither empty nor "` + OnControllerValue + `"`
	reasonLimit       = "is negative"
)

// Problem returns the first parameter of a step of kind with params that is refused, and why, or "", "" when the step
// is well formed. An empty kind is an agent step, which sets no parameter. An unknown kind is named by the field kind,
// and so is a kind the engine no longer carries out, which the reason says the project's own command runs. A kind is
// refused a parameter it needs and does not set, and one it sets and neither needs nor may set. The values are checked
// for their form: a prefix of plain characters, a command's on and limit, and lists with no blank element.
func Problem(kind string, params Params) (field, reason string) {
	set := setParams(params)
	if kind == "" {
		if len(set) > 0 {
			return set[0], reasonNoKind
		}
		return "", ""
	}
	if removedKind(kind) {
		return "kind", fmt.Sprintf(reasonRemovedKind, kind)
	}
	needed, optional, known := kindParams(kind)
	if !known {
		return "kind", fmt.Sprintf(reasonUnknownKind, kind, strings.Join(Kinds(), ", "))
	}
	for _, name := range needed {
		if !slices.Contains(set, name) {
			return name, fmt.Sprintf(reasonMissing, kind)
		}
	}
	for _, name := range set {
		if !slices.Contains(needed, name) && !slices.Contains(optional, name) {
			return name, fmt.Sprintf(reasonNotKind, kind)
		}
	}
	return formProblem(params)
}

// setParams returns the names of the parameters params sets, in the order of allParams. A string is set when it is not
// blank, and a list when it has an element.
func setParams(params Params) []string {
	values := map[string]bool{
		ParamBranch: strings.TrimSpace(params.Branch) != "",
		ParamPrefix: strings.TrimSpace(params.Prefix) != "",
		ParamRun:    len(params.Run) > 0,
		ParamCheck:  len(params.Check) > 0,
		ParamOn:     strings.TrimSpace(params.On) != "",
		ParamLimit:  params.Limit != 0,
	}
	var set []string
	for _, name := range allParams() {
		if values[name] {
			set = append(set, name)
		}
	}
	return set
}

// formProblem returns the first parameter of params whose value has the wrong form, and why, or "", "" when every set
// parameter has its form. An unset parameter is not checked, since Problem has already refused one a kind needs.
func formProblem(params Params) (field, reason string) {
	switch {
	case params.Prefix != "" && !prefixPattern.MatchString(params.Prefix):
		return ParamPrefix, reasonPrefix
	case params.On != "" && params.On != OnControllerValue:
		return ParamOn, reasonOn
	case params.Limit < 0:
		return ParamLimit, reasonLimit
	}
	return blankProblem(params)
}

// blankProblem returns the first list of params that holds a blank element, and why, or "", "" when none does.
func blankProblem(params Params) (field, reason string) {
	switch {
	case slices.ContainsFunc(params.Run, isBlank):
		return ParamRun, reasonBlank
	case slices.ContainsFunc(params.Check, isBlank):
		return ParamCheck, reasonBlank
	}
	return "", ""
}

// isBlank reports whether text is empty after trimming.
func isBlank(text string) bool {
	return strings.TrimSpace(text) == ""
}

// The flags of `orrery release-step`, as Argv passes them and the command reads them.
const (
	flagCandidate = "candidate"
	flagTitle     = "title"
	flagBranch    = "branch"
	flagPrefix    = "prefix"
	flagCheck     = "check"
)

// Argv returns the argv that carries out a release step of kind with params from candidate: `orrery release-step <kind>
// -candidate <candidate>`, then the flags of the kind's parameters, and for a command step its check as one
// `-check=<element>` flag per element and its run argv after `--`. Its program is hostexec.Orrery, so the step runs the
// orrery binary of the host it runs on, which that host resolves, and never a path only the controller has. title names
// the change, which a tag step's message carries. A kind Problem refuses has no argv; the caller checks the step first.
func Argv(kind string, params Params, candidate, title string) []string {
	argv := []string{hostexec.Orrery, Command, kind, "-" + flagCandidate, candidate}
	switch kind {
	case KindPushMain:
		argv = append(argv, "-"+flagBranch, params.Branch)
	case KindTag:
		argv = append(argv, "-"+flagPrefix, params.Prefix, "-"+flagTitle, title)
	case KindCommand:
		for _, element := range params.Check {
			argv = append(argv, "-"+flagCheck+"="+element)
		}
		argv = appendRun(argv, params.Run)
	}
	return argv
}

// appendRun appends run after `--`, which ends the flags, so the argv a step runs reaches its command whole.
func appendRun(argv, run []string) []string {
	return append(append(argv, "--"), run...)
}

// Limit returns how long a step of kind with params may run before its holder stops it. A command step runs for its
// Limit seconds, or DefaultCommandLimit when that is 0.
func Limit(kind string, params Params) time.Duration {
	switch kind {
	case KindCommand:
		if params.Limit == 0 {
			return DefaultCommandLimit
		}
		return time.Duration(params.Limit) * time.Second
	case KindTag:
		return tagLimit
	default:
		return pushLimit
	}
}

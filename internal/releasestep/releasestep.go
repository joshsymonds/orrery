// Package releasestep is the built-in mechanics of a release step. A release step that names a kind is not handed to an
// agent: orreryd runs `orrery release-step <kind>` under a holder, and that command carries out the step's fixed
// mechanics and then checks the step's postcondition in code. It exits 0 only when the postcondition holds, with the
// facts that show it on its stdout. A postcondition that already holds when the command starts is not carried out
// again, so a release whose target has moved past its candidate never moves the target back.
//
// The kinds are push-main, which fast-forwards origin's branch to the candidate; tag, which pushes a signed annotated
// version tag at it; pin-flake, which pins a flake input on the flake repository's origin to that tag; update, which
// switches the machine to the flake and checks that its services run a build that holds the candidate; and hosts, which
// queues an update in the inbox of each host whose build differs from the candidate in a file its package is built
// from, and checks that each host runs the candidate or has it queued.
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
	// KindPinFlake pins a flake input to the newest version tag that contains the candidate, on the flake repository's
	// origin branch. Its postcondition is that origin's branch names such a tag in the input's url in flake.nix, and that
	// flake.lock locks the input at the commit that tag peels to.
	KindPinFlake = "pin-flake"
	// KindUpdate brings the flake repository's checkout up to its origin branch and runs the command that switches the
	// machine to it. Its postcondition is that every unit it names is active and runs a build whose commit contains the
	// candidate.
	KindUpdate = "update"
	// KindHosts queues, in the inbox of each host the controller's hosts.toml lists, an UpdateOrrery that installs the
	// candidate, for each host that needs it: one whose reported protocol differs from the controller's, whose build is
	// empty, unknown to the repository or not comparable with the candidate, or whose build differs from the candidate in
	// a file the step's package is built from. Its postcondition is that every host needs no update to the candidate or
	// has an UpdateOrrery for it unsettled in its inbox.
	KindHosts = "hosts"
	// KindCommand is a step whose work is the command its parameters name, rather than one of the built-in mechanics: its
	// Check is the argv whose exit 0 means the step's postcondition holds, and its Run is the argv that brings it about
	// when the check does not hold.
	KindCommand = "command"
)

// OnController reports whether a step of kind with params does the controller's work, and so runs on the controller's
// own host rather than on the host its epic lives on: an update switches the machine it runs on, which is the
// controller whose services the release names, and a hosts step reads the controller's hosts and queues their updates
// in their inboxes. A command step does the controller's work when its On is OnControllerValue. The other kinds push
// the candidate, which until it is pushed lies only in the epic's host's repository.
func OnController(kind string, params Params) bool {
	switch kind {
	case KindUpdate, KindHosts:
		return true
	case KindCommand:
		return params.On == OnControllerValue
	default:
		return false
	}
}

// Kinds returns every kind, in the order a release runs them.
func Kinds() []string {
	return []string{KindPushMain, KindTag, KindPinFlake, KindUpdate, KindHosts, KindCommand}
}

// Remote is the remote every kind reads and pushes.
const Remote = "origin"

// TagSlot is the placeholder a pin-flake url holds where the tag goes.
const TagSlot = "{tag}"

// CandidateSlot is the placeholder a command step's check holds where the candidate commit goes.
const CandidateSlot = "{candidate}"

// OnControllerValue is the On of a command step that runs on the controller's own host.
const OnControllerValue = "controller"

// Command is the subcommand of orrery that carries out a step of a kind: `orrery release-step <kind> <flags>`.
const Command = "release-step"

// The limits a step of each kind runs under. A push or a tag reaches origin a few times. A pin fetches the input and
// writes its lock. An update builds and switches the machine, which takes the longest.
const (
	pushLimit   = 10 * time.Minute
	tagLimit    = 10 * time.Minute
	pinLimit    = 30 * time.Minute
	updateLimit = 2 * time.Hour
)

// DefaultCommandLimit is how long a command step runs when its Limit is 0.
const DefaultCommandLimit = 1800 * time.Second

// Params are the parameters of a release step's kind. Each kind reads only its own, and Problem refuses any other one
// a step sets.
type Params struct {
	// Branch is the branch of origin a push-main step fast-forwards, and the branch of the flake repository's origin a
	// pin-flake step pins on and an update step builds from.
	Branch string `json:"branch,omitempty"`
	// Prefix is what every version tag starts with, before MAJOR.MINOR.PATCH: the tags a tag step reads and names, and
	// a pin-flake step pins.
	Prefix string `json:"prefix,omitempty"`
	// Flake is the flake repository a pin-flake step pins in, and an update step runs its argv in: an absolute path, or
	// one that starts with ~/ for the home directory.
	Flake string `json:"flake,omitempty"`
	// Input is the flake input a pin-flake step pins.
	Input string `json:"input,omitempty"`
	// URL is the url a pin-flake step sets the input to, with TagSlot where the tag goes.
	URL string `json:"url,omitempty"`
	// Run is the argv an update step runs in the flake repository to switch the machine to it, the install argv a hosts
	// step queues for each host, with {host} replaced by the host's name, or the argv a command step runs when its check
	// does not hold, with CandidateSlot where the candidate commit goes.
	Run []string `json:"run,omitempty"`
	// Units are the systemd user units an update step checks run a build that contains the candidate.
	Units []string `json:"units,omitempty"`
	// Package is the Go package pattern a hosts step reads the files of its build from, at the candidate: the package
	// and the main module's packages it depends on.
	Package string `json:"package,omitempty"`
	// Nix are the repository-relative files the package's nix build reads, which a hosts step counts with the package's
	// own files.
	Nix []string `json:"nix,omitempty"`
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
	ParamBranch  = "branch"
	ParamPrefix  = "prefix"
	ParamFlake   = "flake"
	ParamInput   = "input"
	ParamURL     = "url"
	ParamRun     = "run"
	ParamUnits   = "units"
	ParamPackage = "package"
	ParamNix     = "nix"
	ParamCheck   = "check"
	ParamOn      = "on"
	ParamLimit   = "limit"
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
	case KindPinFlake:
		return []string{ParamBranch, ParamPrefix, ParamFlake, ParamInput, ParamURL}, nil, true
	case KindUpdate:
		return []string{ParamBranch, ParamFlake, ParamRun, ParamUnits}, nil, true
	case KindHosts:
		return []string{ParamPackage, ParamNix, ParamRun}, nil, true
	case KindCommand:
		return []string{ParamCheck, ParamRun}, []string{ParamOn, ParamLimit}, true
	default:
		return nil, nil, false
	}
}

// allParams names every parameter, in the order Problem checks them.
func allParams() []string {
	return []string{ParamBranch, ParamPrefix, ParamFlake, ParamInput, ParamURL, ParamRun, ParamUnits, ParamPackage,
		ParamNix, ParamCheck, ParamOn, ParamLimit}
}

// prefixPattern is the form of a tag prefix: letters, digits, dots, dashes, underscores and slashes, so a prefix never
// holds a glob character or white space.
var prefixPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// inputPattern is the form of a flake input's name.
var inputPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)

// The reasons Problem refuses a step with.
const (
	reasonUnknownKind = "unknown kind %q: a release step's kind is one of %s, or empty for an agent step"
	reasonMissing     = "missing: a %s step needs it"
	reasonNotKind     = "not a parameter of a %s step"
	reasonNoKind      = "a step with no kind sets no parameters"
	reasonBlank       = "holds a blank element"
	reasonPrefix      = "holds a character other than a letter, digit, dot, dash, underscore or slash"
	reasonFlake       = "is neither an absolute path nor one that starts with ~/"
	reasonInput       = "is not a flake input name"
	reasonURL         = "holds " + TagSlot + " not exactly once"
	reasonOn          = `is neither empty nor "` + OnControllerValue + `"`
	reasonLimit       = "is negative"
)

// Problem returns the first parameter of a step of kind with params that is refused, and why, or "", "" when the step
// is well formed. An empty kind is an agent step, which sets no parameter. An unknown kind is named by the field kind.
// A kind is refused a parameter it needs and does not set, and one it sets and neither needs nor may set. The values
// are checked for their form: a prefix of plain characters, a flake path that is absolute or starts with ~/, an input
// name, a url that holds TagSlot exactly once, a command's on and limit, and lists with no blank element.
func Problem(kind string, params Params) (field, reason string) {
	set := setParams(params)
	if kind == "" {
		if len(set) > 0 {
			return set[0], reasonNoKind
		}
		return "", ""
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
		ParamBranch:  strings.TrimSpace(params.Branch) != "",
		ParamPrefix:  strings.TrimSpace(params.Prefix) != "",
		ParamFlake:   strings.TrimSpace(params.Flake) != "",
		ParamInput:   strings.TrimSpace(params.Input) != "",
		ParamURL:     strings.TrimSpace(params.URL) != "",
		ParamRun:     len(params.Run) > 0,
		ParamUnits:   len(params.Units) > 0,
		ParamPackage: strings.TrimSpace(params.Package) != "",
		ParamNix:     len(params.Nix) > 0,
		ParamCheck:   len(params.Check) > 0,
		ParamOn:      strings.TrimSpace(params.On) != "",
		ParamLimit:   params.Limit != 0,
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
	case params.Flake != "" && !strings.HasPrefix(params.Flake, "/") && !strings.HasPrefix(params.Flake, "~/"):
		return ParamFlake, reasonFlake
	case params.Input != "" && !inputPattern.MatchString(params.Input):
		return ParamInput, reasonInput
	case params.URL != "" && strings.Count(params.URL, TagSlot) != 1:
		return ParamURL, reasonURL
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
	case slices.ContainsFunc(params.Units, isBlank):
		return ParamUnits, reasonBlank
	case slices.ContainsFunc(params.Nix, isBlank):
		return ParamNix, reasonBlank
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
	flagFlake     = "flake"
	flagInput     = "input"
	flagURL       = "url"
	flagUnit      = "unit"
	flagPackage   = "package"
	flagNix       = "nix"
	flagCheck     = "check"
)

// Argv returns the argv that carries out a release step of kind with params from candidate, run by the orrery binary
// at orrery: `orrery release-step <kind> -candidate <candidate>`, then the flags of the kind's parameters, and for an
// update, hosts or command step its run argv after `--`. A command step's check is one `-check=<element>` flag per
// element. title names the change, which a tag step's message carries. A kind Problem refuses has no argv; the caller
// checks the step first.
func Argv(orrery, kind string, params Params, candidate, title string) []string {
	argv := []string{orrery, Command, kind, "-" + flagCandidate, candidate}
	switch kind {
	case KindPushMain:
		argv = append(argv, "-"+flagBranch, params.Branch)
	case KindTag:
		argv = append(argv, "-"+flagPrefix, params.Prefix, "-"+flagTitle, title)
	case KindPinFlake:
		argv = append(argv, "-"+flagBranch, params.Branch, "-"+flagPrefix, params.Prefix, "-"+flagFlake, params.Flake,
			"-"+flagInput, params.Input, "-"+flagURL, params.URL)
	case KindUpdate:
		argv = append(argv, "-"+flagBranch, params.Branch, "-"+flagFlake, params.Flake)
		argv = appendRepeated(argv, flagUnit, params.Units)
		argv = appendRun(argv, params.Run)
	case KindHosts:
		argv = append(argv, "-"+flagPackage, params.Package)
		argv = appendRepeated(argv, flagNix, params.Nix)
		argv = appendRun(argv, params.Run)
	case KindCommand:
		for _, element := range params.Check {
			argv = append(argv, "-"+flagCheck+"="+element)
		}
		argv = appendRun(argv, params.Run)
	}
	return argv
}

// appendRepeated appends each of values as a flag of its own, -name value, as the units and nix files of a step take.
func appendRepeated(argv []string, name string, values []string) []string {
	for _, value := range values {
		argv = append(argv, "-"+name, value)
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
	case KindPushMain:
		return pushLimit
	case KindTag:
		return tagLimit
	case KindPinFlake:
		return pinLimit
	case KindCommand:
		if params.Limit == 0 {
			return DefaultCommandLimit
		}
		return time.Duration(params.Limit) * time.Second
	default:
		return updateLimit
	}
}

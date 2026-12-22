package kinds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/store"
)

// Mandatory, unresolved and unnamed Done gates run regardless of the selection.
const (
	FloorAlways      = "always"
	FloorTakeMain    = "take_main"
	FloorUnresolved  = "unresolved"
	FloorUnmentioned = "unmentioned"
)

// verifyReasonMax bounds the reason a choice's line in a run's output carries. The whole reason stays on the result.
const verifyReasonMax = 200

// GateChoice records a Done gate decision and the floor that required it to run, if any.
type GateChoice struct {
	Gate   string `json:"gate"`
	Run    bool   `json:"run"`
	Reason string `json:"reason"`
	Floor  string `json:"floor,omitempty"`
}

// ReproductionChoice records the planner's decision about running a test against the original base.
type ReproductionChoice struct {
	Requirement string `json:"requirement"`
	Run         bool   `json:"run"`
	Reason      string `json:"reason"`
}

// Verification records the planner turn and its settled decisions. Unplanned explains a missing
// or unreadable selection. Deferred names the stage that proves the Requirements. Assignment marks the full
// verification of a direct assignment, which no planner turn selected (SettleAssignment).
type Verification struct {
	Step          string               `json:"step"`
	Unplanned     string               `json:"unplanned,omitempty"`
	Deferred      string               `json:"deferred,omitempty"`
	Turn          int64                `json:"turn,omitempty"`
	Assignment    bool                 `json:"assignment,omitempty"`
	Gates         []GateChoice         `json:"gates"`
	Reproductions []ReproductionChoice `json:"reproductions,omitempty"`
	Ignored       []string             `json:"ignored,omitempty"`
	// CompositionBase pins the project that supplies bound checks. Take main
	// changes the Change's base before review reads the cost samples.
	CompositionBase string `json:"compositionBase,omitempty"`
}

// RoundVerification is the verification of the merged commit of round Round of the task integrator of task Task.
type RoundVerification struct {
	Task  int64 `json:"task"`
	Round int64 `json:"round"`
	Verification
}

// governed reports whether v names what authorizes it: a planner turn, or a direct assignment that skips nothing.
func (v Verification) governed() bool {
	if !v.Assignment {
		return v.Turn > 0
	}
	return v.Turn == 0 && len(v.Reproductions) == 0 &&
		!slices.ContainsFunc(v.Gates, func(choice GateChoice) bool { return !choice.Run })
}

// Skips reports whether v records gate as skipped. A gate v does not record runs, so a Done gate added after the choice
// was made, or one a record lost, is never skipped.
func (v Verification) Skips(gate string) bool {
	i := slices.IndexFunc(v.Gates, func(choice GateChoice) bool { return choice.Gate == gate })
	return i >= 0 && !v.Gates[i].Run
}

// DoneGate is what code knows of one Done gate when a verification is settled: its name, whether its declaration marks
// it always, and why it does not resolve, "" when it resolves to a command gate. A gate that does not resolve runs, and
// its check ends not run as such a gate's always has.
type DoneGate struct {
	Name       string
	Always     bool
	Unresolved string
}

// VerifyScope lists eligible test items. Conflict rounds check gates only.
type VerifyScope struct {
	Tests           []string
	Round           bool
	TakeMain        bool
	CompositionBase string
}

// selection holds the planner's decisions and any unsupported capture requests to report.
type selection struct {
	Reproductions []ReproductionChoice
	Gates         []GateChoice
	Requirements  []string
}

// verifyEntry is one entry of a planner's selection as it decodes: a pointer marks a field the entry left out.
type verifyEntry struct {
	Gate        *string `json:"gate"`
	Run         *bool   `json:"run"`
	Requirement *string `json:"requirement"`
	Capture     *bool   `json:"capture"`
	Reason      string  `json:"reason"`
}

// verifyReturn is a planner's selection as it decodes.
type verifyReturn struct {
	Reproductions []verifyEntry  `json:"reproductions"`
	Gates         *[]verifyEntry `json:"gates"`
	Requirements  []verifyEntry  `json:"requirements"`
}

// decodeVerifyReturn requires explicit gate decisions with reasons. Reproduction choices are optional.
func decodeVerifyReturn(raw string) (selection, string) {
	var decoded verifyReturn
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return selection{}, "the return does not decode: " + err.Error()
	}
	if decoded.Gates == nil {
		return selection{}, "the return lacks gates"
	}
	var out selection
	if why := out.readGates(*decoded.Gates); why != "" {
		return selection{}, why
	}
	for i, entry := range decoded.Requirements {
		reason := strings.TrimSpace(entry.Reason)
		switch {
		case entry.Requirement == nil || strings.TrimSpace(*entry.Requirement) == "":
			return selection{}, fmt.Sprintf("requirements[%d] names no Requirement", i)
		case entry.Capture == nil:
			return selection{}, fmt.Sprintf(
				"requirements[%d] (%s) says nothing of whether it is captured", i, *entry.Requirement)
		case reason == "":
			return selection{}, fmt.Sprintf("requirements[%d] (%s) gives no reason", i, *entry.Requirement)
		}
		out.Requirements = append(out.Requirements, strings.TrimSpace(*entry.Requirement))
	}
	if why := out.readReproductions(decoded.Reproductions); why != "" {
		return selection{}, why
	}
	return out, ""
}

func (out *selection) readReproductions(entries []verifyEntry) string {
	for i, entry := range entries {
		if entry.Requirement == nil || strings.TrimSpace(*entry.Requirement) == "" ||
			entry.Run == nil || strings.TrimSpace(entry.Reason) == "" {
			return fmt.Sprintf("reproductions[%d] needs a Requirement, run and reason", i)
		}
		out.Reproductions = append(out.Reproductions, ReproductionChoice{
			Requirement: strings.TrimSpace(*entry.Requirement),
			Run:         *entry.Run,
			Reason:      strings.TrimSpace(entry.Reason),
		})
	}
	return ""
}

// SettleGates returns the choice of each gate of gates, in their order, from chosen, the planner or release integrator's choice,
// with code's floors applied: a gate declared always runs whatever chosen says (FloorAlways), a gate that does not
// resolve runs (FloorUnresolved), and a gate chosen does not name runs (FloorUnmentioned). Each keeps the reason chosen
// gave it. A gate chosen names twice runs when one of its entries runs. It also returns a line for each entry of chosen
// that names no gate of gates, which is ignored, and for each further entry of a gate already named.
func SettleGates(gates []DoneGate, chosen []GateChoice) ([]GateChoice, []string) {
	picked := make(map[string]GateChoice, len(chosen))
	var ignored []string
	for _, choice := range chosen {
		if !slices.ContainsFunc(gates, func(gate DoneGate) bool { return gate.Name == choice.Gate }) {
			ignored = append(ignored, fmt.Sprintf("gate %s, which is not a Done gate of the epic", choice.Gate))
			continue
		}
		earlier, named := picked[choice.Gate]
		if named {
			ignored = append(ignored, fmt.Sprintf("a second entry for gate %s", choice.Gate))
			if earlier.Run || !choice.Run {
				continue
			}
		}
		picked[choice.Gate] = choice
	}
	out := make([]GateChoice, 0, len(gates))
	for _, gate := range gates {
		choice, named := picked[gate.Name]
		choice.Gate = gate.Name
		switch {
		case gate.Always:
			choice.Run, choice.Floor = true, FloorAlways
		case gate.Unresolved != "":
			choice.Run, choice.Floor = true, FloorUnresolved
		case !named:
			choice.Run, choice.Floor = true, FloorUnmentioned
		}
		out = append(out, choice)
	}
	return out, ignored
}

// GateChoiceFailures checks the release integrator's requests before the
// controller schedules any work. Require one reasoned choice per gate.
// Every always gate must run and an unresolved gate blocks the merge.
func GateChoiceFailures(gates []DoneGate, chosen []GateChoice) []string {
	var failures []string
	counts := make(map[string]int, len(chosen))
	for _, choice := range chosen {
		if !slices.ContainsFunc(gates, func(gate DoneGate) bool { return gate.Name == choice.Gate }) {
			failures = append(
				failures,
				fmt.Sprintf("gates: %s is not a Done gate of the epic; name only the Done gates",
					choice.Gate),
			)
			continue
		}
		counts[choice.Gate]++
	}
	for _, gate := range gates {
		i := slices.IndexFunc(chosen, func(choice GateChoice) bool { return choice.Gate == gate.Name })
		switch {
		case gate.Unresolved != "":
			failures = append(failures, fmt.Sprintf(
				"gates: Done gate %s does not resolve (%s), so it cannot run and the merged tree cannot pass it: "+
					"return blocked and name it in evidence", gate.Name, gate.Unresolved))
		case i < 0:
			failures = append(failures, fmt.Sprintf(
				"gates: Done gate %s is not named; name every Done gate once, with whether to request it and why",
				gate.Name))
		case counts[gate.Name] > 1:
			failures = append(failures, fmt.Sprintf("gates: Done gate %s is named %d times; name it once", gate.Name,
				counts[gate.Name]))
		case strings.TrimSpace(chosen[i].Reason) == "":
			failures = append(failures, fmt.Sprintf(
				"gates: Done gate %s gives no reason; say why to request it, or what in the two sides' changes shows "+
					"nothing it checks could have changed", gate.Name))
		case gate.Always && !chosen[i].Run:
			failures = append(failures, fmt.Sprintf(
				"gates: Done gate %s is declared always, so it is never skipped: request it with run true",
				gate.Name))
		}
	}
	return failures
}

// VerifyScopeOf excludes post-release items and leaves reproduction to the batch.
func VerifyScopeOf(run store.NodeRun, rows Rows, seq int64) VerifyScope {
	if seq != 0 {
		return VerifyScope{Round: true}
	}
	scope := VerifyScope{
		Tests: requirementIDs(testRequirements(rows.Epic.Requirements)), TakeMain: run.Kind == kindTakeMain,
	}
	if len(compositionChecks(rows.Epic, run.Kind)) > 0 {
		scope.CompositionBase = rows.Epic.Base
	}
	return scope
}

// requirementIDs returns the ids of requirements, in their order.
func requirementIDs(requirements []store.ChangeRequirement) []string {
	if len(requirements) == 0 {
		return nil
	}
	ids := make([]string, 0, len(requirements))
	for _, requirement := range requirements {
		ids = append(ids, requirement.ID)
	}
	return ids
}

// recordedVerifications returns the verifications an integrate run's result records: the batch's own, nil when none is
// recorded, and each round's. A result whose verifications do not decode records none, so the planner selection is read again.
func recordedVerifications(result string) (*Verification, []RoundVerification) {
	var recorded struct {
		Verification *Verification       `json:"verification"`
		Rounds       []RoundVerification `json:"roundVerifications"`
	}
	if json.Unmarshal([]byte(result), &recorded) != nil {
		return nil, nil
	}
	// A standalone step has no governing planner turn or assignment. Its skips cannot authorize a gate,
	// an advance or review, even if the result was saved before a restart.
	validate := func(v *Verification) {
		if !v.governed() && v.Unplanned == "" {
			*v = UnplannedVerification(v.Step, "the recorded selection lacks a valid assignment or planner turn")
		}
	}
	if recorded.Verification != nil {
		validate(recorded.Verification)
	}
	for i := range recorded.Rounds {
		validate(&recorded.Rounds[i].Verification)
	}
	return recorded.Verification, recorded.Rounds
}

// batchVerification requests the planner selection once, before the batch's gates.
func batchVerification(run store.NodeRun) (Verification, Action, bool) {
	if recorded, _ := recordedVerifications(run.Result); recorded != nil {
		return *recorded, Action{}, true
	}
	return Verification{}, Action{Kind: ActVerify}, false
}

// roundVerification records a separate gate selection for each merged commit.
func roundVerification(run store.NodeRun, seq, round int64) (Verification, Action, bool) {
	_, rounds := recordedVerifications(run.Result)
	for _, recorded := range rounds {
		if recorded.Task == seq && recorded.Round == round {
			return recorded.Verification, Action{}, true
		}
	}
	items := []string{strconv.FormatInt(seq, 10), roundItem(round)}
	return Verification{}, Action{Kind: ActVerify, Items: items}, false
}

// VerificationLines explains gate floors, reproductions and ignored entries in the run output.
func VerificationLines(chosen Verification) []string {
	if chosen.Unplanned != "" {
		return []string{
			fmt.Sprintf("verification %s has no planner selection: %s", chosen.Step, clip(chosen.Unplanned)),
		}
	}
	lines := make([]string, 0, len(chosen.Gates)+len(chosen.Reproductions)+len(chosen.Ignored))
	for _, gate := range chosen.Gates {
		lines = append(lines, gateLine(gate))
	}
	for _, choice := range chosen.Reproductions {
		action := "requested"
		if !choice.Run {
			action = "skipped"
		}
		lines = append(lines, withWhy("verification "+action+" reproduction "+choice.Requirement, "", choice.Reason))
	}
	for _, ignored := range chosen.Ignored {
		lines = append(lines, "verification ignored "+ignored)
	}
	return lines
}

// gateLine returns the line of one gate's choice: `verification ran Done gate <g>` or `verification skipped Done gate
// <g>`, then why: the step's reason, or the floor that ran it with the step's reason when it gave one.
func gateLine(choice GateChoice) string {
	verb := "skipped"
	if choice.Run {
		verb = "ran"
	}
	line := fmt.Sprintf("verification %s Done gate %s", verb, choice.Gate)
	floor := ""
	switch choice.Floor {
	case FloorTakeMain:
		floor = "the merge includes changes outside the planned tasks"
	case FloorAlways:
		floor = "it is declared always"
	case FloorUnresolved:
		floor = "it does not resolve, so it runs and fails as an unresolved gate does"
	case FloorUnmentioned:
		floor = "the selection did not name it"
	}
	return withWhy(line, floor, choice.Reason)
}

// withWhy returns line with why it holds: `: <floor>` when a floor decided it, then `; the step said: <reason>` when
// the step gave a reason, or `: <reason>` alone when no floor did.
func withWhy(line, floor, reason string) string {
	switch {
	case floor != "" && reason != "":
		return line + ": " + floor + "; the step said: " + clip(reason)
	case floor != "":
		return line + ": " + floor
	case reason != "":
		return line + ": " + clip(reason)
	}
	return line
}

// clip returns text cut to verifyReasonMax bytes at a rune start, with an ellipsis when it was cut.
func clip(text string) string {
	const ellipsis = "..."
	if len(text) <= verifyReasonMax {
		return text
	}
	cut := verifyReasonMax - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + ellipsis
}

func (out *selection) readGates(entries []verifyEntry) string {
	for i, entry := range entries {
		reason := strings.TrimSpace(entry.Reason)
		switch {
		case entry.Gate == nil || strings.TrimSpace(*entry.Gate) == "":
			return fmt.Sprintf("gates[%d] names no gate", i)
		case entry.Run == nil:
			return fmt.Sprintf("gates[%d] (%s) says nothing of whether it runs", i, *entry.Gate)
		case reason == "":
			return fmt.Sprintf("gates[%d] (%s) gives no reason", i, *entry.Gate)
		}
		out.Gates = append(out.Gates, GateChoice{Gate: strings.TrimSpace(*entry.Gate), Run: *entry.Run, Reason: reason})
	}
	return ""
}

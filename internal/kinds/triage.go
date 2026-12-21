package kinds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/store"
)

// The verdicts a gate triage is recorded with: environment when the failure came from the machine the gate ran on,
// such as its load or a lost connection, flake when the gate failed by chance and would pass if run again as it is, and
// change when the change under test failed it. A triage whose answer was refused is recorded change too, and so is one
// that could judge nothing: its start was refused for good, or its step ended without a done return the same way as an
// earlier try did (JudgeTriage). Either way the gate fails as it would with no triage, and the planner reads why.
const (
	TriageEnvironment = "environment"
	TriageFlake       = "flake"
	TriageChange      = "change"
)

// The modes of an ActTriage action, its first item. TriageStart starts the triage step of a failed check, and
// TriageRecord records the triage once its step has ended.
const (
	TriageStart  = "start"
	TriageRecord = "record"
)

// triageWork returns the work of try n, counted from 0, of the triage step of the check whose work is work: the first
// try's work is "triage <work>", and each try after it, which follows a try whose step ended without a done return,
// adds its place counted from 1, so the second is "triage <work> try 2".
func triageWork(work string, n int) string {
	if n == 0 {
		return "triage " + work
	}
	return fmt.Sprintf("triage %s try %d", work, n+1)
}

// TriagedCheck returns the id of the check that the triage step with id step judges, among the checks of the node run
// at path in rows, and whether there is one: the check of a gate or command run, a Done gate of an integrate run, or a
// Done gate of one of its task integrator rounds, at its first run or any stored rerun of it, at the run's attempt. A
// triage step's id is NodeWorkID of the work triageWork names for its check's work and its try, so the check is found
// by the ids of the stored checks those works name, at its first try and each later try whose try before it is a
// stored step. A step that triages no stored check of the run names none.
func TriagedCheck(rows Rows, path, step string) (string, bool) {
	parts := make([]string, 0, 1+len(rows.Epic.DoneGates))
	parts = append(parts, checkPart)
	for i := range rows.Epic.DoneGates {
		parts = append(parts, donePart(i))
	}
	for _, run := range rows.Runs {
		if run.Path != path {
			continue
		}
		for _, checked := range triagedRuns(run, rows.Rounds) {
			if id, found := triagedPart(checked, parts, rows, step); found {
				return id, true
			}
		}
	}
	return "", false
}

// triagedRuns returns the runs whose checks a triage of the node run run may judge: run itself, and the run each of its
// recorded task integrator rounds at its attempt checks its merged commit under (roundRun).
func triagedRuns(run store.NodeRun, rounds []store.IntegrateRound) []store.NodeRun {
	runs := []store.NodeRun{run}
	for _, record := range rounds {
		if record.Path == run.Path && record.Attempt == run.Attempt {
			runs = append(runs, roundRun(run, record.Task, record.Round))
		}
	}
	return runs
}

// triagedPart returns the id of the check of one of parts of run, at its first run or a rerun of it stored among
// rows.Checks, one of whose triage tries has the id step, and whether there is one.
func triagedPart(run store.NodeRun, parts []string, rows Rows, step string) (string, bool) {
	for _, part := range parts {
		for k := 0; ; k++ {
			work := runWork(part, k)
			id := store.NodeWorkID(run.ID, run.Attempt, work)
			if _, stored := checkByID(rows.Checks, id); !stored {
				break
			}
			if triagedBy(run, rows.Steps, work, step) {
				return id, true
			}
		}
	}
	return "", false
}

// triagedBy reports whether step is the id of a try of the triage of the check of run whose work is work: its first
// try, or a later try whose try before it is a stored step.
func triagedBy(run store.NodeRun, steps []store.StepRow, work, step string) bool {
	for n := 0; ; n++ {
		id := store.NodeWorkID(run.ID, run.Attempt, triageWork(work, n))
		if id == step {
			return true
		}
		if !slices.ContainsFunc(steps, func(row store.StepRow) bool { return row.ID == id }) {
			return false
		}
	}
}

// triagedOutcome returns how the check with id among rows.Checks ended as a walk that triages failed checks reads it,
// given before, the ids of the checks of its part before it. A check lost at a restart is chainLost, and one that is
// not triageable, such as one that passed or did not run, is chainEnded. A triageable check is chainTriage while no
// triage of it is recorded, and chainEnded once its triage gave a change. Its triage's environment or flake verdict
// makes it chainTriagedEnvironment or chainTriagedFlake, so its part is rerun, unless its sign is that of any earlier
// check of before and its triage, the one just before it or one before that (triageSignOf): nothing changed between
// the two runs, so it is chainEnded, with the reason triageStall gives.
func triagedOutcome(rows Rows, id string, before []string) (chainOutcome, string) {
	check, ok := checkByID(rows.Checks, id)
	switch {
	case !ok:
		return chainNone, ""
	case check.State == store.NodeRunning:
		return chainRunning, ""
	case check.NotRun == store.LostAtRestart:
		return chainLost, ""
	case !triageable(check):
		return chainEnded, ""
	}
	triage, ok := triageOf(rows.Triages, id)
	if !ok {
		return chainTriage, ""
	}
	if triage.Verdict != TriageEnvironment && triage.Verdict != TriageFlake {
		return chainEnded, ""
	}
	sign := triageSignOf(check, triage)
	for _, earlier := range before {
		prior, triaged := triageOf(rows.Triages, earlier)
		priorCheck, stored := checkByID(rows.Checks, earlier)
		if triaged && stored && triageSignOf(priorCheck, prior) == sign {
			return chainEnded, triageStall(triage, earlier)
		}
	}
	if triage.Verdict == TriageEnvironment {
		return chainTriagedEnvironment, ""
	}
	return chainTriagedFlake, ""
}

// triageSign is what a triaged check's failure is compared by, to tell whether a rerun changed anything. It is read from
// the check itself, never from what its triage chose to quote: the verdict its triage gave, the check's revision, exit
// and timeout, and what in its own output says how it failed (store.CheckSign).
type triageSign struct {
	verdict, revision, failure string
	exit                       int
	timedOut                   bool
}

// triageSignOf returns the sign of check, a triaged check, and triage, its triage.
func triageSignOf(check store.NodeCheck, triage store.GateTriage) triageSign {
	return triageSign{
		verdict: triage.Verdict, revision: check.Revision, failure: store.CheckSign(check),
		exit: check.Exit, timedOut: check.TimedOut,
	}
}

// triageStall returns why a check whose triage repeated the triage of earlier, an earlier check of its part, was not
// rerun: the verdict, the exit, the commit and the failure the output shows were the same, so the reruns changed
// nothing.
func triageStall(triage store.GateTriage, earlier string) string {
	return fmt.Sprintf(
		"its triage answered %s as the triage of the earlier run %s did, which exited the same way at the same commit "+
			"with the same failure in its output, so rerunning changed nothing and the gate was not run again",
		triage.Verdict, earlier,
	)
}

// triageable reports whether check is one a triage judges: it ran and did not pass, by its exit, store.EnvironmentExit
// among them, or by running past its limit.
func triageable(check store.NodeCheck) bool {
	return check.NotRun == "" && !checkPassed(check)
}

// triageOf returns the triage recorded among triages for the check with id, and whether one is.
func triageOf(triages []store.GateTriage, id string) (store.GateTriage, bool) {
	return firstMatch(triages, func(triage store.GateTriage) bool { return triage.Check == id })
}

// triageAction decides the triage of the check that decides a part of run, which end names: a check that ran and failed
// and has no triage recorded. The triage runs as tries, each a step under the work triageWork names for its try under
// run's id and attempt. A try whose step ended without a done return failed on its own infrastructure, not on the
// check, so the next try follows it, unless its step ended with the same end as an earlier try's, the one just before
// it or any before that: then it is recorded, and JudgeTriage records that nothing could judge the failure. A try a
// restart ended was not the triage's doing, so its end is never compared, and the next try follows it. A try with no
// step starts one (TriageStart), and a paused or parked epic starts none. A try whose step is running waits, and one
// whose step ended done is recorded (TriageRecord). The action's IDs are the try's step id, the check's id, and then
// the ids of the checks of the part before it in order. Its Items are its mode and the name of the gate, "" for a
// command.
func triageAction(run store.NodeRun, rows Rows, end chainEnd, gate string) Action {
	var ends []string
	for n := 0; ; n++ {
		id := store.NodeWorkID(run.ID, run.Attempt, triageWork(end.work, n))
		act := Action{
			Kind:  ActTriage,
			IDs:   append([]string{id, end.id}, end.before...),
			Items: []string{TriageStart, gate},
		}
		step, started := firstMatch(rows.Steps, func(row store.StepRow) bool { return row.ID == id })
		switch {
		case started && step.End == "":
			return Action{Kind: ActNone}
		case started && (step.End == stepDone || slices.Contains(ends, step.End)):
			act.Items[0] = TriageRecord
			return act
		case started:
			if step.End != reviewEndEngineRestarted {
				ends = append(ends, step.End)
			}
			continue
		case rows.Epic.Paused || rows.Epic.Parked != "":
			return Action{Kind: ActNone}
		}
		return act
	}
}

// triageNote returns the line a failure's text carries for what triage found of the part end names, whose check
// failed: the triage of that check (triageLine), when one is recorded among triages, and the verdicts its part was rerun
// on before it, when any. It returns "" when neither is so, as for a part no triage judged.
func triageNote(triages []store.GateTriage, end chainEnd) string {
	var parts []string
	if triage, ok := triageOf(triages, end.id); ok {
		parts = append(parts, triageLine(triage))
	}
	var reran []string
	for _, id := range end.before {
		if triage, ok := triageOf(triages, id); ok && triage.Verdict != TriageChange {
			reran = append(reran, triage.Verdict)
		}
	}
	if len(reran) > 0 {
		parts = append(parts, fmt.Sprintf(
			"the gate was rerun on its earlier triages' verdicts (%s) and failed again", strings.Join(reran, ", "),
		))
	}
	if len(parts) == 0 {
		return ""
	}
	return "triage: " + strings.Join(parts, "; ")
}

// triageLine returns what triage found, as a failure's text reads it: its verdict, then the line it cites or else the
// evidence it quotes, then its reason, which says so when a change its judge gave cites nothing (judgeChange).
func triageLine(triage store.GateTriage) string {
	line := triage.Verdict
	switch {
	case triage.Citation != "":
		line += fmt.Sprintf(", citing %q", triage.Citation)
	case triage.Evidence != "":
		line += fmt.Sprintf(", quoting %q", triage.Evidence)
	}
	if triage.Reason != "" {
		line += ": " + triage.Reason
	}
	return line
}

// triageReturn is the structured return of a triage step: its verdict, the evidence it quotes from the gate's output,
// the failing test or lint line it cites, and its reason.
type triageReturn struct {
	Verdict  string `json:"verdict"`
	Evidence string `json:"evidence"`
	Citation string `json:"citation"`
	Reason   string `json:"reason"`
}

// decodeTriage decodes raw, a triage step's return. A return that is not a JSON object of that shape is an error.
func decodeTriage(raw []byte) (triageReturn, error) {
	var ret triageReturn
	if err := json.Unmarshal(raw, &ret); err != nil {
		return triageReturn{}, fmt.Errorf("the return is not a JSON object: %w", err)
	}
	return ret, nil
}

// ScopedTriageFailures checks the current offer after schema restoration. Only
// reruns enter the ledger. A failure without a usable identity can always omit
// both naming fields and let the recorded gate signature identify it.
func ScopedTriageFailures(check store.NodeCheck, raw []byte) []string {
	var ret struct {
		triageReturn
		Item     *int64          `json:"item"`
		Identity *triageIdentity `json:"identity"`
	}
	if err := json.Unmarshal(raw, &ret); err != nil {
		return []string{"triage return: " + err.Error()}
	}
	if strings.TrimSpace(ret.Reason) == "" {
		return []string{"reason: explain the verdict or why a retry cannot help"}
	}
	quote := ret.Evidence
	switch ret.Verdict {
	case TriageChange:
		if ret.Item != nil || ret.Identity != nil || ret.Evidence != "" {
			return []string{"change: omit item, identity and evidence. Use citation for a failing line"}
		}
		quote = ret.Citation
	case TriageEnvironment, TriageFlake:
		if ret.Citation != "" {
			return []string{"citation: omit for a retry. Quote the evidence instead"}
		}
		if ret.Item != nil && (*ret.Item <= 0 || ret.Identity != nil) {
			return []string{"item: give one positive open item ID or an identity, or omit both"}
		}
		if ret.Identity != nil && !validTriageIdentity(check, ret.Identity) {
			return []string{
				"identity: name the package, any test and file from the output and describe the failure, or omit identity",
			}
		}
	}
	if failures := triageFailures(check, ret.triageReturn); len(failures) > 0 {
		return failures
	}
	return checkQuotedLines(check, quote)
}

func validTriageIdentity(check store.NodeCheck, id *triageIdentity) bool {
	names := outputNames(check)
	_, ok := namedIdentity(names, id)
	return ok && strings.TrimSpace(id.Description) != "" && (id.File == "" || names(id.File))
}

// A quote cannot splice streams or adjacent lines. Keep the earlier
// whitespace-tolerant substring check for stored judgments and earlier offers.
func checkQuotedLines(check store.NodeCheck, quote string) []string {
	lines := make(map[string]bool)
	for _, text := range []string{check.Stdout, check.Stderr, strings.Join(check.KeyLines, "\n"), check.StoppedLine()} {
		for line := range strings.Lines(TriageText(text)) {
			lines[spaced(line)] = true
		}
	}
	for line := range strings.Lines(TriageText(quote)) {
		if key := spaced(line); key != "" && !lines[key] {
			return []string{fmt.Sprintf("quote the complete output line containing %q", key)}
		}
	}
	return nil
}

// TriageFailures returns the lines on which raw, the return of the step that triages check, fails, which the step is
// sent back to fix: it does not decode, it names no known verdict, an environment or flake verdict quotes no evidence
// or quotes a line the check's output does not hold, or a change cites a line the output does not hold. The check's
// output is its stdout and stderr tails and its key lines (see unquoted). A change that cites nothing passes, since the
// output may show no failing line. It returns none for a return that passes.
func TriageFailures(check store.NodeCheck, raw []byte) []string {
	ret, err := decodeTriage(raw)
	if err != nil {
		return []string{"triage return: " + err.Error()}
	}
	return triageFailures(check, ret)
}

func triageFailures(check store.NodeCheck, ret triageReturn) []string {
	switch ret.Verdict {
	case TriageEnvironment, TriageFlake:
		return evidenceFailures(check, ret)
	case TriageChange:
		return citationFailures(check, ret)
	}
	return []string{fmt.Sprintf(
		"verdict: %q is none of %s, %s and %s", ret.Verdict, TriageEnvironment, TriageFlake, TriageChange,
	)}
}

// evidenceFailures returns the lines on which the evidence of ret, an environment or flake verdict on check, fails: it
// quotes nothing, or it quotes a line the check's output does not hold.
func evidenceFailures(check store.NodeCheck, ret triageReturn) []string {
	if spaced(TriageText(ret.Evidence)) == "" {
		return []string{fmt.Sprintf(
			"evidence: a verdict of %s quotes the line or lines of the gate's output that show it", ret.Verdict,
		)}
	}
	var failures []string
	for _, line := range unquoted(check, ret.Evidence) {
		failures = append(failures, fmt.Sprintf(
			"evidence: %q does not appear in the gate's output; quote its lines exactly as they stand", line,
		))
	}
	return failures
}

// citationFailures returns the lines on which the citation of ret, a change verdict on check, fails: each line it cites
// that the check's output does not hold.
func citationFailures(check store.NodeCheck, ret triageReturn) []string {
	missing := unquoted(check, ret.Citation)
	failures := make([]string, 0, len(missing))
	for _, line := range missing {
		failures = append(failures, fmt.Sprintf(
			"citation: %q does not appear in the gate's output; cite the failing line exactly as it stands, or "+
				"leave citation empty when the output shows none", line,
		))
	}
	return failures
}

// JudgeTriage returns the triage to record for check from row, the try of the step that triaged it that triageAction
// records. Its Verdict, Evidence, Citation and Reason are set, and the rest is left to the caller. An environment or
// flake verdict stands, with its evidence and reason, when its evidence passes (evidenceFailures). A change stands with
// its citation when the check's output, its tails and key lines, holds the line it cites, and without it otherwise.
// Every other answer is recorded change, with why: its return does not decode or names no known verdict, or a rerun
// verdict's evidence fails. A row that did not end done is recorded only once it ended as an earlier try did, so it is
// recorded change with that: nothing judged the failure, and the planner reads why.
func JudgeTriage(check store.NodeCheck, row store.StepRow) store.GateTriage {
	if row.End != stepDone {
		return store.GateTriage{
			Verdict: TriageChange,
			Reason: "the triage step " + stepEnding(row) + ", as an earlier try did, so nothing judged the failure " +
				"and the gate fails as it would with no triage",
		}
	}
	ret, err := decodeTriage([]byte(row.Result))
	if err != nil {
		return store.GateTriage{
			Verdict: TriageChange,
			Reason:  "the triage's return is refused, so the failure counts as a change: " + err.Error(),
		}
	}
	switch ret.Verdict {
	case TriageEnvironment, TriageFlake:
		return judgeRerun(check, ret)
	case TriageChange:
		return judgeChange(check, ret)
	}
	return store.GateTriage{
		Verdict: TriageChange,
		Reason:  fmt.Sprintf("the triage named no known verdict (%q), so the failure counts as a change", ret.Verdict),
	}
}

// judgeRerun returns the triage to record for ret, an environment or flake verdict on check: the verdict, when its
// evidence passes, and otherwise a change with why and with the reason the triage gave.
func judgeRerun(check store.NodeCheck, ret triageReturn) store.GateTriage {
	if failures := evidenceFailures(check, ret); len(failures) > 0 {
		return store.GateTriage{Verdict: TriageChange, Reason: fmt.Sprintf(
			"the triage answered %s, but its evidence is refused (%s), so the failure counts as a change; its reason: %s",
			ret.Verdict,
			strings.Join(failures, "; "),
			ret.Reason,
		)}
	}
	return store.GateTriage{Verdict: ret.Verdict, Evidence: ret.Evidence, Reason: ret.Reason}
}

// judgeChange returns the triage to record for ret, a change verdict on check: with its citation when the check's output
// holds every line of it. Otherwise it has none, and its reason ends by naming the citation the output does not hold,
// or by saying that it cites no failing test or lint line.
func judgeChange(check store.NodeCheck, ret triageReturn) store.GateTriage {
	citation := strings.TrimSpace(ret.Citation)
	var note string
	switch {
	case citation == "":
		note = "it cites no failing test or lint line"
	case len(unquoted(check, citation)) > 0:
		note = fmt.Sprintf("its citation %q does not appear in the gate's output", citation)
	default:
		return store.GateTriage{Verdict: TriageChange, Citation: citation, Reason: ret.Reason}
	}
	reason := strings.TrimSpace(ret.Reason)
	if reason == "" {
		return store.GateTriage{Verdict: TriageChange, Reason: note}
	}
	return store.GateTriage{Verdict: TriageChange, Reason: fmt.Sprintf("%s (%s)", reason, note)}
}

// stepEnding names how row, a step that did not end done, ended: its end, the status it returned, and the reason it
// stored.
func stepEnding(row store.StepRow) string {
	ending := "ended " + row.End
	if row.Status != "" {
		ending += " with status " + row.Status
	}
	if row.Reason != "" {
		ending += ": " + row.Reason
	}
	return ending
}

// unquoted returns each line of quote, with its spacing normalized, that the output of check does not hold: its stdout
// and stderr tails and its key lines, which keep lines of its whole output that the tails may have cut off, each read as
// TriageText reads them, with their spacing normalized too. A blank line of quote is passed over, so a quote of nothing
// holds every line.
func unquoted(check store.NodeCheck, quote string) []string {
	output := checkOutput(check)
	var missing []string
	for raw := range strings.Lines(TriageText(quote)) {
		if line := spaced(raw); line != "" && !strings.Contains(output, line) {
			missing = append(missing, line)
		}
	}
	return missing
}

// checkOutput returns the output of check that a triage's quotes are checked against, and that the identity it names is
// checked against: its stdout and stderr tails and its key lines, each read as TriageText reads them, and the line that
// says a ruling stopped it when one did (store.NodeCheck.StoppedLine), with each run of white space made one space.
func checkOutput(check store.NodeCheck) string {
	output := TriageText(check.Stdout) + "\n" + TriageText(check.Stderr) + "\n" +
		TriageText(strings.Join(check.KeyLines, "\n"))
	if line := check.StoppedLine(); line != "" {
		output += "\n" + TriageText(line)
	}
	return spaced(output)
}

// spaced returns text with each run of white space made one space, and none at its ends.
func spaced(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// triageNaming is the part of a triage's return that names what failed: the id of the open ledger item the failure is,
// or the identity of the failure when it is none of them. Each is optional, so zero and nil name nothing.
type triageNaming struct {
	Item     int64           `json:"item"`
	Identity *triageIdentity `json:"identity"`
}

// triageIdentity is the identity a triage's return gives the failure it names.
type triageIdentity struct {
	Package     string `json:"package"`
	Test        string `json:"test"`
	File        string `json:"file"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

// TriageIdentity returns the ledger item and identity of what failed a failed check, a run of gate ("" for a command),
// as the triage step row's return names it. open is every open item of the repository's ledger, whether or not the
// triage's prompt listed it, so an item the triage found by searching the ledger is used as one it was shown. It returns
// the id and identity of the item among open that the return names. Otherwise it returns the identity the return
// gives, with item zero, when that stands: its kind is one of store.FailureKinds, its package is non-empty and the
// check's output names it, and its test, when it gives one, is named too (outputNames). Otherwise the failure is named
// by its signature (SignIdentity), with item zero, as is a return that names nothing it can read. An item not among
// open is not used.
func TriageIdentity(
	check store.NodeCheck, row store.StepRow, open []store.FailureItem, gate string,
) (int64, store.FailureIdentity) {
	var named triageNaming
	if err := json.Unmarshal([]byte(row.Result), &named); err != nil {
		return 0, SignIdentity(check, gate)
	}
	if i := slices.IndexFunc(open, func(item store.FailureItem) bool {
		return named.Item != 0 && item.ID == named.Item
	}); i >= 0 {
		return open[i].ID, open[i].Identity
	}
	if identity, ok := namedIdentity(outputNames(check), named.Identity); ok {
		return 0, identity
	}
	return 0, SignIdentity(check, gate)
}

// outputNames returns the test of whether the output of check, a failed check (checkOutput), names a text, such as a
// package or a test: the text, with each run of white space made one space, is not empty and the output holds it. A
// triage's named identity is held to it (namedIdentity).
func outputNames(check store.NodeCheck) func(text string) bool {
	output := checkOutput(check)
	return func(text string) bool {
		text = spaced(text)
		return text != "" && strings.Contains(output, text)
	}
}

// namedIdentity returns the identity a triage's return gives, named, and whether it stands against names, the test of
// whether the failed check's output names a text (outputNames): its kind is one of store.FailureKinds, its package is
// named, and its test, when it gives one, is named too.
func namedIdentity(names func(string) bool, named *triageIdentity) (store.FailureIdentity, bool) {
	if named == nil {
		return store.FailureIdentity{}, false
	}
	pkg, test := spaced(named.Package), spaced(named.Test)
	if !slices.Contains(store.FailureKinds(), named.Kind) || !names(pkg) || (test != "" && !names(test)) {
		return store.FailureIdentity{}, false
	}
	return store.FailureIdentity{
		Package: pkg, Test: test, File: spaced(named.File), Kind: named.Kind, Description: named.Description,
	}, true
}

// SignIdentity returns the signature identity of check, a failed run of gate ("" for a command), for the failure
// ledger: its sign is store.CheckSign, or when that is empty, "<gate> exit <n>", "<gate> stopped by a ruling" for a
// check a ruling stopped, or "<gate> timed out" for a check that timed out. Its kind is hang for a check that timed out
// or was stopped, and other otherwise, and its description is its sign. A cost check takes the same identity.
func SignIdentity(check store.NodeCheck, gate string) store.FailureIdentity {
	sign := store.CheckSign(check)
	if sign == "" {
		sign = fmt.Sprintf("%s exit %d", gate, check.Exit)
		switch {
		case check.Stopped != "":
			sign = gate + " stopped by a ruling"
		case check.TimedOut:
			sign = gate + " timed out"
		}
	}
	kind := store.FailureKindOther
	if check.TimedOut || check.Stopped != "" {
		kind = store.FailureKindHang
	}
	return store.FailureIdentity{Sign: sign, Kind: kind, Description: sign}
}

// TriageText returns text as a triage reads it: each escape sequence a terminal reads taken out (keylines.Plain), each
// carriage return read as the end of a line, and every other control character but a tab or a newline taken out. A
// triage's prompt shows a gate's output so, and its quotes are checked against the output read so.
func TriageText(text string) string {
	text = keylines.Plain(strings.ReplaceAll(text, "\r\n", "\n"))
	var cleaned strings.Builder
	for _, r := range text {
		switch {
		case r == '\r':
			cleaned.WriteByte('\n')
		case r == '\n' || r == '\t' || !unicode.IsControl(r):
			cleaned.WriteRune(r)
		}
	}
	return cleaned.String()
}

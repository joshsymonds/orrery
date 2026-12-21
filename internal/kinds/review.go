package kinds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// Review is the review kind. Its run is the epic's end-of-epic review at the revision it froze. Each enabled reviewer's
// try chain runs once, and a reviewer that fails with findings has each finding's verifier chain run once, unless its
// verify is off. The run ends passed with the verdicts and the ledger its chains settled.
type Review struct{}

// The ends of a step the try chains read, the status a finished gate return has, and the results and verdicts a review
// stores.
const (
	reviewEndEngineRestarted  = "engine_restarted"
	stepEndChecksFailed       = "checks_failed"
	reviewEndStopped          = "stopped"
	reviewEndGateFailed       = "gate_failed"
	reviewStatusDone          = "done"
	reviewVerdictHolds        = "holds"
	reviewVerdictFails        = "fails"
	reviewVerdictGap          = "gap"
	reviewVerdictUndetermined = "undetermined"
	reviewResultConfirmed     = "confirmed"
	reviewResultDropped       = "dropped"
	reviewResultUndetermined  = "undetermined"
	reviewResultFails         = "fails"
)

// tries is where one part's try chain stands. Exactly one of start, wait, hold, verdict and gap is set.
type tries struct {
	start   string         // the id of the try to start
	wait    bool           // a try is still running
	hold    string         // the id of a stopped step that is not held yet
	verdict *store.StepRow // the step whose end gave a verdict
	gap     string         // the reason the part is a gap
	last    string         // the id of the last try that has a step ("" when none)
}

// walkTries walks the tries of part of run over rows.Steps; isVerdict reports whether an ended step gave a verdict.
// A restart is free and a stop is free once its step is held. Any other end without a verdict is costly, and
// the next try starts after it, unless it ends as an earlier costly try of the part did (StepSignature): then nothing
// changed between them, and the part is a gap, with a reason that names both ends (repeatGap). Every earlier costly
// try is compared, so ends that alternate settle too. A free end is passed over in the comparison. A restart is free
// once: a try lost at a restart right after a try lost at a restart at the same revision, with no other end between
// them, is a gap too (restartGap), since a step that takes orreryd down each time it runs would otherwise restart for
// ever.
func walkTries(run store.NodeRun, part string, rows Rows, isVerdict func(store.StepRow) bool) tries {
	var (
		chain     tries
		restarted *store.StepRow
	)
	earlier := map[string]store.StepRow{}
	for try := 1; ; try++ {
		id := reviewTryID(run, part, try)
		i := slices.IndexFunc(rows.Steps, func(step store.StepRow) bool { return step.ID == id })
		if i < 0 {
			return chain.next(id, run.Result)
		}
		step := rows.Steps[i]
		chain.last = id
		switch {
		case step.End == "":
			chain.wait = true
			return chain
		case isVerdict(step):
			chain.verdict = &step
			return chain
		case step.End == reviewEndEngineRestarted:
			if restarted != nil && restarted.Revision == step.Revision {
				chain.gap = restartGap(part, *restarted, step)
				return chain
			}
			restarted = &step
			continue
		case step.End == reviewEndStopped && !slices.Contains(rows.Review.Holds, id):
			chain.hold = id
			return chain
		case step.End == reviewEndStopped:
			restarted = nil
			continue
		}
		restarted = nil
		signature := StepSignature(step)
		if first, repeated := earlier[signature]; repeated {
			chain.gap = repeatGap(part, first, step)
			return chain
		}
		earlier[signature] = step
	}
}

// ReviewStartFailures reads the reasons units could not start. The run result is
// keyed by try ID, so a later review of the same specialist starts independently.
func ReviewStartFailures(result string) (map[string]string, error) {
	if result == "" {
		return make(map[string]string), nil
	}
	var failures map[string]string
	if err := json.Unmarshal([]byte(result), &failures); err != nil {
		return nil, fmt.Errorf("read review start failures: %w", err)
	}
	if failures == nil {
		return nil, fmt.Errorf("expected review start failures by try ID, got null")
	}
	return failures, nil
}

// A refused try has no step. Settle its gap without discarding the last real
// step in the chain, if any.
func (chain tries) next(id, result string) tries {
	failures, err := ReviewStartFailures(result)
	switch {
	case err != nil:
		chain.gap = err.Error()
	case failures[id] != "":
		chain.gap = failures[id]
	default:
		chain.start = id
	}
	return chain
}

// restartGap returns the reason a part is a gap when two of its tries in a row were lost at a restart at the same
// revision: `<part> was lost at a restart on two tries in a row at <revision>, with nothing between them (step
// <earlier id>, then step <later id>)`. Each restart says orreryd went down while the step ran, so the planner reads
// the steps and decides whether the step brings orreryd down.
func restartGap(part string, earlier, later store.StepRow) string {
	return fmt.Sprintf(
		"%s was lost at a restart on two tries in a row at %s, with nothing between them (step %s, then step %s)",
		part, later.Revision, earlier.ID, later.ID,
	)
}

// StepSignature returns what a costly end of a step is, as a repeat is read, by a review part's tries and by the rounds
// of the task integrator: its end kind, and for a checks_failed end
// the names of the checks its last round failed, in order. The reason's text is not part of it: it carries stderr
// lines, timings, ids and the model's wording, which differ between tries that fail the same way.
func StepSignature(step store.StepRow) string {
	if step.End != stepEndChecksFailed {
		return step.End
	}
	last := 0
	for _, check := range step.Checks {
		last = max(last, check.Round)
	}
	var failed []string
	for _, check := range step.Checks {
		if check.Round == last && !check.OK && !slices.Contains(failed, check.Name) {
			failed = append(failed, check.Name)
		}
	}
	slices.Sort(failed)
	return step.End + ":" + strings.Join(failed, ",")
}

// repeatGap returns the reason a part is a gap when its try ended as an earlier costly try did: `<part> ended as an
// earlier try did, with no change: <end>: <reason> (step <earlier id>, then step <later id>)`. The end and the reason
// are the later step's, and the ids are the steps' own, so the planner can read each step.
func repeatGap(part string, earlier, later store.StepRow) string {
	return fmt.Sprintf(
		"%s ended as an earlier try did, with no change: %s: %s (step %s, then step %s)",
		part, later.End, later.Reason, earlier.ID, later.ID,
	)
}

// reviewTryID returns the id of try number try of part of run: the id of part for the first try, and the id of
// "<part> try <n>" for each try after it.
func reviewTryID(run store.NodeRun, part string, try int) string {
	if try == 1 {
		return store.NodeWorkID(run.ID, run.Attempt, part)
	}
	return store.NodeWorkID(run.ID, run.Attempt, fmt.Sprintf("%s try %d", part, try))
}

// reviewGateReturn is the part of a reviewer's kept return the review reads: its status, its findings, each as its schema
// keys map to strings, and the result each assertion got.
type reviewGateReturn struct {
	Status   string              `json:"status"`
	Findings []map[string]string `json:"findings"`
	Results  []struct {
		Result string `json:"result"`
	} `json:"results"`
}

// FindingVerdict reads the decision on the step's assigned finding. Earlier steps
// used a single-entry array. Its echoed ID never selected the target.
func FindingVerdict(raw string) (result, evidence string, ok bool) {
	type decision struct {
		Result   string `json:"result"`
		Evidence string `json:"evidence"`
	}
	var ret struct {
		decision
		Results []decision `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &ret); err != nil {
		return "", "", false
	}
	if ret.Results != nil {
		if len(ret.Results) != 1 || ret.Result != "" {
			return "", "", false
		}
		return ret.Results[0].Result, ret.Results[0].Evidence, true
	}
	return ret.Result, ret.Evidence, ret.Result != "" && strings.TrimSpace(ret.Evidence) != ""
}

// reviewFailedFindings returns the findings of a gate return that finished and failed with findings: its status is done,
// no assertion is undetermined and it raised at least one. It reports false for any other return.
func reviewFailedFindings(result string) ([]map[string]string, bool) {
	var ret reviewGateReturn
	if err := json.Unmarshal([]byte(result), &ret); err != nil {
		return nil, false
	}
	if ret.Status != reviewStatusDone || len(ret.Findings) == 0 {
		return nil, false
	}
	fails, undetermined := false, false
	for _, assertion := range ret.Results {
		switch assertion.Result {
		case reviewResultFails:
			fails = true
		case reviewResultUndetermined:
			undetermined = true
		}
	}
	if undetermined && !fails {
		return nil, false
	}
	return ret.Findings, true
}

// reviewUndetermined reports whether a gate return finished with an undetermined result: its status is done and one of
// its assertions is undetermined, whatever findings it raised. The review records that as the reviewer's verdict with
// the step's reason, which names every assertion that is not holds. It is not a costly end.
func reviewUndetermined(result string) bool {
	var ret reviewGateReturn
	if err := json.Unmarshal([]byte(result), &ret); err != nil || ret.Status != reviewStatusDone {
		return false
	}
	undetermined := false
	for _, assertion := range ret.Results {
		switch assertion.Result {
		case reviewResultFails:
			return false
		case reviewResultUndetermined:
			undetermined = true
		}
	}
	return undetermined
}

// reviewRaisedFindings returns the findings a done return raised, whatever its results say, or nil when it does not read.
func reviewRaisedFindings(result string) []map[string]string {
	var ret reviewGateReturn
	if err := json.Unmarshal([]byte(result), &ret); err != nil || ret.Status != reviewStatusDone {
		return nil
	}
	return ret.Findings
}

// reviewIsReviewerVerdict reports whether a reviewer step's end gives a verdict: a done step holds, and a gate_failed
// step whose return failed with findings fails, or whose return is undetermined.
func reviewIsReviewerVerdict(step store.StepRow) bool {
	switch step.End {
	case stepDone:
		return true
	case reviewEndGateFailed:
		_, failed := reviewFailedFindings(step.Result)
		return failed || reviewUndetermined(step.Result)
	}
	return false
}

// reviewVerifierVerdict checks the assigned finding's decision against this role's outcomes.
func reviewVerifierVerdict(step store.StepRow) (result, evidence string, ok bool) {
	if step.End != stepDone {
		return "", "", false
	}
	result, evidence, ok = FindingVerdict(step.Result)
	if !ok {
		return "", "", false
	}
	switch result {
	case reviewResultConfirmed, reviewResultDropped, reviewResultUndetermined:
		return result, evidence, true
	}
	return "", "", false
}

// reviewIsVerifierVerdict reports whether a verifier step's end gives a verdict.
func reviewIsVerifierVerdict(step store.StepRow) bool {
	_, _, ok := reviewVerifierVerdict(step)
	return ok
}

// reviewPass is one walk of a review run's try chains. It holds the units the walk asks to start, the hold it asks for
// first, whether a chain waits, and the verdicts and findings the chains have settled. after is the position the
// ledger's findings run on from: 0 for a review, which numbers its findings from 1.
type reviewPass struct {
	run      store.NodeRun
	rows     Rows
	after    int64
	starts   []Unit
	hold     *Action
	waiting  bool
	verdicts []store.ReviewVerdict
	findings []store.LedgerFinding
}

// Decide decides a review run. Without a revision it prepares the run. Otherwise it walks each reviewer's try chain and
// the verifier chains of the findings reviewers raise, and decides what the walk asks for.
func (Review) Decide(node Node, rows Rows) Action {
	if node.Run.Revision == "" {
		return prepare(rows)
	}
	pass := reviewPass{run: node.Run, rows: rows}
	for i, reviewer := range rows.Reviewers {
		pass.settleReviewer(i+1, reviewer)
	}
	return pass.decide()
}

// decide holds the first stopped step the walk asks to hold for, which tells the owner and starts no work, starts
// the work the chains ask for, waits while a chain runs, or ends passed with the verdicts and the ledger the chains
// settled.
func (p *reviewPass) decide() Action {
	switch {
	case p.hold != nil:
		return *p.hold
	case len(p.starts) > 0:
		if p.rows.Epic.Paused || p.rows.Epic.Parked != "" {
			return Action{Kind: ActNone}
		}
		ids := make([]string, 0, len(p.starts))
		for _, unit := range p.starts {
			ids = append(ids, unit.ID)
		}
		return Action{Kind: ActStart, IDs: ids, Units: p.starts}
	case p.waiting:
		return Action{Kind: ActNone}
	}
	return Action{
		Kind: ActEnd, Outcome: outcomePassed, Output: reviewLines(p.verdicts), Verdicts: p.verdicts,
		Ledger: p.ledger(),
	}
}

// settleReviewer walks the try chain of the reviewer at position. A done step holds. A gate_failed step whose return is
// undetermined is undetermined, with the step's reason. A gate_failed step with findings fails, and each of its
// findings is settled. A gap is a verdict too.
func (p *reviewPass) settleReviewer(position int, reviewer Reviewer) {
	part := fmt.Sprintf("reviewer %d", position)
	chain := walkTries(p.run, part, p.rows, reviewIsReviewerVerdict)
	switch {
	case chain.gap != "":
		p.addVerdict(position, reviewer, store.ReviewVerdict{
			Step: chain.last, Verdict: reviewVerdictGap, Reason: chain.gap,
		})
	case chain.verdict == nil:
		p.pending(chain, Unit{Part: part, Reviewer: reviewer.Name})
	case chain.verdict.End == stepDone:
		p.addVerdict(position, reviewer, store.ReviewVerdict{Step: chain.verdict.ID, Verdict: reviewVerdictHolds})
	case reviewUndetermined(chain.verdict.Result):
		p.addVerdict(position, reviewer, store.ReviewVerdict{
			Step: chain.verdict.ID, Verdict: reviewVerdictUndetermined, Reason: chain.verdict.Reason,
		})
		// A finding raised beside an undetermined result is still a candidate defect: it is settled like any other.
		for i, raised := range reviewRaisedFindings(chain.verdict.Result) {
			p.settleFinding(position, reviewer, i+1, raised, chain.verdict.ID)
		}
	default:
		// reviewIsReviewerVerdict has read this return as one with findings, so the findings are read without a second check.
		findings, _ := reviewFailedFindings(chain.verdict.Result)
		p.addVerdict(position, reviewer, store.ReviewVerdict{Step: chain.verdict.ID, Verdict: reviewVerdictFails})
		for i, raised := range findings {
			p.settleFinding(position, reviewer, i+1, raised, chain.verdict.ID)
		}
	}
}

// addVerdict appends verdict as the verdict of the reviewer at position.
func (p *reviewPass) addVerdict(position int, reviewer Reviewer, verdict store.ReviewVerdict) {
	verdict.Position, verdict.Reviewer = int64(position), reviewer.Name
	p.verdicts = append(p.verdicts, verdict)
}

// settleFinding settles finding number place that the reviewer at position raised in its step raisedBy. With verify off
// it is confirmed unverified. Otherwise its verifier chain decides it: a verdict gives its result, and a gap leaves it
// undetermined. A verifier it starts names raisedBy, so it reads the test runs that step ran.
func (p *reviewPass) settleFinding(
	position int, reviewer Reviewer, place int, raised map[string]string, raisedBy string,
) {
	finding := store.LedgerFinding{
		ID:       fmt.Sprintf("%s-%d", reviewer.Name, place),
		Reviewer: reviewer.Name,
		Finding:  raised["id"],
		Claim:    raised["claim"],
		Citation: raised["citation"],
		Location: raised["location"],
		Evidence: raised["evidence"],
		VerifyBy: raised["verify_by"],
	}
	if !reviewer.Verify {
		finding.Result, finding.Unverified = reviewResultConfirmed, true
		finding.Reason = fmt.Sprintf("unverified: reviewer %s has verify off", reviewer.Name)
		p.findings = append(p.findings, finding)
		return
	}
	part := fmt.Sprintf("verify %d %d", position, place)
	chain := walkTries(p.run, part, p.rows, reviewIsVerifierVerdict)
	switch {
	case chain.gap != "":
		finding.Step, finding.Result, finding.Reason = chain.last, reviewResultUndetermined, chain.gap
	case chain.verdict == nil:
		p.pending(chain, Unit{Part: part, Reviewer: reviewer.Name, RaisedBy: raisedBy, Finding: finding})
	default:
		result, evidence, _ := reviewVerifierVerdict(*chain.verdict)
		finding.Step, finding.Result, finding.Reason = chain.verdict.ID, result, evidence
	}
	p.findings = append(p.findings, finding)
}

// pending records what a chain with neither a verdict nor a gap asks for: a start, which Decide gathers into one start,
// a wait, or a stop to hold. The first stop is the action the pass returns. Its output is the owner's tell: the part
// tries again on the next pass, and change_pause is how the owner stops it trying.
func (p *reviewPass) pending(chain tries, unit Unit) {
	switch {
	case chain.start != "":
		unit.ID = chain.start
		p.starts = append(p.starts, unit)
	case chain.wait:
		p.waiting = true
	case chain.hold != "" && p.hold == nil:
		p.hold = &Action{
			Kind: ActStopTry, IDs: []string{chain.hold},
			Output: fmt.Sprintf(
				"%s step %s stopped: %s; the part tries again on the next pass. "+
					"To stop it trying, pause the epic with change_pause.",
				unit.Part, chain.hold, reviewStepReason(p.rows.Steps, chain.hold),
			),
		}
	}
}

// ledger returns the findings in ledger order, each with its place in the ledger: the places run on from after.
func (p *reviewPass) ledger() []store.LedgerFinding {
	for i := range p.findings {
		p.findings[i].Position = p.after + int64(i+1)
	}
	return p.findings
}

// reviewLines returns one line per verdict: the reviewer's name, then its verdict.
func reviewLines(verdicts []store.ReviewVerdict) string {
	lines := make([]string, 0, len(verdicts))
	for _, verdict := range verdicts {
		lines = append(lines, verdict.Reviewer+": "+verdict.Verdict)
	}
	return strings.Join(lines, "\n")
}

// reviewStepReason returns the reason of the step with id among steps, or "" when no step has the id.
func reviewStepReason(steps []store.StepRow, id string) string {
	i := slices.IndexFunc(steps, func(step store.StepRow) bool { return step.ID == id })
	if i < 0 {
		return ""
	}
	return steps[i].Reason
}

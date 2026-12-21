package suite

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// findingName is the case that freezes a review finding and its correction on the real delivery path.
const findingName = "repair-review"

// The checks the finding verdict adds to the delivery's, in findingRequired's order.
const (
	findingSeededCheck    = "seeded-defect"
	findingReviewCheck    = "review-finding"
	findingHandedCheck    = "handed-back"
	findingCorrectedCheck = "corrected"
	findingReReviewCheck  = "re-review"
	findingReplacedCheck  = "replaced"
)

// The events the case adds to the delivery's. The observer builds and runs each writer commit afresh, outside every
// participant; a reviewer reports each review it returned; the writer reports the try the engine handed back with the
// finding id its prompt cites; and after publication the observer reads the fulfilled record.
const (
	findingSeeded    = "finding-seeded"
	findingReview    = "finding-review"
	findingRetry     = "finding-retry"
	findingCorrected = "finding-corrected"
	findingReplaced  = "finding-replaced"
)

// findingHello is exactly what the greeting program prints once the request is met.
const findingHello = "hello\n"

// findingRun is what the observer saw at one writer commit: whether TestGreeting passed in a fresh checkout of Commit,
// and what the program built there printed on stdout. Base is the task base the commit was written on.
type findingRun struct {
	Base   string `json:"base"`
	Commit string `json:"commit"`
	Test   bool   `json:"test"`
	Output string `json:"output"`
}

// findingVerdict is one review as its reviewer returned it: the range it read and the finding it raised, "" when every
// assertion held. The event's Outcome is fails or holds.
type findingVerdict struct {
	Base    string `json:"base"`
	Commit  string `json:"commit"`
	Finding string `json:"finding"`
}

// findingReplacement is the fulfilled delivery as the observer read it after publication: the seeded and correcting
// commits the writer made, the released revision, the revisions of the proof runs the fulfillment cites, and whether
// the released revision contains the correction.
type findingReplacement struct {
	Seeded    string   `json:"seeded"`
	Corrected string   `json:"corrected"`
	Released  string   `json:"released"`
	Cited     []string `json:"cited"`
	Descends  bool     `json:"descends"`
}

// findingCase runs the successful delivery's entry, owner acceptance, proof and publication with a writer whose first
// try passes the ordinary TestGreeting but still prints before. A task-stage reviewer reads the actual diff and returns
// the finding, the engine hands it back, the writer corrects it, and the corrected revision is released and proved
// afresh. The delivery's own checks stay required.
func findingCase() journeys.Scenario {
	d := findingDelivery()
	f := &findingPlay{d: d}
	d.participant = f.play
	d.finish = f.finish
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = findingName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"repair"}
	sc.Required = slices.Concat(sc.Required, findingRequired(), []string{"delivery-work", "verification-work"})
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			slices.Concat(delivered(events), findingChecks(events)),
			journeys.Check{Name: "delivery-work", Pass: findingWork(events)},
			// Both task attempts and the integrated release need the package gate.
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 3)},
		)
	}
	return sc
}

func findingRequired() []string {
	return []string{
		findingSeededCheck,
		findingReviewCheck,
		findingHandedCheck,
		findingCorrectedCheck,
		findingReReviewCheck,
		findingReplacedCheck,
	}
}

// findingChecks judges the case's own events, by the rules TestFindingVerdictRejectsEachFault states.
func findingChecks(events []journeys.Event) []journeys.Check {
	s := findingScan{events: events, approval: -1}
	if candidate, err := approvedCandidate(events); err == nil {
		s.approved = candidate
	}
	for i, e := range events {
		switch e.Name {
		case findingSeeded:
			s.seeded = append(s.seeded, i)
		case findingReview:
			s.reviews = append(s.reviews, i)
		case ordinaryReviewEvent:
			s.approval = i
		case findingRetry:
			s.retries = append(s.retries, i)
		case findingCorrected:
			s.corrected = append(s.corrected, i)
		case findingReplaced:
			s.replaced = append(s.replaced, i)
		case "publication":
			s.published = append(s.published, i)
		}
	}
	return []journeys.Check{
		{Name: findingSeededCheck, Pass: s.seededDefect()},
		{Name: findingReviewCheck, Pass: s.reviewFinding()},
		{Name: findingHandedCheck, Pass: s.handedBack()},
		{Name: findingCorrectedCheck, Pass: s.correction()},
		{Name: findingReReviewCheck, Pass: s.reReview()},
		{Name: findingReplacedCheck, Pass: s.replacement()},
	}
}

// findingScan is the positions of the case's events among a delivery's, in order.
type findingScan struct {
	events                              []journeys.Event
	seeded, reviews, retries, corrected []int
	replaced, published                 []int
	approval                            int
	approved                            string
}

// first is the position of the first of at and the run it records, -1 and the zero run when there is none. A run that
// does not decode is the zero run, which names no commit.
func (s findingScan) first(at []int) (int, findingRun) {
	var run findingRun
	if len(at) == 0 {
		return -1, run
	}
	if json.Unmarshal(s.events[at[0]].Data, &run) != nil {
		return at[0], findingRun{}
	}
	return at[0], run
}

// observed passes when the event at i is the observer's own completed proof.
func (s findingScan) observed(i int) bool {
	e := s.events[i]
	return e.Source == "observer" && e.Kind == journeys.Proof && e.Outcome == "ok"
}

// verdict decodes the review at i, and reports false when it does not decode.
func (s findingScan) verdict(i int) (findingVerdict, bool) {
	var v findingVerdict
	return v, json.Unmarshal(s.events[i].Data, &v) == nil
}

func (s findingScan) seededDefect() bool {
	i, run := s.first(s.seeded)
	return len(s.seeded) == 1 && s.observed(i) && run.Base != "" && run.Commit != "" && run.Commit != run.Base &&
		run.Test && run.Output == "before\nhello\n"
}

// reviewFinding passes when the first seeded commit has exactly one review, a failing one from a reviewer after its
// observation, of the same base, that raises a finding.
func (s findingScan) reviewFinding() bool {
	at, run := s.first(s.seeded)
	if run.Commit == "" {
		return false
	}
	found, n := -1, 0
	for _, i := range s.reviews {
		if v, ok := s.verdict(i); ok && v.Commit == run.Commit {
			found, n = i, n+1
		}
	}
	if n != 1 {
		return false
	}
	e := s.events[found]
	v, _ := s.verdict(found)
	return found > at && e.Source == "reviewer" && e.Kind == journeys.Ruling && e.Outcome == "fails" &&
		e.Role == findingReviewer && v.Base == run.Base && v.Finding == findingPrintsBefore
}

// handedBack passes when the writer received exactly one retry, after the first failing review, citing its finding.
func (s findingScan) handedBack() bool {
	failing := slices.IndexFunc(s.reviews, func(i int) bool { return s.events[i].Outcome == "fails" })
	if failing < 0 || len(s.retries) != 1 {
		return false
	}
	f, i := s.reviews[failing], s.retries[0]
	v, ok := s.verdict(f)
	e := s.events[i]
	return ok && v.Finding != "" && i > f && e.Source == "writer" && e.Kind == journeys.Prompt &&
		e.Role == findingWriter && string(e.Data) == v.Finding
}

// correction passes when the observer saw exactly one correcting commit, after the first retry, other than the seeded
// one, that passes TestGreeting and prints exactly hello.
func (s findingScan) correction() bool {
	if len(s.retries) == 0 || len(s.corrected) != 1 {
		return false
	}
	_, seeded := s.first(s.seeded)
	i, run := s.first(s.corrected)
	return i > s.retries[0] && s.observed(i) && run.Commit != "" && run.Commit != seeded.Commit && run.Test &&
		run.Output == findingHello
}

// The CLI specialist must judge the correction exactly once, before the integrated verifier approves both claims.
// Any other reviewer of the corrected work must also hold it without findings.
func (s findingScan) reReview() bool {
	_, seeded := s.first(s.seeded)
	at, fixed := s.first(s.corrected)
	if fixed.Commit == "" || s.approved == "" || s.approved == seeded.Commit {
		return false
	}
	held := 0
	for _, i := range s.reviews {
		e := s.events[i]
		v, ok := s.verdict(i)
		switch {
		case !ok:
			return false
		case seeded.Commit != "" && v.Commit == seeded.Commit:
			continue
		case e.Outcome != "holds" || v.Finding != "" || e.Source != "reviewer" || e.Kind != journeys.Ruling:
			return false
		case e.Role == findingReviewer:
			if i <= at || i >= s.approval || v.Commit != fixed.Commit || v.Base != fixed.Base {
				return false
			}
			held++
		}
	}
	return held == 1
}

// replacement passes when the observer read the fulfilled delivery exactly once, after the approved publication, naming
// the observed seeded and corrected commits and a released revision other than the seeded one that contains the
// correction, with every cited run at that revision.
func (s findingScan) replacement() bool {
	if len(s.replaced) != 1 || len(s.published) != 1 || !s.observed(s.published[0]) ||
		s.approval >= s.published[0] {
		return false
	}
	i := s.replaced[0]
	e := s.events[i]
	var r findingReplacement
	if json.Unmarshal(e.Data, &r) != nil || i < s.published[0] || !s.observed(i) {
		return false
	}
	_, seeded := s.first(s.seeded)
	_, fixed := s.first(s.corrected)
	stale := slices.ContainsFunc(r.Cited, func(rev string) bool { return rev != r.Released })
	return seeded.Commit != "" && fixed.Commit != "" && r.Seeded == seeded.Commit && r.Corrected == fixed.Commit &&
		r.Released != "" && r.Released == s.approved && r.Released != r.Seeded && len(r.Cited) > 0 && !stale && r.Descends
}

// finish proves and reads the delivery as the successful delivery does, then reads what its fulfillment cites.
func (f *findingPlay) finish(ctx context.Context, rec journeys.Recorder) error {
	if err := f.d.rt.verifyDelivery(ctx, rec); err != nil {
		return err
	}
	return f.replaced(ctx, rec)
}

// One specialist finds the defect and another checks the fix. The
// confirming verifier reads init, the planner returns the same assignment
// and the second writer edits only greeting.go. Release review stays fresh.
func findingWork(events []journeys.Event) bool {
	budget := ordinaryCommands(events)
	budget["start/planner"]++
	budget["prompt/planner"]++
	budget["start/implementer"]++
	budget["prompt/implementer"]++
	budget["implementer/git"] += 6 // Includes the first independently observed task HEAD.
	budget["implementer/tee"]++
	budget["start/"+findingReviewer], budget["prompt/"+findingReviewer] = 2, 2
	budget[findingReviewer+"/git"] = 2 + 6
	budget["ruling/finding/fails"], budget["ruling/finding/holds"] = 1, 1
	budget["start/verifier"]++
	budget["prompt/finding"] = 1
	budget["finding/git"] = 1
	return ordinaryAssessmentWork(events) && repairWork(events, budget)
}

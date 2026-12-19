package suite

import (
	"encoding/json"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// Restart the controller and its node with the integrated verifier
// waiting on captured observations. It must judge each original
// observation after restart. No physical proof should run again.
const (
	restartName     = "delivery-proof-restart"
	restartSource   = "proofrestart"
	restartJudgment = "assessment"
	restartHeld     = "held"
)

// The checks of the case beside the delivery's own.
const (
	// restartHeldCheck holds when both release claims are held together on the original daemon.
	restartHeldCheck = "proof-held"
	// restartReplayedCheck holds when each held receiver and expectation is assessed twice, the second time
	// judged by another verifier process after a daemon exit and a later daemon ready.
	restartReplayedCheck = "proof-replayed"
	// restartCarriedCheck holds when that second assessment cites the observation the held one cited.
	restartCarriedCheck = "evidence-carried"
	// restartOnceCheck holds when the publication's traces show exactly the ordinary greeting's physical proof runs.
	restartOnceCheck = "proof-once"
	// restartFulfilledCheck holds when the Director reports fulfillment after the second assessment.
	restartFulfilledCheck = "fulfilled-after-restart"
)

// restartAssessed identifies one release assessment: its request record, the receiver it judges for and that receiver's
// task, empty for an ordinary integration or release receiver, the expectation it reviews and the observation it cites.
type restartAssessed struct {
	Request     string `json:"request"`
	Receiver    string `json:"receiver"`
	Phase       string `json:"phase"`
	Task        string `json:"task"`
	Candidate   string `json:"candidate"`
	Expectation string `json:"expectation"`
	Observation string `json:"observation"`
}

// complete reports whether every identity is named.
func (a restartAssessed) complete() bool {
	return a.Request != "" && a.Receiver != "" && a.Candidate != "" && a.Expectation != "" && a.Observation != ""
}

// sameClaim reports whether b judges the same receiver, candidate and expectation as a.
func (a restartAssessed) sameClaim(b restartAssessed) bool {
	return a.Receiver == b.Receiver && a.Candidate == b.Candidate && a.Expectation == b.Expectation
}

func proofRestartRequired() []string {
	return []string{
		restartHeldCheck, restartReplayedCheck, restartCarriedCheck, restartOnceCheck, restartFulfilledCheck,
	}
}

// Exercise the same interruption as the measured restart Journey. Keep its
// gate, command budget and Director checks, then bind every reviewed request
// and the final approval to the observations held across that interruption.
func proofRestartCase() journeys.Scenario {
	sc := ordinaryRestart()
	delivered := sc.Verdict
	sc.Name = restartName
	sc.Groups = []string{"proof", "recovery"}
	sc.Required = slices.Concat(sc.Required, proofRestartRequired())
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return slices.Concat(delivered(events), proofRestartChecks(events))
	}
	return countTests(sc, 3, 4)
}

// restartSeen is one assessment of a trace at its position. An assessment whose data does not decode names nothing.
type restartSeen struct {
	at int
	e  journeys.Event
	a  restartAssessed
}

// proofRestartChecks answers every check proofRestartRequired names, once each.
func proofRestartChecks(events []journeys.Event) []journeys.Check {
	var assessed, holds []restartSeen
	var ready, exit, fulfilled, approvals []int
	var counts released.Counts
	published := 0
	decoded := true
	for i, e := range events {
		switch {
		case e.Source == restartSource && e.Kind == journeys.Proof && e.Name == restartJudgment &&
			e.Role == "verifier":
			var a restartAssessed
			if json.Unmarshal(e.Data, &a) != nil {
				a = restartAssessed{}
			}
			s := restartSeen{at: i, e: e, a: a}
			assessed = append(assessed, s)
			if e.Outcome == restartHeld {
				holds = append(holds, s)
			}
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "ready":
			ready = append(ready, i)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "exit":
			exit = append(exit, i)
		case e.Name == ordinaryReviewEvent:
			approvals = append(approvals, i)
		case e.Source == "director" && e.Kind == journeys.Protocol && e.Name == "combined":
			fulfilled = append(fulfilled, i)
		case e.Source == "observer" && e.Name == "publication":
			published++
			decoded = decoded && e.Kind == journeys.Proof && e.Outcome == "ok" && json.Unmarshal(e.Data, &counts) == nil
		}
	}
	heldOK := len(holds) == 2 && len(ready) > 0 && ready[0] < holds[0].at &&
		(len(exit) == 0 || holds[1].at < exit[0]) && holds[0].e.Attempt == holds[1].e.Attempt &&
		holds[0].a.Receiver != holds[1].a.Receiver && holds[0].a.Request != holds[1].a.Request &&
		holds[0].a.Candidate == holds[1].a.Candidate &&
		holds[0].a.Observation != holds[1].a.Observation &&
		(holds[0].a.Phase == "check" && holds[1].a.Phase == "claim" ||
			holds[0].a.Phase == "claim" && holds[1].a.Phase == "check")
	replayed := len(assessed) == 4 && len(holds) == 2 && len(ready) == 2 &&
		assessed[2].e.Attempt == assessed[3].e.Attempt
	carried := len(holds) == 2
	done := len(holds) == 2 && len(approvals) == 1 && len(fulfilled) == 1 && approvals[0] < fulfilled[0]
	var review ordinaryReviewed
	if done {
		event := events[approvals[0]]
		candidate, err := approvedCandidate(events)
		done = err == nil && candidate == holds[0].a.Candidate && json.Unmarshal(event.Data, &review) == nil &&
			len(review.Observations) == 2
	}
	for _, held := range holds {
		heldOK = heldOK && held.a.complete() && held.e.Attempt != "" && held.a.Task == ""
		replay, ok := replayOf(held, assessed, ready, exit)
		replayed = replayed && ok
		carried = carried && replay.at > held.at && held.a.Observation != "" &&
			replay.a.Observation == held.a.Observation
		done = done && replay.at > held.at && replay.at < approvals[0] &&
			events[approvals[0]].Attempt == replay.e.Attempt &&
			slices.Contains(review.Observations, held.a.Observation)
	}
	// The replacement verifier refreshes one inventory per claim.
	// Neither release nor fulfillment needs another physical measurement.
	once := published == 1 && decoded &&
		counts == (released.Counts{Published: 1, Checked: 2, Discover: 22, Run: 4, Gates: 1})
	return []journeys.Check{
		{Name: restartHeldCheck, Pass: heldOK},
		{Name: restartReplayedCheck, Pass: replayed},
		{Name: restartCarriedCheck, Pass: carried},
		{Name: restartOnceCheck, Pass: once},
		{Name: restartFulfilledCheck, Pass: done},
	}
}

func replayOf(held restartSeen, assessed []restartSeen, ready, exit []int) (restartSeen, bool) {
	replay := restartSeen{at: -1}
	var same []restartSeen
	for _, s := range assessed {
		if held.a.sameClaim(s.a) {
			same = append(same, s)
			if replay.at < 0 && s.at > held.at {
				replay = s
			}
		}
	}
	restarted := slices.ContainsFunc(exit, func(x int) bool {
		return held.at < x && slices.ContainsFunc(ready, func(r int) bool { return x < r && r < replay.at })
	})
	return replay, len(same) == 2 && same[0].at == held.at && restarted &&
		replay.a.Request == held.a.Request && replay.a.Task == "" && replay.a.Phase == held.a.Phase &&
		replay.e.Outcome == "resumed" && replay.e.Attempt != "" && replay.e.Attempt != held.e.Attempt
}

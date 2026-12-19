package suite

import (
	"encoding/json"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// Restart the controller and its node with both integration verifiers
// waiting on captured observations. Each must judge its own original
// observation after restart. No physical proof should run again.
const (
	restartName     = "delivery-proof-restart"
	restartSource   = "proofrestart"
	restartJudgment = "assessment"
	restartHeld     = "held"
	restartJudged   = "judged"
)

// The checks of the case beside the delivery's own.
const (
	// restartHeldCheck holds when both integration verifiers are held on the original daemon.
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

// restartAssessed identifies one joint assessment: its request record, the receiver it judges for and that receiver's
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

func proofRestartCase() journeys.Scenario {
	d := newDelivery()
	r := &restartRun{d: d}
	d.participant = r.play
	d.finish = r.restart
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = restartName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"proof", "recovery"}
	sc.Required = append(slices.Concat(sc.Required, proofRestartRequired()), "restart-work")
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		// The held turns never read the evidence. Their replacements make the
		// usual reads. Only delivery-proposal takes a gate size snapshot.
		work := deliveryBudget()
		work["joint/verifier"] += 2
		work["start/verifier"] += 2
		work["prompt/verifier"] += 2
		delete(work, "judge/orrery")
		return append(slices.Concat(delivered(events), proofRestartChecks(events)),
			journeys.Check{Name: "restart-work", Pass: withinDeliveryBudget(events, work)})
	}
	return sc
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
	var ready, exit, fulfilled []int
	var counts released.Counts
	published := 0
	decoded := true
	for i, e := range events {
		switch {
		case e.Source == restartSource && e.Kind == journeys.Proof && e.Name == restartJudgment &&
			e.Phase == "end" && e.Role == "verifier":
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
		case e.Source == "director" && e.Name == "fulfilled":
			fulfilled = append(fulfilled, i)
		case e.Source == "observer" && e.Name == "publication":
			published++
			decoded = decoded && json.Unmarshal(e.Data, &counts) == nil
		}
	}
	heldOK := len(holds) == 2 && len(ready) > 0 && ready[0] < holds[0].at &&
		(len(exit) == 0 || holds[1].at < exit[0]) && holds[0].e.Attempt != holds[1].e.Attempt &&
		holds[0].a.Receiver != holds[1].a.Receiver && holds[0].a.Request != holds[1].a.Request &&
		holds[0].a.Candidate == holds[1].a.Candidate &&
		holds[0].a.Observation != holds[1].a.Observation &&
		(holds[0].a.Phase == "check" && holds[1].a.Phase == "claim" ||
			holds[0].a.Phase == "claim" && holds[1].a.Phase == "check")
	replayed := len(holds) > 0 && len(ready) == 2
	carried, done := len(holds) > 0, len(holds) > 0
	for _, held := range holds {
		heldOK = heldOK && held.a.complete() && held.e.Attempt != "" && held.a.Task == ""
		replay, ok := replayOf(held, assessed, ready, exit)
		replayed = replayed && ok
		carried = carried && replay.at > held.at && held.a.Observation != "" &&
			replay.a.Observation == held.a.Observation
		done = done && replay.at > held.at && slices.ContainsFunc(fulfilled, func(f int) bool { return f > replay.at })
	}
	// Each replacement verifier gets a fresh pre-model inventory.
	once := published == 1 && decoded &&
		counts == (released.Counts{Published: 1, Checked: 2, Discover: 65, Run: deliveryRuns, Gates: 1})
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
		replay.e.Outcome == restartJudged && replay.e.Attempt != "" && replay.e.Attempt != held.e.Attempt
}

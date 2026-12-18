package suite

import (
	"encoding/json"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// R9's blocked proof handed back to planning, on the delivery's own entry: the Director's proposal, the registered
// owner's Begin and the private publication, with every delivery assertion kept.
//
// The product's path: a proof run that settles with members unresolved calls runDriver.recover, which asks the
// verifier to choose resume, lost, cancel or replace. Cancel retires the run and, in the same store write,
// files one planner trigger proof-recovery/<work>/<generation> through insertTriggerOnce, so a repeat of the write
// adds nothing. A recovery that was asked and never committed is replayed by a controller restart: ResumeStartup
// drives every recoverable run again, which asks the same recovery request of a new verifier step.
//
// The case forces it through the plan alone (blockedproof_participant_test.go): the first plan's capture carries a go
// test flag the project's reviewed reporter refuses, so the red claim run reports its member UNAVAILABLE.
//
// The participants report what they saw as events of Source blockedSource, each with Phase end:
//
//	recovery-judgment  Ruling    Role verifier  Outcome held, or the action answered; Data blockedRuling
//	handoff            Protocol  Role planner   a planner turn carrying the recovery trigger; Data the proof attempt
//	recovery           Protocol  Role planner   the planner's scripted correction; Outcome ok or failed
//
// The fixture's daemon events (Source fixture, Kind Process, Name daemon) mark the restart, and the delivery's observer
// publication marks the release.
//
// The replan replaces the blocked attempt before the delivery's shared live inspection runs, so beside the delivery's
// inspection checks the case also requires inspectionStaleCheck (R7's stale handling): each inspection answers a
// receiver the delivery moved past, unavailable with no project data, beside the current comparisons. The case runs in
// the recovery pack as well as the repair pack for that reason.
const (
	blockedName       = "repair-blocked"
	blockedSource     = "blockedproof"
	blockedJudgment   = "recovery-judgment"
	blockedHandoff    = "handoff"
	blockedRecovery   = "recovery"
	blockedHeld       = "held"
	blockedCancel     = "cancel"
	blockedDaemonName = "daemon"
)

// The checks of the case beside the delivery's own.
const (
	// blockedCheck holds when the first recovery judgment names its request and attempt, is held, and is recorded
	// while the first daemon runs: after its ready and before any daemon exit.
	blockedCheck = "blocked"
	// blockedReplayedCheck holds when the first judgment's request is judged exactly twice, the second time after a
	// daemon exit and a later daemon ready, and answered cancel.
	blockedReplayedCheck = "recovery-replayed"
	// blockedHandoffCheck holds when exactly one planner handoff is recorded, after the last judgment of the first
	// request and before any planner recovery, naming the attempt of that judgment.
	blockedHandoffCheck = "handoff-once"
	// blockedRecoveredCheck holds when exactly one planner recovery is recorded, ok and after the last judgment of the
	// first request, the publication follows it and no recovery judgment does.
	blockedRecoveredCheck = "recovered"
)

// blockedRuling is the recovery request the verifier was asked: its record id and the proof attempt it judges.
type blockedRuling struct {
	Request string `json:"request"`
	Attempt string `json:"attempt"`
}

func blockedproofRequired() []string {
	return []string{blockedCheck, blockedReplayedCheck, blockedHandoffCheck, blockedRecoveredCheck}
}

func blockedproofCase() journeys.Scenario {
	d := newDelivery()
	b := &blockedRun{d: d}
	d.participant = b.play
	d.finish = b.restart
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = blockedName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"repair", "recovery"}
	sc.Required = slices.Concat(sc.Required, blockedproofRequired(), []string{inspectionStaleCheck})
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return slices.Concat(delivered(events), blockedproofChecks(events),
			[]journeys.Check{inspectionStaleChecked(events)})
	}
	return sc
}

// blockedJudged is one recovery judgment of a trace: its position, its outcome and the request it names. A ruling
// whose data does not decode names nothing.
type blockedJudged struct {
	at      int
	outcome string
	ruling  blockedRuling
}

// blockedproofChecks answers every check blockedproofRequired names, once each.
func blockedproofChecks(events []journeys.Event) []journeys.Check {
	var judged []blockedJudged
	var handoffs, recoveries []journeys.Event
	var handoffAt, recoveryAt, ready, exit, published []int
	for i, e := range events {
		ours := e.Source == blockedSource && e.Phase == "end"
		switch {
		case ours && e.Kind == journeys.Ruling && e.Name == blockedJudgment && e.Role == "verifier":
			var r blockedRuling
			if json.Unmarshal(e.Data, &r) != nil {
				r = blockedRuling{}
			}
			judged = append(judged, blockedJudged{at: i, outcome: e.Outcome, ruling: r})
		case ours && e.Kind == journeys.Protocol && e.Role == "planner" && e.Name == blockedHandoff:
			handoffs, handoffAt = append(handoffs, e), append(handoffAt, i)
		case ours && e.Kind == journeys.Protocol && e.Role == "planner" && e.Name == blockedRecovery:
			recoveries, recoveryAt = append(recoveries, e), append(recoveryAt, i)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "ready":
			ready = append(ready, i)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "exit":
			exit = append(exit, i)
		case e.Source == "observer" && e.Name == "publication":
			published = append(published, i)
		}
	}
	first := blockedJudged{at: -1}
	if len(judged) > 0 {
		first = judged[0]
	}
	// again holds the judgments of the first judgment's request, and last the latest of them.
	var again []blockedJudged
	for _, j := range judged {
		if first.ruling.Request != "" && j.ruling.Request == first.ruling.Request {
			again = append(again, j)
		}
	}
	last := blockedJudged{at: -1}
	if len(again) > 0 {
		last = again[len(again)-1]
	}
	held := first.at >= 0 && first.outcome == blockedHeld && first.ruling.Request != "" &&
		first.ruling.Attempt != "" && len(ready) > 0 && ready[0] < first.at && (len(exit) == 0 || first.at < exit[0])
	replayed := len(again) == 2 && again[1].outcome == blockedCancel && slices.ContainsFunc(exit, func(e int) bool {
		return slices.ContainsFunc(ready, func(r int) bool { return e < r && r < again[1].at })
	})
	handed := len(handoffs) == 1 && last.at >= 0 && last.ruling.Attempt != "" && handoffAt[0] > last.at &&
		string(handoffs[0].Data) == last.ruling.Attempt && !slices.ContainsFunc(recoveryAt, func(r int) bool {
		return r < handoffAt[0]
	})
	recovered := len(recoveries) == 1 && recoveries[0].Outcome == "ok" && last.at >= 0 && recoveryAt[0] > last.at &&
		slices.ContainsFunc(published, func(p int) bool { return p > recoveryAt[0] }) &&
		!slices.ContainsFunc(judged, func(j blockedJudged) bool { return j.at > recoveryAt[0] })
	return []journeys.Check{
		{Name: blockedCheck, Pass: held},
		{Name: blockedReplayedCheck, Pass: replayed},
		{Name: blockedHandoffCheck, Pass: handed},
		{Name: blockedRecoveredCheck, Pass: recovered},
	}
}

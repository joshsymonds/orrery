package suite

import (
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
// The participants report what they saw as events of Source blockedSource, each with Phase end:
//
//	recovery-judgment  Ruling    Role verifier  Outcome held, or the action answered; Data blockedRuling
//	handoff            Protocol  Role planner   a planner turn carrying the recovery trigger; Data the proof attempt
//	recovery           Protocol  Role planner   the planner's scripted correction; Outcome ok or failed
//
// The fixture's daemon events (Source fixture, Kind Process, Name daemon) mark the restart, and the delivery's observer
// publication marks the release.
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
	d.participant = d.standard
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = blockedName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"repair"}
	sc.Required = append(slices.Clone(sc.Required), blockedproofRequired()...)
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(delivered(events), blockedproofChecks(events)...)
	}
	return sc
}

// blockedproofChecks answers every check blockedproofRequired names, once each.
func blockedproofChecks(_ []journeys.Event) []journeys.Check {
	checks := make([]journeys.Check, 0, len(blockedproofRequired()))
	for _, name := range blockedproofRequired() {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}

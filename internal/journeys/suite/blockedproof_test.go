package suite

import (
	"encoding/json"
	"maps"
	"os"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// R9's blocked proof handed back to planning, on the delivery's own entry: the Director's proposal, the registered
// owner's Begin and the private publication, with every delivery assertion kept.
//
// The product's path: a proof run that settles with members unresolved calls runDriver.recover, which asks the
// verifier to choose resume, lost, cancel or replace. Cancel retires the run and, in the same store write,
// files one planner trigger proof-recovery/<work>/<generation> through insertTriggerOnce, so a repeat of the write
// adds nothing. A recovery that was asked and never committed is replayed by a controller restart: ResumeStartup
// drives every recoverable run again, rejoining the surviving verifier for the same request.
//
// The reviewed reporter requires a reference file missing from the first
// release. The planner resumes only after a neighboring commit supplies
// that input. The release must merge, gate and review the new candidate.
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
	// blockedReplayedCheck holds when the held verifier answers the replayed request once after a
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
	Candidate string `json:"candidate"`
	Request   string `json:"request"`
	Attempt   string `json:"attempt"`
}

func blockedproofRequired() []string {
	return []string{blockedCheck, blockedReplayedCheck, blockedHandoffCheck, blockedRecoveredCheck}
}

func blockedproofCase() journeys.Scenario {
	d := newDelivery()
	b := &blockedRun{d: d, restarted: make(chan struct{})}
	// Inspect the merged receiver beside the superseded one, after restart.
	d.inspected.Store(true)
	d.configure = func() error {
		if err := blockedProject(d.files); err != nil {
			return err
		}
		return os.Mkdir(mergeGateDir, 0700)
	}
	d.participant = b.play
	d.finish = b.restart
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = blockedName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"repair", "recovery"}
	sc.Required = slices.Concat(
		sc.Required,
		blockedproofRequired(),
		[]string{inspectionStaleCheck, "corrected-approval", "delivery-work", "verification-work"},
	)
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		_, err := blockedApproval(events)
		return slices.Concat(
			delivered(events),
			blockedproofChecks(events),
			[]journeys.Check{
				inspectionStaleChecked(events),
				{Name: "corrected-approval", Pass: err == nil},
				{Name: "delivery-work", Pass: blockedWork(events)},
				{Name: "verification-work", Pass: blockedProofWork(events)},
			},
		)
	}
	// The original claim lacks its reference. Only its sibling runs, followed by
	// two release measurements and two fulfillment measurements on the merge.
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 5, "gate": 2, "checkout": 1})
}

// blockedJudged is one recovery judgment of a trace: its position, its outcome and the request it names. A ruling
// whose data does not decode names nothing.
type blockedJudged struct {
	at       int
	outcome  string
	verifier string
	ruling   blockedRuling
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
			judged = append(judged, blockedJudged{at: i, outcome: e.Outcome, verifier: e.Attempt, ruling: r})
		case ours && e.Kind == journeys.Protocol && e.Role == "planner" && e.Name == blockedHandoff:
			handoffs, handoffAt = append(handoffs, e), append(handoffAt, i)
		case ours && e.Kind == journeys.Protocol && e.Role == "planner" && e.Name == blockedRecovery:
			recoveries, recoveryAt = append(recoveries, e), append(recoveryAt, i)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "ready":
			ready = append(ready, i)
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName && e.Phase == "exit":
			exit = append(exit, i)
		case e.Source == "observer" && e.Kind == journeys.Proof && e.Name == "publication" && e.Outcome == "ok":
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
	replayed := len(again) == 2 && first.verifier != "" && first.verifier == again[1].verifier &&
		again[1].outcome == blockedCancel &&
		(first.ruling.Attempt == "" || first.ruling == again[1].ruling) &&
		slices.ContainsFunc(exit, func(e int) bool {
			return slices.ContainsFunc(ready, func(r int) bool { return e < r && r < again[1].at })
		})
	handed := len(handoffs) == 1 && last.at >= 0 && last.ruling.Attempt != "" && handoffAt[0] > last.at &&
		handoffs[0].Outcome == "ok" && string(handoffs[0].Data) == last.ruling.Attempt && !slices.ContainsFunc(recoveryAt, func(r int) bool {
		return r < handoffAt[0]
	})
	recovered := len(recoveries) == 1 && recoveries[0].Outcome == "ok" &&
		string(recoveries[0].Data) == last.ruling.Attempt &&
		last.at >= 0 &&
		recoveryAt[0] > last.at &&
		slices.ContainsFunc(published, func(p int) bool { return p > recoveryAt[0] }) &&
		!slices.ContainsFunc(judged, func(j blockedJudged) bool { return j.at > recoveryAt[0] })
	return []journeys.Check{
		{Name: blockedCheck, Pass: held},
		{Name: blockedReplayedCheck, Pass: replayed},
		{Name: blockedHandoffCheck, Pass: handed},
		{Name: blockedRecoveredCheck, Pass: recovered},
	}
}

// One recovery turn survives the restart and cancels a single request. Only the
// named test has an observation on the first candidate. The merge requires
// a new gate and a full review. Handoff and pause can share one planner turn.
func blockedWork(events []journeys.Event) bool {
	budget := moveCommands(events, false, 1)
	budget["start/verifier"]++
	budget["prompt/recovery"] = 1
	budget["ruling/recovery/held"], budget["ruling/recovery/cancel"] = 1, 1
	budget["verifier/orrery"] = 8 + 17
	budget["prompt/director"] += 2
	var handoff, resume string
	for _, e := range events {
		if e.Source != blockedSource {
			continue
		}
		switch e.Name {
		case blockedHandoff:
			handoff = e.Attempt
		case blockedRecovery:
			resume = e.Attempt
		}
	}
	if handoff == "" || resume == "" {
		return false
	}
	budget["start/planner"]++
	budget["prompt/planner"]++
	if handoff != resume {
		budget["start/planner"]++
		budget["prompt/planner"]++
	}
	return ordinaryAssessmentWork(events) && repairWork(events, budget)
}

// The interrupted review rechecks the named test once after restart.
// The unavailable claim still ran its reporter, but launched no Go test.
func blockedProofWork(events []journeys.Event) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	discoveries, runs := map[string]int{}, map[string]int{}
	for _, l := range gateEvery(launches, gateProofScript, "") {
		switch l.Action {
		case gateDiscover:
			discoveries[l.Recipe]++
		case gateRun:
			runs[l.Recipe]++
		default:
			return false
		}
	}
	if !maps.Equal(discoveries, map[string]int{"greeting": 9, "claims": 9}) ||
		!maps.Equal(runs, map[string]int{"greeting": 3, "claims": 3}) {
		return false
	}
	seen := false
	for _, e := range events {
		if e.Name != "publication" {
			continue
		}
		var c released.Counts
		if seen || e.Source != "observer" || e.Kind != journeys.Proof || e.Outcome != "ok" ||
			json.Unmarshal(e.Data, &c) != nil ||
			c != (released.Counts{Published: 1, Checked: 2, Discover: 18, Run: 6, Gates: 2}) {
			return false
		}
		seen = true
	}
	return seen
}

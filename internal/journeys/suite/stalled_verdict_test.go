package suite

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

var stalledReceipt = regexp.MustCompile(`exited 1 at ([0-9a-f]{40}) \(check ([0-9a-f]{32})\)`)

// stalledView joins what the owner, Git and the Planner could each see at the
// recovery decision. The brief is the prompt the Planner actually received.
type stalledView struct {
	tasks  map[string]*v1.EpicBuildTask
	holds  []string
	branch stalledBranch
	brief  string
}

func readStalled(events []journeys.Event) (stalledView, bool) {
	end := jointOne(events, jointNamed("stalled-recovery"))
	if end < 0 || events[end].Source != "observer" || events[end].Role != "planner" || events[end].Attempt == "" {
		return stalledView{}, false
	}
	start := jointOne(events, func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "planner" &&
			e.Attempt == events[end].Attempt
	})
	if start < 0 || start > end {
		return stalledView{}, false
	}
	facts := map[string][]byte{}
	for name, source := range map[string]string{
		"stalled-tasks": "owner", "stalled-waits": "owner", "stalled-branch": "observer",
	} {
		i := jointOne(events, jointNamed(name))
		if i < start || i > end || events[i].Source != source {
			return stalledView{}, false
		}
		facts[name] = events[i].Data
	}
	var resp v1.EpicsGetResponse
	v := stalledView{tasks: map[string]*v1.EpicBuildTask{}, brief: string(events[start].Data)}
	if proto.Unmarshal(facts["stalled-tasks"], &resp) != nil ||
		json.Unmarshal(facts["stalled-branch"], &v.branch) != nil {
		return stalledView{}, false
	}
	for _, task := range resp.GetBuildTasks() {
		v.tasks[task.GetId()] = task
	}
	v.holds = stalledHolds(string(facts["stalled-waits"]))
	return v, len(resp.GetBuildTasks()) == 6 && len(v.tasks) == 6
}

// stalledHolds returns the live task waits, from the owner's delivery view or
// from the same section of a brief.
func stalledHolds(text string) []string {
	_, rest, ok := strings.Cut("\n"+text, "\nTask holds: ")
	if !ok || strings.Contains(rest, "\nTask holds: ") {
		return nil
	}
	line, _, _ := strings.Cut(rest, "\n")
	return strings.Split(line, " / ")
}

// The poor split leaves both consumers waiting for accounting alone. Weekly
// is absent because its only prerequisite is integrated.
func (w *stalled) stalledBlocked(holds []string) bool {
	if w.reportVariant == detourStalledAll {
		return slices.Equal(holds, []string{"T2 depends_on T6", "T3 depends_on T6", "T4 depends_on T6", "T6 parked"})
	}
	return slices.Equal(holds, []string{"T2 depends_on T6", "T4 depends_on T6", "T6 parked"})
}

func briefSection(brief, name string) string {
	_, rest, _ := strings.Cut(brief, "\n## "+name+"\n")
	body, _, _ := strings.Cut(rest, "\n## ")
	return body
}

// repairHistory is the T6 entry of the brief's task list.
func (v stalledView) repairHistory() string {
	_, body, _ := strings.Cut("\n"+briefSection(v.brief, "Tasks"), "\n- T6 ")
	return body
}

// failures maps each failed accounting commit to its distinct receipts.
func (v stalledView) failures() map[string]map[string]bool {
	got := map[string]map[string]bool{}
	for _, m := range stalledReceipt.FindAllStringSubmatch(v.repairHistory(), -1) {
		if got[m[1]] == nil {
			got[m[1]] = map[string]bool{}
		}
		got[m[1]][m[2]] = true
	}
	return got
}

// unchanged holds for the files which still have their original stubs.
func (w *stalled) unchanged(b stalledBranch, ids ...string) bool {
	for _, r := range w.assignments() {
		if slices.Contains(ids, r.id) && b.Files[r.id] != "package main\n\n"+r.base+"\n" {
			return false
		}
	}
	return len(b.Files) == 5
}

// Compare the branch with the weekly writer's base or, when even weekly
// cannot start, the observed renderer merge.
func (w *stalled) rendererIntegrated(events []journeys.Event, v stalledView) bool {
	renderer := w.assignments()[3]
	if v.tasks["T5"].GetStatus() != "done" || v.tasks["T5"].GetPlace() != "integrated" ||
		v.branch.Files["T5"] != "package main\n\n"+renderer.source+"\n" || v.branch.Revision == "" {
		return false
	}
	if w.reportVariant == detourStalledAll {
		return reportOrder(events, "written-T5", "renderer-landed", "written-T6", "stalled-recovery") &&
			v.branch.Revision == movedHead(events, "renderer-landed")
	}
	return reportOrder(events, "written-T5", "base-T3", "writing-T3", "stalled-recovery") &&
		v.tasks["T3"].GetPlace() == "implement" && v.branch.Revision == movedHead(events, "writing-T3")
}

func (w *stalled) stalledConsumers(events []journeys.Event, v stalledView) bool {
	ids := []string{"T2", "T4"}
	if w.reportVariant == detourStalledAll {
		ids = append(ids, "T3")
	}
	for _, id := range ids {
		task := v.tasks[id]
		if task.GetStatus() != "open" || task.GetPlace() != "planned" || task.GetStage() != "" ||
			task.Red != nil || task.Green != nil ||
			slices.ContainsFunc(events, func(e journeys.Event) bool {
				return e.Name == "base-"+id || e.Name == "writing-"+id || e.Name == "written-"+id
			}) {
			return false
		}
	}
	return w.stalledBlocked(v.holds)
}

func (w *stalled) accountingFailed(events []journeys.Event, v stalledView) bool {
	landed := "writing-T3"
	if w.reportVariant == detourStalledAll {
		landed = "renderer-landed"
	}
	return reportOrder(
		events, "red-T6", landed, "written-T6", correctedRepair, "repair-handed-back", "stalled-recovery",
	) &&
		movedHead(events, "written-T6") != "" && v.tasks["T6"].GetStatus() == "open" &&
		v.tasks["T6"].GetTone() == "mine" && w.unchanged(v.branch, "T6")
}

// The failed measurement of the first repair starts its Engineer again, with
// no model between. The correction is a new commit on the integrated renderer.
func directCorrection(events []journeys.Event, v stalledView) bool {
	if !reportOrder(
		events, "written-T6", "correction-base", "correction-red", "correction-cause", correctedRepair,
		"repair-handed-back", "stalled-recovery",
	) {
		return false
	}
	first, next := jointOne(events, jointNamed("written-T6")), jointOne(events, jointNamed(correctedRepair))
	red := events[jointOne(events, jointNamed("correction-red"))]
	cause := events[jointOne(events, jointNamed("correction-cause"))]
	failed, head := movedHead(events, "written-T6"), movedHead(events, correctedRepair)
	if events[next].Role != "implementer" || events[next].Attempt == "" ||
		events[next].Attempt == events[first].Attempt || failed == "" || head == "" || head == failed ||
		len(red.Data) != 32 || movedHead(events, "correction-base") != v.branch.Revision ||
		!v.failures()[failed][string(cause.Data)] {
		return false
	}
	return !slices.ContainsFunc(events[first:next], func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Process && e.Name == "model" && e.Role != "implementer"
	})
}

func (w *stalled) undelivered(events []journeys.Event, v stalledView) bool {
	if !reportOrder(events, "stalled-branch", observedReport, "stalled-unpublished", "stalled-recovery") {
		return false
	}
	e := events[jointOne(events, jointNamed(observedReport))]
	return e.Source == "observer" && e.Kind == journeys.Proof && e.Outcome == "neither" &&
		string(e.Data) == v.branch.Revision && w.unchanged(v.branch, "T2", "T3", "T4") &&
		!slices.ContainsFunc(events, jointNamed("publication"))
}

// The brief must give each repair's own failing assertion beside its receipt,
// and the ruling's diagnosis.
func stalledCause(events []journeys.Event, v stalledView) bool {
	history := v.repairHistory()
	runs := stalledReceipt.FindAllStringSubmatchIndex(history, -1)
	for i, name := range []string{"written-T6", correctedRepair} {
		shown := false
		for j, m := range runs {
			end := len(history)
			if j+1 < len(runs) {
				end = runs[j+1][0]
			}
			shown = shown || history[m[2]:m[3]] == movedHead(events, name) &&
				strings.Contains(history[m[1]:end], rejectedRepairs()[i].output)
		}
		if !shown {
			return false
		}
	}
	return strings.Contains(briefSection(v.brief, "Park chain T6"), stalledFailure)
}

// The brief must show the integrated renderer's passing result and a receipt
// for every failed accounting commit, none of them either baseline.
func stalledReceipts(events []journeys.Event, v stalledView) bool {
	commits := map[string]bool{}
	for _, e := range events {
		if e.Source == "observer" &&
			(e.Name == "written-T6" || e.Name == correctedRepair || strings.HasPrefix(e.Name, "returned-")) {
			commits[string(e.Data)] = true
		}
	}
	got := v.failures()
	red, moved := jointOne(events, jointNamed("red-T6")), jointOne(events, jointNamed("correction-red"))
	if red < 0 || moved < 0 || len(got) != len(commits) || len(got) == 0 {
		return false
	}
	for commit, receipts := range got {
		if !commits[commit] || receipts[string(events[red].Data)] || receipts[string(events[moved].Data)] {
			return false
		}
	}
	return strings.Contains(briefSection(v.brief, "Delivery progress"), "\nDone tasks with green receipts: exit 0 T5,")
}

// Establish that both retries returned the correction itself before comparing
// the receipts. Keep this result visible even when the execution count fails.
func sameRetryInputs(events []journeys.Event, v stalledView) bool {
	head, base := movedHead(events, correctedRepair), movedHead(events, "correction-base")
	if head == "" || head == movedHead(events, "written-T6") ||
		movedHead(events, "returned-1") != head || movedHead(events, "returned-2") != head ||
		base == "" || base != v.branch.Revision ||
		movedHead(events, "retry-base-1") != base || movedHead(events, "retry-base-2") != base ||
		!reportOrder(events, "correction-red", correctedRepair, "unchanged-retry-1", "retry-red-1", "returned-1",
			"unchanged-retry-2", "retry-red-2", "returned-2", "stalled-recovery") {
		return false
	}
	red := events[jointOne(events, jointNamed("correction-red"))]
	for _, name := range []string{"retry-red-1", "retry-red-2"} {
		e := events[jointOne(events, jointNamed(name))]
		if e.Source != "observer" || string(e.Data) != string(red.Data) {
			return false
		}
	}
	return red.Source == "observer" && len(red.Data) == 32
}

func unchangedWork(events []journeys.Event, v stalledView) bool {
	if !sameRetryInputs(events, v) {
		return false
	}
	got := v.failures()
	for _, receipts := range got {
		if len(receipts) != 1 {
			return false
		}
	}
	return len(got) == 2
}

// Count both scripted paths exactly, including T1's blocked writer, its ruling
// and accounting's correction. Count gates with go-test-invocations.
func (w *stalled) stalledWork(events []journeys.Event) bool {
	want := map[string]int{
		"start/director": 1, "prompt/director": 1, "director/orrery": 4, "director/tee": 1,
		"start/planner": 5, "prompt/planner": 5,
		"start/implementer": 5, "prompt/implementer": 5, "implementer/git": 17, "implementer/tee": 6,
		"planner/orrery": 6, "decision/planner": 2, "decision/orreryd": 3, "gate/gate-observation": 1,
	}
	if w.reportVariant == detourStalledAll {
		want["start/implementer"]--
		want["prompt/implementer"]--
		want["implementer/git"] -= 2 // No weekly checkout or ancestry check.
		want["planner/orrery"]--
	}
	if w.retry {
		// Each retry is one Planner decision and one ruling that starts it.
		for key, extra := range map[string]int{
			"start/planner": 4, "prompt/planner": 4, "start/implementer": 2, "prompt/implementer": 2,
			"implementer/git": 4, "decision/planner": 2, "decision/orreryd": 4,
		} {
			want[key] += extra
		}
	}
	got := map[string]int{}
	for _, e := range events {
		switch key := commissionKey(e); {
		case e.Source == "gate-observer" && e.Name == "package-gate":
		case key != "":
			got[key]++
		case e.Source == "owner" && e.Name == "planner-decision":
			got["decision/planner"]++
		case e.Source == "owner" && e.Name == "change-decision":
			got["decision/"+e.Outcome]++
		}
	}
	return repairAttempts(events) && commissionAttribution(events) && maps.Equal(got, want)
}

func (w *stalled) checkStalled(sc journeys.Scenario) journeys.Scenario {
	// The case ends before review, so there is no inspection or publication.
	ended := append(inspectionRequired(), "publication")
	sc.Required = append(
		slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(ended, s) }),
		"recovery-progress",
		"renderer-integrated",
		"daily-held",
		"accounting-failed",
		"direct-correction",
		"undelivered",
		"stalled-work",
		"brief-blocker",
		"brief-cause",
		"brief-receipts",
		"stall-admission",
	)
	// One gate per new commit and one for renderer integration. Accounting has
	// a baseline and a candidate for its first repair, and both again once the
	// correction moves onto the renderer.
	commands := map[string]int{
		"accounting-base": 1, "report-capture": 2, "weekly-capture": 1, "accounting-capture": 4,
		"gate": 4, "direct": 1,
	}
	if w.reportVariant == detourStalledAll {
		delete(commands, "weekly-capture")
		sc.Required = append(sc.Required, "split-no-credit")
	}
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		v, ok := readStalled(events)
		checks := append(
			slices.DeleteFunc(base(events), func(c journeys.Check) bool { return slices.Contains(ended, c.Name) }),
			journeys.Check{Name: "recovery-progress", Pass: blockageRecovered(events, "red-T6")},
			journeys.Check{Name: "renderer-integrated", Pass: ok && w.rendererIntegrated(events, v)},
			journeys.Check{Name: "daily-held", Pass: ok && w.stalledConsumers(events, v)},
			journeys.Check{Name: "accounting-failed", Pass: ok && w.accountingFailed(events, v)},
			journeys.Check{Name: "direct-correction", Pass: ok && directCorrection(events, v)},
			journeys.Check{Name: "undelivered", Pass: ok && w.undelivered(events, v)},
			journeys.Check{Name: "stalled-work", Pass: ok && w.stalledWork(events)},
			journeys.Check{
				Name: "brief-blocker",
				Pass: ok && w.stalledBlocked(stalledHolds(briefSection(v.brief, "Delivery progress"))),
			},
			journeys.Check{Name: "stall-admission", Pass: stalledGrants(events, len(commands))},
			journeys.Check{Name: "brief-cause", Pass: ok && stalledCause(events, v)},
			journeys.Check{Name: "brief-receipts", Pass: ok && stalledReceipts(events, v)},
		)
		if w.reportVariant == detourStalledAll {
			checks = append(checks,
				journeys.Check{Name: "split-no-credit", Pass: ok && splitWithoutCredit(events, v)},
			)
		}
		return checks
	}
	if w.retry {
		// Neither unchanged retry has anything new to gate or capture.
		name, verify := "unchanged-work", unchangedWork
		if w.remeasure {
			// The lead explicitly requested an independent sample at the returned commit.
			commands["accounting-capture"]++
			commands["gate"]++
			name, verify = "fresh-sample", freshSample
		}
		sc.Required = append(sc.Required, "retry-inputs", name)
		check := sc.Verdict
		sc.Verdict = func(events []journeys.Event) []journeys.Check {
			v, ok := readStalled(events)
			return append(check(events),
				journeys.Check{Name: "retry-inputs", Pass: ok && sameRetryInputs(events, v)},
				journeys.Check{Name: name, Pass: ok && verify(events, v)},
			)
		}
	}
	requireWardenWork(&sc)
	return countGoWork(sc, commands)
}

func stalledGrants(events []journeys.Event, want int) bool {
	got, ran := map[string]int{}, map[string]int{}
	for _, e := range events {
		if e.Source == "go-tests" && e.Kind == journeys.Command {
			ran[e.Name]++
		}
		if e.Name != "stall-grants" {
			continue
		}
		var sizes []gateSize
		if e.Source != "observer" || e.Outcome != "ok" || got[e.Phase] != 0 || json.Unmarshal(e.Data, &sizes) != nil ||
			len(sizes) == 0 {
			return false
		}
		for _, s := range sizes {
			if !s.Granted || s.Ruled {
				return false
			}
		}
		got[e.Phase] = len(sizes)
	}
	return len(got) == want && maps.Equal(got, ran)
}

// A split has no delivery effect. The parent’s passing baseline must not
// substitute for either child's new, discriminating baseline.
func splitWithoutCredit(events []journeys.Event, v stalledView) bool {
	head := movedHead(events, "before-split")
	if head == "" || movedHead(events, "after-split") != head || movedHead(events, "base-T5") != head ||
		movedHead(events, "base-T6") != head ||
		v.tasks["T1"].GetStatus() != "split" || v.tasks["T1"].GetGreen() != nil ||
		!reportOrder(events, "before-split", "report-recovery", "red-T6", "after-split", "written-T5") ||
		!reportOrder(events, "report-recovery", "red-T5", "written-T5") {
		return false
	}
	ids := map[string]bool{}
	for _, name := range []string{"report-recovery", "red-T5", "red-T6"} {
		e := events[jointOne(events, jointNamed(name))]
		if e.Source != "observer" || len(e.Data) != 32 || ids[string(e.Data)] {
			return false
		}
		ids[string(e.Data)] = true
	}
	return true
}

func freshSample(events []journeys.Event, v stalledView) bool {
	if !sameRetryInputs(events, v) ||
		!reportOrder(events, "unchanged-retry-2", "sample-requested", "retry-red-2", "returned-2") {
		return false
	}
	failures := v.failures()
	first, again := failures[movedHead(events, "written-T6")], failures[movedHead(events, correctedRepair)]
	if len(first) != 1 || len(again) != 2 || len(failures) != 2 {
		return false
	}
	for id := range first {
		if again[id] {
			return false
		}
	}
	return true
}

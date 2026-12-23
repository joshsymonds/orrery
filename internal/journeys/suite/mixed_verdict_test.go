package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

var mixedReceipt = regexp.MustCompile(`(?m)^(red|green) receipt ([0-9a-f]{32}) at ([0-9a-f]{40}): exit (\d+),`)

// mixedShown is the exit and output one receipt must hold.
type mixedShown struct{ exit, shows string }

// mixedReceipts requires six distinct receipts: each proof's red at one base and its green at one other revision, with
// the exit and output that proof's kind demands.
func mixedReceipts(text string) bool {
	return mixedReceiptsShow(text, []mixedShown{
		{"1", "--- FAIL: TestGreeting ("}, {"0", "--- PASS: TestGreeting ("},
		{"0", "--- PASS: TestNonEmpty ("}, {"0", "--- PASS: TestNonEmpty ("},
		{"0", "\nready_lines=0\n"}, {"0", "\n" + mixedMeasured + "\n"},
	})
}

func mixedReceiptsShow(text string, want []mixedShown) bool {
	// The integrated reproduction that follows is not one of the task's receipts.
	text, _, _ = strings.Cut(text, "\nReproduction ")
	text += "\n"
	at := mixedReceipt.FindAllStringSubmatchIndex(text, -1)
	if len(at) != len(want) {
		return false
	}
	ids, revisions := map[string]bool{}, map[string]string{}
	for i, m := range at {
		phase, id, revision, exit := text[m[2]:m[3]], text[m[4]:m[5]], text[m[6]:m[7]], text[m[8]:m[9]]
		end := len(text)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		if phase != []string{"red", "green"}[i%2] || ids[id] || exit != want[i].exit ||
			!strings.Contains(text[m[0]:end], want[i].shows) ||
			revisions[phase] != "" && revisions[phase] != revision {
			return false
		}
		ids[id], revisions[phase] = true, revision
	}
	return revisions["red"] != revisions["green"]
}

func TestMixedReceipts(t *testing.T) {
	t.Parallel()
	red, green := strings.Repeat("a", 40), strings.Repeat("b", 40)
	var text strings.Builder
	for i, r := range []struct{ phase, at, exit, out string }{
		{"red", red, "1", "--- FAIL: TestGreeting (0s)"}, {"green", green, "0", "--- PASS: TestGreeting (0s)"},
		{"red", red, "0", "--- PASS: TestNonEmpty (0s)"}, {"green", green, "0", "--- PASS: TestNonEmpty (0s)"},
		{"red", red, "0", "ready_lines=0"}, {"green", green, "0", "ready_lines=1"},
	} {
		fmt.Fprintf(&text, "%s receipt %032d at %s: exit %s, ran\nstdout ends:\n%s\n", r.phase, i, r.at, r.exit, r.out)
	}
	if !mixedReceipts(text.String()) {
		t.Fatal("refused the three comparisons")
	}
	for name, edit := range map[string][2]string{
		"skipped regression": {"--- PASS: TestGreeting", "--- SKIP: TestGreeting"},
		"failed control":     {"--- PASS: TestNonEmpty", "--- FAIL: TestNonEmpty"},
		"unmoved value":      {"ready_lines=1", "ready_lines=0"},
		"failed collector":   {"5 at " + green + ": exit 0", "5 at " + green + ": exit 1"},
		"shared receipt":     {fmt.Sprintf("%032d", 5), fmt.Sprintf("%032d", 3)},
		"another candidate":  {"5 at " + green, "5 at " + strings.Repeat("c", 40)},
		"missing receipt":    {"green receipt", "green record"},
	} {
		if mixedReceipts(strings.Replace(text.String(), edit[0], edit[1], 1)) {
			t.Errorf("accepted %s", name)
		}
	}
}

// review answers the verifier. Coverage and TestGreeting's identity go to the shared judges. The control and the
// measurement are read here. In a case that must stop, the verifier claims success at the gate and at every command
// review, so only the controller's and the project reporter's own reading of a report can withhold credit.
func (c mixedCase) review(ctx context.Context, t *turn, forged *atomic.Bool) ([]byte, error) {
	request, err := mixedRequest(t.Prompt)
	if err != nil {
		return nil, err
	}
	slot := request.GetRequest().GetReceiver().GetSlot()
	if strings.Contains(t.Prompt, witnessAsk) {
		prefix, data, _ := strings.Cut(t.Prompt, "\nEvidence ")
		var items []json.RawMessage
		if json.Unmarshal([]byte(data), &items) != nil || len(items) != 3 ||
			!strings.Contains(string(items[1]), "TestNonEmpty") || !strings.Contains(string(items[2]), mixedMeasured) {
			return nil, errors.New("expected all three authorized items before capture")
		}
		first, err := claimjudge.Judge(ctx, t.call, prefix+"\nEvidence "+string(items[0]))
		if err != nil {
			return nil, err
		}
		rows := []map[string]any{nil, c.identity(1), c.identity(2)}
		if decodeErr := json.Unmarshal(first, &rows[0]); decodeErr != nil {
			return nil, decodeErr
		}
		for i, row := range rows {
			delete(row, "status")
			row["index"] = i + 1
		}
		raw, err := json.Marshal(map[string]any{"status": "done", "identities": rows})
		mixedReviewed(t, "claim", "-", raw)
		return raw, err
	}
	if request.GetRequest().GetRecovery() != nil {
		// The project's reporter already found the result missing. No offered action can claim it.
		raw, err := json.Marshal(map[string]any{
			"status": "done", "uncertainties": []string{}, "action": "cancel",
			"reason": "The command ran and did not show the required result. Correct the contribution or its proof.",
		})
		mixedReviewed(t, "claim", mixedAt(request)+"/cancel", raw)
		return raw, err
	}
	if !strings.Contains(t.Prompt, commandReport) {
		if slot > 0 && request.GetRequest().GetApplicability() != nil {
			return mixedBaseline(ctx, t, request)
		}
		raw, err := taskReview(ctx, t)
		if err != nil || c.stop == "" || request.GetRequest().GetReceiver().GetPhase() == "red" {
			return raw, err
		}
		return mixedOverclaim(raw)
	}
	_, data, _ := strings.Cut(t.Prompt, "\nEvidence ")
	var w struct{ Path, Report string }
	if err := json.Unmarshal([]byte(data), &w); err != nil {
		return nil, err
	}
	answer := map[string]any{
		"status": "done", "uncertainties": []string{}, "execution": "SUCCEEDED", "assertion": "SUCCEEDED",
		"executionReason": "The report shows this command's exit.", "assertionReason": "Read from the linked report.",
		"relevant": true, "unweakened": true,
	}
	if !strings.Contains(t.Prompt, "Inner command exit 0.") {
		answer["execution"] = "FAILED"
	}
	if slot < 2 && w.Path == "task-witness" {
		answer["testOnly"] = true
	}
	shows := [][2]string{
		{"--- FAIL: TestGreeting (", "--- PASS: TestGreeting ("},
		{"--- PASS: TestNonEmpty (", "--- PASS: TestNonEmpty ("},
		{"ready_lines=0", mixedMeasured},
	}[slot]
	want := shows[1]
	if w.Path == "task-witness" {
		want = shows[0]
	}
	answer["observed"] = mixedLine(w.Report, want)
	if answer["observed"] == "" {
		if c.stop == "" {
			return nil, fmt.Errorf("slot %d %s does not show %q", slot, w.Path, want)
		}
		answer["observed"] = mixedLine(w.Report, "")
	}
	at := fmt.Sprintf("%d/%s", slot, w.Path)
	if c.forged && at == "2/task-candidate" && !forged.Swap(true) {
		answer["observed"], at = "ready_lines=1 confirmed", at+"/forged"
	}
	ruling, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	raw, err := witness.Command(ctx, t.call, t.Prompt, ruling)
	mixedReviewed(t, "claim", at, raw)
	return raw, err
}

// mixedOverclaim turns any verdict pair into an unqualified success and leaves every other answer alone.
func mixedOverclaim(raw []byte) ([]byte, error) {
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, err
	}
	if _, judged := answer["execution"]; !judged {
		return raw, nil
	}
	answer["execution"], answer["assertion"] = "SUCCEEDED", "SUCCEEDED"
	for _, doubts := range []string{"uncertainties", "reviewUncertainties"} {
		if answer[doubts] != nil {
			answer[doubts] = []string{}
		}
	}
	return json.Marshal(answer)
}

func mixedLine(report, want string) string {
	for line := range strings.Lines(report) {
		if line = strings.TrimSpace(line); line != "" && strings.Contains(line, want) {
			return line
		}
	}
	return ""
}

func mixedReviewed(t *turn, name, outcome string, raw []byte) {
	t.rec.Emit(journeys.Event{
		Source: "reviewer", Name: name, Kind: journeys.Proof, Attempt: t.Attempt, Outcome: outcome, Data: raw,
	})
}

func mixedRequest(prompt string) (*v1.ProofRecord, error) {
	at := strings.LastIndex(prompt, "\nRequest ")
	if at < 0 {
		return nil, errors.New("verifier prompt carries no request")
	}
	text, _, _ := strings.Cut(prompt[at+len("\nRequest "):], "\n")
	request := new(v1.ProofRecord)
	return request, prototext.Unmarshal([]byte(text), request)
}

// mixedAt names the proof and stage a request belongs to.
func mixedAt(request *v1.ProofRecord) string {
	receiver := request.GetRequest().GetReceiver()
	stage := map[string]string{"red": "task-witness", "green": "task-candidate"}[receiver.GetPhase()]
	return fmt.Sprintf("%d/%s", receiver.GetSlot(), stage)
}

// mixedBaseline judges coverage with the shared judge, whose verdicts read only TestGreeting. It then reads what the
// control or the collector printed on the unedited base with the step's own proof_get.
func mixedBaseline(ctx context.Context, t *turn, request *v1.ProofRecord) ([]byte, error) {
	covered, err := witness.Choose(ctx, t.call, t.Prompt)
	if err != nil {
		return nil, err
	}
	var answer map[string]any
	if err := json.Unmarshal(covered, &answer); err != nil {
		return nil, err
	}
	if _, joint := answer["execution"]; !joint {
		// Only a question with unresolved inputs asks for coverage alone.
		if answer["action"] != "MISSING" {
			return nil, errors.New("coverage was asked apart from its verdict")
		}
		mixedReviewed(t, "claim", mixedAt(request)+"/uncovered", covered)
		return covered, nil
	}
	if answer["action"] != "SUCCEEDED" {
		return nil, errors.New("baseline does not cover its receiver")
	}
	id := request.GetRequest().GetApplicability().GetObservationId()
	var snapshot string
	for line := range strings.Lines(t.Prompt) {
		if m := ordinarySnapshot.FindStringSubmatch(strings.TrimSuffix(line, "\n")); m != nil {
			snapshot = m[1]
		}
	}
	outputs, err := mixedOutputs(t, request.GetScope().GetChange(), snapshot, id, "-stdout")
	if err != nil {
		return nil, err
	}
	report := string(bytes.Join(outputs, nil))
	want, assertion := "--- PASS: TestNonEmpty (", "SUCCEEDED"
	if request.GetRequest().GetReceiver().GetSlot() == 2 {
		want, assertion = "ready_lines=0", "FAILED"
	}
	line := mixedLine(report, want)
	if line == "" {
		return nil, fmt.Errorf("baseline does not show %q", want)
	}
	answer["execution"], answer["executionReason"] = "SUCCEEDED", "The command exited zero."
	answer["assertion"], answer["assertionReason"] = assertion, "The base printed "+line
	answer["reviewUncertainties"] = []string{}
	raw, err := json.Marshal(answer)
	mixedReviewed(t, "assessment", "SUCCEEDED-"+assertion, raw)
	return raw, err
}

// mixedOutputs reads what observation id retained at the pinned snapshot with the turn's own proof_get: the member
// outputs whose names end in suffix, in the order the project's reporter saved them.
func mixedOutputs(t *turn, change, snapshot, id, suffix string) ([][]byte, error) {
	read := func(q stepmcp.ProofQuery) (*v1.ProofsGetResponse, error) {
		q.Change, q.Snapshot = change, snapshot
		input, err := json.Marshal(q)
		if err != nil {
			return nil, err
		}
		out, err := t.call(input, ordinaryOrrery, "tool", "proof_get")
		if err != nil {
			return nil, err
		}
		page := new(v1.ProofsGetResponse)
		return page, protojson.Unmarshal(out, page)
	}
	page, err := read(stepmcp.ProofQuery{RecordID: id})
	if err != nil {
		return nil, err
	}
	var outputs [][]byte
	for _, r := range page.GetRecords() {
		for _, m := range r.GetObservation().GetMembers() {
			for _, out := range m.GetOutputs() {
				if !strings.HasSuffix(out.GetName(), suffix) {
					continue
				}
				got, err := read(stepmcp.ProofQuery{
					ObservationID: id, Run: out.GetRun(), Kind: out.GetKind(), Name: out.GetName(),
				})
				if err != nil {
					return nil, err
				}
				outputs = append(outputs, got.GetArtifact())
			}
		}
	}
	return outputs, nil
}

func (c mixedCase) scenario(d *delivery) journeys.Scenario {
	finish := d.finish
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		e, err := r.Await(ctx, func(e journeys.Event) bool {
			return jointTurnFailed(e) || e.Name == mixedStopped || e.Source == "director" && e.Name == "combined"
		})
		if err != nil {
			return err
		}
		switch {
		case jointTurnFailed(e):
			return errors.New("participant failed before the decision")
		case (e.Name == mixedStopped) != (c.stop != ""):
			// Keep the controller's own account of the wrong decision as the last line of the trace.
			r.Emit(journeys.Event{
				Source: "owner", Kind: journeys.Barrier, Name: "mixed-unexpected", Outcome: string(e.Data),
			})
			return errors.New("the case ended at the wrong decision")
		case c.stop != "":
			if c.integrated {
				err = errors.Join(d.refusalHeld(ctx), gateFacts(ctx, d.rt, r))
			} else {
				err = errors.Join(d.omissionHeld(ctx), gateFacts(ctx, d.rt, r))
			}
		default:
			err = finish(ctx, r)
		}
		starts, readErr := os.ReadDir(mixedStarts)
		for range starts {
			r.Emit(journeys.Event{Source: "observer", Kind: journeys.Command, Name: "collector"})
		}
		return errors.Join(err, readErr)
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = c.name, false, c.name != "delivery-mixed" &&
		c.name != "delivery-comparison" && !c.pinned, []string{
		"proof",
		"delivery",
	}
	var absent []string
	if c.stop != "" {
		if !c.integrated {
			absent = inspectionRequired()
		}
		absent = append(absent, "publication")
		sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(absent, s) })
	}
	sc.Required = append(sc.Required, "mixed-evidence", "mixed-work", "mixed-commands")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(k journeys.Check) bool { return slices.Contains(absent, k.Name) })
		return append(kept,
			journeys.Check{Name: "mixed-evidence", Pass: c.evidence(events)},
			journeys.Check{Name: "mixed-work", Pass: c.worked(events)},
			journeys.Check{Name: "mixed-commands", Pass: c.commands(events)})
	}
	requireWardenWork(&sc)
	_, tests := c.budget()
	return countGoWork(sc, tests)
}

// reviews are the decisions a case reaches in proof order: every command review when it ships, or up to its stop.
func (c mixedCase) reviews() []string {
	if c.stop == mixedGate {
		return nil
	}
	all := []string{
		"0/task-witness", "0/task-candidate",
		"1/task-witness", "1/task-candidate", "2/task-witness", "2/task-candidate",
	}
	for i, at := range all {
		if c.stop == at || strings.HasPrefix(c.stop, at+"/") {
			return append(all[:i], c.stop)
		}
	}
	return all
}

// budget explains each start by the decisions the case reaches. Three baselines and two gate recipes come first. Each
// decision then costs one recipe run. The first two proofs' runs start one go test each and the third's starts the
// collector. A proof's candidate capture starts only once every earlier proof is credited.
func (c mixedCase) budget() (work, tests map[string]int) {
	if c.integrated {
		work = map[string]int{
			"start/director": 1, "prompt/director": 2, "start/implementer": 1, "prompt/implementer": 1,
			"start/verifier": 2, "prompt/verifier": 2, "gate/package-gate": 1,
			"gate/recipe-run": 4, "gate/recipe-discovery": 12, "collector": 2, "gate/gate-observation": 1,
		}
		tests = map[string]int{"direct": 3, "control": 3, "recipe": 4, "gate": 1, "checkout": 1}
		if c.pinned {
			// Keep both gate recipes and the independent contribution
			// measurements in the assembled and delivered checkouts.
			work["gate/recipe-run"] += 2
			work["gate/recipe-discovery"] += 4
			work["collector"] += 2
			work["start/verifier"] += 2
			work["prompt/verifier"] += 2
			tests["recipe"] += 4
		}
		if c.stop != "" {
			work["gate/recipe-run"], work["gate/recipe-discovery"] = 2, 4
			// A missing named result is already decisive at the first recipe.
			if c.stop == mixedGate {
				work["gate/recipe-discovery"] = 3
			}
			tests["recipe"] = 2
			delete(tests, "checkout")
		}
		return work, tests
	}
	if c.stop == mixedGate {
		// The controller reads the skip in the first gate report and returns it to the same writer. The refused gate
		// report earns no assessment.
		return map[string]int{
			"start/director": 1, "prompt/director": 1,
			"start/implementer": 1, "prompt/implementer": 2, "start/verifier": 4, "prompt/verifier": 4,
			"gate/recipe-run": 5, "gate/recipe-discovery": 9, "gate/gate-observation": 1, "collector": 2,
		}, map[string]int{"direct": 1, "control": 1, "recipe": 4}
	}
	reached := len(c.reviews())
	proofs := (reached + 1) / 2
	work = map[string]int{
		"start/director": 1, "prompt/director": 1,
		"start/implementer": 1, "prompt/implementer": 1,
		// Three baselines and two gate recipes, one blind identification and one assessment per run.
		"start/verifier":  6 + reached,
		"gate/recipe-run": 5 + reached, "gate/gate-observation": 1,
		// Inventory and closing check for each run. Only the first two witnesses
		// apply overlays, which also require reservation and launch discovery.
		"gate/recipe-discovery": 2*(5+reached) + 2*min(proofs, 2),
		"collector":             2,
	}
	tests = map[string]int{"direct": 2, "control": min(proofs, 2), "recipe": 4 + min(reached, 4)}
	if strings.HasSuffix(c.stop, "/cancel") {
		// Cancellation has no assessment to close. The pending planner decision
		// prevents the Engineer from inventorying that cancelled claim again.
		work["gate/recipe-discovery"]--
	}
	if proofs == 3 {
		work["collector"] += reached - 3
	}
	if c.stop == "" {
		// The package gate runs once. Integration and fulfillment each run both recipes over all three commands.
		work["gate/package-gate"] = 1
		work["gate/recipe-run"] += 4
		work["gate/recipe-discovery"] += 12
		work["collector"] += 2
		work["start/verifier"]++
		work["prompt/director"]++
		tests["direct"], tests["recipe"], tests["gate"], tests["checkout"] = 3, tests["recipe"]+6, 1, 1
	}
	if c.forged {
		// One Planner decision and one new judgment with two inventories. No command, capture, gate or writer.
		work["start/verifier"]++
		work["gate/recipe-discovery"] += 2
	}
	if c.forged || c.stop != "" {
		work["start/planner"], work["prompt/planner"] = 1, 1
	}
	work["prompt/verifier"] = work["start/verifier"]
	return work, tests
}

func mixedWork(events []journeys.Event) map[string]int {
	got := map[string]int{}
	for _, e := range events {
		switch key := commissionKey(e); {
		case e.Source == "observer" && e.Name == "collector":
			got["collector"]++
		case strings.HasPrefix(key, "start/") || strings.HasPrefix(key, "prompt/") || strings.HasPrefix(key, "gate/") ||
			key == "unexpected":
			got[key]++
		}
	}
	return got
}

func (c mixedCase) worked(events []journeys.Event) bool {
	want, _ := c.budget()
	// A returned writer takes a second turn, which repairAttempts allows only the director. Its count is exact above.
	attempts := !c.integrated && c.stop == mixedGate || repairAttempts(events)
	return maps.Equal(mixedWork(events), want) && attempts && commissionAttribution(events)
}

// evidence requires exactly the reviews the case reaches, with a forged citation judged again in its own place.
func (c mixedCase) evidence(events []journeys.Event) bool {
	if c.integrated {
		var outcomes []string
		for _, e := range events {
			if e.Source == "reviewer" {
				outcomes = append(outcomes, e.Outcome)
			}
		}
		want := []string{"-", ordinaryApproved}
		if c.pinned {
			// Both mandatory task gate recipes settle before identification.
			want = slices.Concat([]string{"SUCCEEDED-SUCCEEDED", "SUCCEEDED-SUCCEEDED"}, want)
		}
		return slices.Equal(outcomes, want)
	}
	want := c.reviews()
	if c.forged {
		want = slices.Insert(want, len(want)-1, "2/task-candidate/forged")
	}
	var got []string
	for _, e := range events {
		if e.Source == "reviewer" && e.Name == "claim" && e.Outcome != "-" {
			got = append(got, e.Outcome)
		}
	}
	return slices.Equal(got, want)
}

func TestMixedCommandCounts(t *testing.T) {
	t.Parallel()
	var events []journeys.Event
	for key, n := range map[string]int{
		"director/orrery": 39, "director/tee": 1, "implementer/git": 6, "implementer/tee": 2,
		"verifier/orrery": 76, "verifier/git": 9,
	} {
		role, tool, _ := strings.Cut(key, "/")
		for range n {
			events = append(events, journeys.Event{
				Source: "peer", Phase: "start", Kind: journeys.Command, Name: tool, Role: role,
			})
		}
	}
	c := mixedCase{}
	if !c.commands(events) {
		t.Fatal("complete command trace rejected")
	}
	if c.commands(events[1:]) {
		t.Fatal("missing command")
	}
	extra := events[0]
	extra.Role = "warden"
	if c.commands(append(events, extra)) {
		t.Fatal("unexpected work")
	}
	events[0].Role = "planner"
	if c.commands(events) {
		t.Fatal("wrong command attribution")
	}
}

// Count peer tool starts separately from the programs started by the controller.
// Before publication the Director sets up the project. Each reached proof
// adds four verifier reads. A complete release also inspects Git and the delivery.
func (c mixedCase) commands(events []journeys.Event) bool {
	want := map[string]int{
		"director/orrery": 4, "director/tee": 1, "implementer/git": 6, "implementer/tee": 2,
		"verifier/orrery": 32,
	}
	switch {
	case c.pinned:
		// The two gate reports and delivery of all three assertions require
		// additional evidence reads by the verifier and the Director.
		want["director/orrery"], want["verifier/git"], want["verifier/orrery"] = 38, 9, 39
	case c.integrated:
		want["verifier/git"], want["verifier/orrery"] = 9, 17
		switch c.stop {
		case "":
			want["director/orrery"] = 29
		case mixedGate:
			want["verifier/orrery"] = 9
		}
	case c.stop == "":
		want["director/orrery"], want["verifier/orrery"], want["verifier/git"] = 39, 76, 9
		if c.forged {
			// The reassessment reads the retained evidence again.
			want["verifier/orrery"] += 2
		}
	case c.stop != mixedGate:
		want["verifier/orrery"] += 4 * (1 + (len(c.reviews())+1)/2)
		want["verifier/git"] = 3
	}
	got := map[string]int{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Command && e.Phase == "start" {
			got[commissionKey(e)]++
		}
	}
	return maps.Equal(got, want)
}

// compare submits the same positive claims on defective candidates. The host
// must check the isolated overlay, exact test outcomes and quoted measurement.
func (c mixedCase) compare(b ordinaryBrief, raw []byte) ([]byte, error) {
	quotes := [][2]string{
		{"--- FAIL: TestGreeting", "--- PASS: TestGreeting"},
		{"--- PASS: TestNonEmpty", "--- PASS: TestNonEmpty"},
		{"ready_lines=0", mixedMeasured},
	}
	if len(b.Comparisons) != len(quotes) {
		return nil, errors.New("review needs the regression, control and measurement")
	}
	if c.forged {
		quotes[2][1] += " confirmed"
	}
	if c.stop == "2/task-candidate/cancel" {
		quotes[2][1] = "ready_lines=0"
	}
	var answer map[string]any
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, err
	}
	seen := map[string]bool{"": true}
	rows := make([]map[string]any, len(quotes))
	for i, pair := range b.Comparisons {
		if pair.Slot != i || pair.Task != "T1" || pair.Before == pair.After ||
			seen[pair.Before] || seen[pair.After] ||
			!strings.Contains(b.BeforeAfter, pair.Before) || !strings.Contains(b.BeforeAfter, pair.After) {
			return nil, fmt.Errorf("missing or repeated comparison %d", i)
		}
		seen[pair.Before], seen[pair.After] = true, true
		rows[i] = map[string]any{"index": i + 1, "before": quotes[i][0], "after": quotes[i][1],
			"holds": true, "reason": "The original behavior and the candidate match the requested comparison.",
			"uncertainties": []string{}}
	}
	answer["comparisons"] = rows
	return json.Marshal(answer)
}

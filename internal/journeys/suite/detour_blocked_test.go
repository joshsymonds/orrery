package suite

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// The prerequisite's baseline passes, so its Engineer receives it. The
// committed test never repeats a delivery. No result of that capture can show
// either half of the assignment, and only the Planner can split a Task.
const (
	blockedTask    = "blocked-T1"
	blockageRuled  = "blocked-T1-ruled"
	blockageSplit  = "report-recovery"
	blockedReason  = "TestAccounting only sends one entry at a time. Its pass cannot show a redelivery being counted once or the renderer working. Split them so each has a test that fails first. Nothing was edited. Receipt "
	blockedFailure = "The Engineer found that the capture cannot demonstrate accounting or the renderer. The Task needs separate work with new evidence. Receipt "
)

// blockedTurn matches the two turns that carry the blockage to the Planner.
// The split ends them, so later rulings belong to each variant.
func (w *detour) blockedTurn(t *turn) bool {
	return t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T1 ") ||
		findingHeldTo(t, build.OrchestratorSchema) && !w.split.Load()
}

func (w *detour) playBlocked(t *turn) (string, error) {
	var err error
	if t.role == "implementer" {
		t.Structured, err = w.reportBlocked(t)
	} else {
		t.Structured, err = ruleBlocked(t)
	}
	return string(t.Structured), err
}

// passingBaseline reads the receipt of the Task's own capture. It must have
// passed at the Task base, with the named test shown in its output.
func passingBaseline(prompt string) (ordinaryWriterBrief, error) {
	const test = "TestAccounting"
	base, receipt := ordinaryTaskBase.FindStringSubmatch(prompt), ordinaryReceipt.FindStringSubmatch(prompt)
	capture := "\nCapture: /usr/bin/env go test -count=1 -v -run '^" + test + "$' . (limit 300s)\n"
	if base == nil || receipt == nil || receipt[2] != base[1] || receipt[3] != "0" ||
		!strings.Contains(prompt, capture+receipt[0]+"\n") {
		return ordinaryWriterBrief{}, errors.New("the brief carries no passing baseline at its base")
	}
	_, rest, _ := strings.Cut(prompt, receipt[0])
	stdout, ok := strings.CutPrefix(rest, "\nIts stdout ends:\n```\n")
	report, _, closed := strings.Cut(stdout, "\n```")
	if !ok || !closed || !strings.Contains("\n"+report, "\n--- PASS: "+test+" (") {
		return ordinaryWriterBrief{}, errors.New("the baseline does not show the accounting test passing")
	}
	return ordinaryWriterBrief{base: base[1], receipt: receipt[1]}, nil
}

// reportBlocked reads the test that passed before deciding what it proves.
func (w *detour) reportBlocked(t *turn) ([]byte, error) {
	brief, err := passingBaseline(t.Prompt)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base {
		return nil, errors.New("blocked writer checkout differs from its baseline")
	}
	source, err := fanoutGit(t, "show", "HEAD:accounting_test.go")
	if err != nil || source != strings.TrimSpace(w.files["accounting_test.go"]) {
		return nil, errors.New("the passing test is not the one the project committed")
	}
	moveFact(t, blockedTask, brief.receipt)
	return json.Marshal(map[string]string{"status": "blocked", "reason": blockedReason + brief.receipt})
}

// ruleBlocked hands the blockage to the Planner. Another writer would have the
// same Task and the same capture.
func ruleBlocked(t *turn) ([]byte, error) {
	receipt := detourReceipt(t.rec.Snapshot())
	if receipt == "" || !strings.Contains(t.Prompt, blockedReason+receipt) {
		return nil, errors.New("ruling without the Engineer's blockage")
	}
	moveFact(t, blockageRuled, receipt)
	return json.Marshal(map[string]string{
		"status":   "done",
		"decision": "fail",
		"failure":  blockedFailure + receipt,
		"reason":   "The capture passes at the base and cannot fail for this work. Splitting a Task is the Planner's decision.",
	})
}

// detourReceipt is the baseline the Engineer cited, empty until it has.
func detourReceipt(events []journeys.Event) string {
	if i := jointOne(events, jointNamed(blockedTask)); i >= 0 {
		return string(events[i].Data)
	}
	return ""
}

// blockageRecovered requires one receipt to pass from the Engineer through the
// ruling to the Planner in three separate turns, before the work in next.
func blockageRecovered(events []journeys.Event, next string) bool {
	if !reportOrder(events, blockedTask, blockageRuled, blockageSplit, next) {
		return false
	}
	receipt, attempts := detourReceipt(events), map[string]bool{}
	for _, step := range [][2]string{
		{blockedTask, "implementer"}, {blockageRuled, "planner"}, {blockageSplit, "planner"},
	} {
		e := events[jointOne(events, jointNamed(step[0]))]
		if e.Source != "observer" || e.Role != step[1] || e.Attempt == "" || attempts[e.Attempt] ||
			len(receipt) != 32 || string(e.Data) != receipt {
			return false
		}
		attempts[e.Attempt] = true
	}
	return true
}

func TestDeliveryBlockageEvidence(t *testing.T) {
	t.Parallel()
	fact := func(name, role string) journeys.Event {
		e := wakeFact(name, briefReceipt)
		e.Role, e.Attempt = role, name
		return e
	}
	trace := []journeys.Event{
		fact(blockedTask, "implementer"), fact(blockageRuled, "planner"), fact(blockageSplit, "planner"),
		wakeFact("red-T6", stalledRed),
	}
	if !blockageRecovered(trace, "red-T6") {
		t.Fatal("rejected a reported, ruled and split blockage")
	}
	for i, e := range trace {
		if blockageRecovered(slices.Delete(slices.Clone(trace), i, i+1), "red-T6") {
			t.Errorf("accepted missing %s", e.Name)
		}
	}
	for name, edit := range map[string]func([]journeys.Event){
		"another receipt":         func(es []journeys.Event) { es[2].Data = []byte(stalledRed) },
		"no receipt":              func(es []journeys.Event) { es[0].Data, es[1].Data, es[2].Data = nil, nil, nil },
		"split before the ruling": func(es []journeys.Event) { es[1], es[2] = es[2], es[1] },
		"split after the work":    func(es []journeys.Event) { es[2], es[3] = es[3], es[2] },
		"planner reported it":     func(es []journeys.Event) { es[0].Role = "planner" },
		"one turn did both":       func(es []journeys.Event) { es[2].Attempt = es[1].Attempt },
	} {
		events := slices.Clone(trace)
		edit(events)
		if blockageRecovered(events, "red-T6") {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryBlockageNeedsPassingBaseline(t *testing.T) {
	t.Parallel()
	valid := strings.ReplaceAll(
		briefAt(briefBase, "0", "--- PASS: TestGreeting (0.00s)\nPASS"), workflow.TestName, "TestAccounting",
	)
	brief, err := passingBaseline(valid)
	if err != nil || brief != (ordinaryWriterBrief{base: briefBase, receipt: briefReceipt}) {
		t.Fatalf("baseline %+v: %v", brief, err)
	}
	for name, edit := range map[string][2]string{
		"failed":         {": exit 0", ": exit 1"},
		"timed out":      {": exit 0", ": timed out"},
		"another base":   {" at " + briefBase, " at " + briefOther},
		"no test ran":    {"--- PASS: TestAccounting", "testing: warning: no tests to run"},
		"another test":   {"--- PASS: TestAccounting", "--- PASS: TestReport"},
		"other capture":  {"-count=1 ", ""},
		"missing output": {"Its stdout ends:", "Its stderr ends:"},
	} {
		if _, err := passingBaseline(strings.Replace(valid, edit[0], edit[1], 1)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// The Planner must see the live waits and the receipt behind the park. A
// brief that lost either one cannot justify the split.
func TestDeliveryBlockageReachesPlanner(t *testing.T) {
	t.Parallel()
	valid := "\n## Tasks\n- T1 [open]\n\n## Delivery progress\n" +
		"Task holds: T1 parked / T2 depends_on T1 / T3 depends_on T1 / T4 depends_on T1\n" +
		"\n## Park chain T1\n" + blockedFailure + briefReceipt + "\n\n## Spent lines\nNone.\n"
	if !reportProgress(valid, briefReceipt) {
		t.Fatal("rejected the parked Task and its receipt")
	}
	for name, prompt := range map[string]string{
		"no progress":     strings.Replace(valid, "## Delivery progress", "## Other", 1),
		"hidden consumer": strings.Replace(valid, " / T4 depends_on T1", "", 1),
		"no park":         strings.Replace(valid, "## Park chain T1", "## Park chain T2", 1),
		"other receipt":   strings.Replace(valid, briefReceipt, stalledRed, 1),
	} {
		if reportProgress(prompt, briefReceipt) {
			t.Errorf("accepted %s", name)
		}
	}
	if reportProgress(valid, "") {
		t.Error("accepted a recovery nobody reported")
	}
}

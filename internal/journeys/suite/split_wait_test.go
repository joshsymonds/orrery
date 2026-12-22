package suite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/planner"
)

// T2 assembles the table from two functions. Its prerequisite T1 only counts
// the available functions, and the count exits 0 whether or not they exist.
// The engineer cannot change that proof, so it returns blocked and the planner
// splits T1 into T3 and T4, whose captures fail until each function exists.
// Both real commits must be in the base of the first T2 writer.
func splitWaitCase() journeys.Scenario {
	d := newDelivery()
	d.prompt, d.propose = director.AudiencePrompt, director.ProposeAudiences
	d.files[workflow.GreetingFile] = project.Fixed
	d.files[fanoutPath] = fanoutTable()
	fanoutWitnesses(d.files)
	d.files["scripts/functions"] = `#!/usr/bin/env bash
set -euo pipefail
if (($#)); then
    grep -h -F -x "$1" greeting.go audience.go
else
    awk '/^func (formal|brief)\(/ {n++} END {print "functions=" n+0}' greeting.go audience.go
fi
`
	var split atomic.Bool
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		var err error
		switch {
		case findingHeldTo(t, build.OrchestratorSchema):
			return handOffBlocked(t, "split-ruled")
		case t.role == "planner" && !d.planned.Swap(true):
			t.Structured, err = splitPlan()
		case t.role == "planner" && !split.Swap(true):
			receipt := blockedReceipt(t.rec.Snapshot())
			if receipt == "" || !strings.Contains(t.Prompt, receipt) {
				return "", errors.New("planner woken without the engineer's baseline receipt")
			}
			moveFact(t, "split-requested", receipt)
			t.Structured, err = splitReturn()
		case t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T1 "):
			return splitBlocked(t)
		case t.role == "implementer":
			t.Structured, err = d.splitWriter(ctx, t)
		default:
			return d.standard(ctx, t)
		}
		return string(t.Structured), err
	}
	d.finish = func(ctx context.Context, r journeys.Recorder) error {
		if err := awaitOmission(ctx, r, "split-dependent"); err != nil {
			return err
		}
		return errors.Join(d.noPublication(ctx), d.measurementHistory(ctx, r), gateFacts(ctx, d.rt, r))
	}
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = "witness-split", false, true, []string{"repair"}
	ended := append(inspectionRequired(), "publication")
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return slices.Contains(ended, s) })
	sc.Required = append(sc.Required, "wait-for-descendants", "split-work")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		kept := slices.DeleteFunc(check(events), func(c journeys.Check) bool { return slices.Contains(ended, c.Name) })
		return append(kept, journeys.Check{Name: "wait-for-descendants", Pass: splitOrdered(events)},
			journeys.Check{Name: "split-work", Pass: measurementWork("witness-split", events)})
	}
	return sc
}

func splitPlan() ([]byte, error) {
	const why = "The table needs both audience functions to compile. Use the bounded writer for the short Go edits."
	parent := &planner.Task{
		Writer:       workflow.Writer,
		WriterReason: why,
		Title:        "Provide both functions",
		Deliverable:  "Define formal and brief.",
		Files:        []string{fanoutPath, workflow.GreetingFile},
		Requirements: []string{},
		Contributes:  []string{},
		TestChanges:  []string{},
		Gate:         workflow.Gate,
		Evidence:     splitEvidence("Both functions are available: functions=2"),
	}
	a := fanoutAudiences()[0]
	dependent := &planner.Task{
		Writer:       workflow.Writer,
		WriterReason: why,
		Title:        "Assemble audience table",
		Deliverable:  "Populate audiences using formal() and brief(). Preserve hello and include a CLI example.",
		Files:        fanoutFiles(),
		Requirements: []string{"R1"},
		Contributes:  []string{},
		TestChanges:  []string{workflow.TestFile, a.file},
		DependsOn:    []string{parent.Title},
		Gate:         workflow.Gate,
		Evidence:     fanoutItem(a.test, a.file),
	}
	const verification = `{"gates":[{"gate":"check","run":true,"reason":"Run all package tests."}],"reproductions":[{"requirement":"R1","run":true,"reason":"Preserve TestGreeting."}]}`
	return json.Marshal(
		map[string]any{
			"status":       "done",
			"outcome":      "complete",
			"tasks":        []*planner.Task{parent, dependent},
			"decisions":    []string{why},
			"questions":    []any{},
			"actions":      []any{},
			"verification": verification,
		},
	)
}

func splitEvidence(claim string, args ...string) evidence.Item {
	return evidence.Item{
		Kind:       evidence.KindCapture,
		Capture:    append([]string{"/usr/bin/env", "scripts/functions"}, args...),
		Limit:      60,
		Conclusion: claim,
		Judge:      workflow.Judge,
		Artifacts:  []string{},
		Supplied:   []string{},
	}
}

type splitFunction struct{ task, file, line string }

func splitFunctions() []splitFunction {
	return []splitFunction{
		{"T3", fanoutPath, `func formal() string { return "Good day" }`},
		{"T4", workflow.GreetingFile, `func brief() string { return "Hi" }`},
	}
}

func splitReturn() ([]byte, error) {
	const why = "The count measures both functions together. Each can land independently with its own witness."
	functions := splitFunctions()
	children := make([]map[string]any, 0, len(functions))
	for _, f := range functions {
		children = append(
			children,
			map[string]any{
				"title":         "Add " + f.task + " function",
				"deliverable":   f.line,
				"files":         []string{f.file},
				"test_changes":  []string{},
				"claims":        []string{},
				"contributes":   []string{},
				"gate":          "check",
				"writer":        workflow.Writer,
				"writer_reason": "A single function fits the bounded writer.",
				"evidence":      splitEvidence("Show "+f.line, f.line),
			},
		)
	}
	args, err := json.Marshal(map[string]any{"task": 1, "tasks": children})
	if err != nil {
		return nil, err
	}
	return json.Marshal(
		map[string]any{
			"status":    "done",
			"outcome":   "complete",
			"tasks":     []any{},
			"decisions": []string{why},
			"questions": []any{},
			"actions":   []map[string]string{{"kind": "split", "args": string(args), "reason": why}},
		},
	)
}

// splitBlocked is T1's engineer. Its receipt exits 0 with neither function
// present, so the planned capture would credit an empty commit.
func splitBlocked(t *turn) (string, error) {
	brief := readSatisfiedBrief(t.Prompt)
	if !brief.measuredBase("0") || brief.stdout != "functions=0" {
		return "", errors.New("missing the count of absent functions at the writer base")
	}
	return returnBlocked(t, brief, "scripts/functions exits 0 with functions=0, so this capture passes with either "+
		"function missing. The task's proof is not mine to change, and each function needs a check that fails without it.")
}

func (d *delivery) splitWriter(ctx context.Context, t *turn) ([]byte, error) {
	resp, err := d.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return nil, err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 4 || tasks[0].GetStatus() != "split" || tasks[1].GetId() != "T2" {
		return nil, errors.New("missing split")
	}
	brief := readSatisfiedBrief(t.Prompt)
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.Base || !brief.measuredBase("1") {
		return nil, errors.New("missing failed receipt at the writer base")
	}
	if strings.Contains(t.Prompt, "You implement task T2 ") {
		return splitDependent(t, resp.Msg, head)
	}
	if tasks[1].GetStage() != "" || tasks[1].GetPlace() != "planned" {
		return nil, errors.New("dependent did not wait")
	}
	for _, f := range splitFunctions() {
		if !strings.Contains(t.Prompt, "You implement task "+f.task+" ") {
			continue
		}
		moveFact(t, "waiting-"+f.task, "")
		if _, err := t.call([]byte("\n"+f.line+"\n"), "tee", "-a", "--", f.file); err != nil {
			return nil, err
		}
		if _, err := fanoutGit(t, "commit", "-qm", "Add audience function", "--", f.file); err != nil {
			return nil, err
		}
		commit, err := fanoutGit(t, "rev-parse", "HEAD")
		if err != nil {
			return nil, err
		}
		moveFact(t, "written-"+f.task, commit)
		return []byte(`{"status":"done"}`), nil
	}
	return nil, errors.New("unexpected writer")
}

func splitDependent(t *turn, snapshot *v1.EpicsGetResponse, head string) ([]byte, error) {
	tasks := snapshot.GetBuildTasks()
	if tasks[2].GetPlace() != "integrated" || tasks[3].GetPlace() != "integrated" ||
		!strings.Contains(t.Prompt, "--- FAIL: TestFormal") {
		return nil, errors.New("dependent started before both interfaces landed")
	}
	for _, f := range splitFunctions() {
		commit := movedHead(t.rec.Snapshot(), "written-"+f.task)
		if commit == "" {
			return nil, errors.New("missing prerequisite")
		}
		if _, err := fanoutGit(t, "merge-base", "--is-ancestor", commit, head); err != nil {
			return nil, err
		}
		src, err := fanoutGit(t, "show", head+":"+f.file)
		if err != nil || !strings.Contains(src, f.line) {
			return nil, errors.New("missing interface on dependent base")
		}
	}
	if err := recordSplitBatches(t.rec, snapshot.GetNodes()); err != nil {
		return nil, err
	}
	t.Hold = true
	t.afterHold = func() { moveFact(t, "split-dependent", head) }
	return nil, nil
}

func recordSplitBatches(r journeys.Recorder, nodes []*v1.EpicNode) error {
	for _, node := range nodes {
		if node.GetKind() != "integrate" || node.GetRevision() == "" {
			continue
		}
		if node.GetState() != "ended" || node.GetOutcome() != "passed" {
			return errors.New("dependent writer saw an unsuccessful integration")
		}
		r.Emit(journeys.Event{
			Source: "owner", Kind: journeys.Protocol, Name: "integration-batch",
			Data: []byte(node.GetRevision()),
		})
	}
	return nil
}

// splitOrdered holds when the split follows the engineer's blocked return and
// its ruling on one receipt, and the dependent waits for both descendants.
func splitOrdered(events []journeys.Event) bool {
	receipt := blockedReceipt(events)
	var markers []string
	for _, e := range events {
		if e.Name == "publication" || e.Name == ordinaryReviewEvent {
			return false
		}
		switch {
		case e.Source == satisfiedSource:
			var brief satisfiedBrief
			if json.Unmarshal(e.Data, &brief) != nil || brief.Receipt != receipt {
				return false
			}
			markers = append(markers, e.Name)
		case e.Source == "observer" && e.Name == "split-requested" && string(e.Data) != receipt:
			return false
		case e.Source == "observer" &&
			(strings.HasPrefix(e.Name, "waiting-T") || strings.HasPrefix(e.Name, "written-T") || strings.HasPrefix(e.Name, "split-")):
			markers = append(markers, e.Name)
		}
	}
	if receipt == "" || len(markers) != 8 {
		return false
	}
	slices.Sort(markers[3:7])
	return slices.Equal(markers, []string{
		satisfiedWriter, "split-ruled", "split-requested",
		"waiting-T3", "waiting-T4", "written-T3", "written-T4", "split-dependent",
	})
}

func TestSplitWaitJourney(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-witness-split", true)
	if err != nil || len(cases) != 1 || cases[0].Smoke || !slices.Contains(cases[0].Required, "wait-for-descendants") {
		t.Fatalf("missing focused split wait case: %v", err)
	}
}

// Each writer runs its own check. The Done gate runs once per accepted
// batch, whether the two tasks finished together or in separate passes.
// Count those revisions independently of the physical script launches.
func splitGateCount(events []journeys.Event, gates int) bool {
	batches := map[string]bool{}
	for _, e := range events {
		if e.Source != "owner" || e.Kind != journeys.Protocol || e.Name != "integration-batch" {
			continue
		}
		if !findingCommitID.Match(e.Data) || batches[string(e.Data)] {
			return false
		}
		batches[string(e.Data)] = true
	}
	tasks := len(splitFunctions())
	return batches[movedHead(events, "split-dependent")] && len(batches) <= tasks && gates == tasks+len(batches)
}

func TestSplitGateCountsFollowAcceptedBatches(t *testing.T) {
	t.Parallel()
	first, combined := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		revisions []string
		gates     int
		want      bool
	}{
		{[]string{combined}, 3, true},
		{[]string{combined}, 4, false},
		{[]string{first, combined}, 4, true},
		{[]string{first, combined}, 3, false},
		{[]string{first, first}, 4, false},
		{[]string{first}, 3, false},
		{nil, 2, false},
	} {
		events := make([]journeys.Event, 0, len(tc.revisions)+1)
		for _, rev := range tc.revisions {
			events = append(events, journeys.Event{
				Source: "owner", Kind: journeys.Protocol, Name: "integration-batch", Data: []byte(rev),
			})
		}
		events = append(events, journeys.Event{
			Source: "observer", Kind: journeys.Proof, Name: "split-dependent", Outcome: "ok", Data: []byte(combined),
		})
		if got := splitGateCount(events, tc.gates); got != tc.want {
			t.Errorf("batches %v and %d gates: got %t, want %t", tc.revisions, tc.gates, got, tc.want)
		}
	}
}

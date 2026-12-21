package planner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestFreshPlannerRejectsAmbiguousArguments(t *testing.T) {
	t.Parallel()
	epic := selectionEpic()
	epic.Tasks = []store.ChangeTask{{Seq: 1, Status: taskOpen}}
	check := returnCheck(t.Context(), epic, store.Review{}, testResolver{}, false, nil)
	for _, tc := range []struct{ kind, args string }{
		{store.ActionRetryTask, `{"task":1,"task":2}`},
		{store.ActionRetryTask, `{"task":1,"files":[]}`},
		{store.ActionRetryTask, `{"task":1,"node":""}`},
		{store.ActionRetryEpic, `null`},
		{store.ActionRetryEpic, `{"task":0}`},
		{store.ActionChangeApproach, `{"task":1,"deliverable":"d","item":{}}`},
		{store.ActionChangeApproach, `{"task":1,"deliverable":"d","remove":null}`},
		{store.ActionWait, `{"for":"other","until":[{"epic":"x","task":0}]}`},
		{store.ActionWait, `{"for":"other","until":[{"Epic":"x"}]}`},
		{store.ActionWait, `{"for":"other","check":null}`},
		{store.ActionWait, `{"for":"other","until":[{"epic":"x","epic":"y"}]}`},
	} {
		if got := check(
			t.Context(),
			actionPlan(tc.kind, tc.args),
		); !strings.Contains(
			strings.Join(got, " "),
			"actions[0]",
		) {
			t.Errorf("%s %s accepted or missing action path: %v", tc.kind, tc.args, got)
		}
	}
	for _, raw := range []json.RawMessage{
		actionPlan(store.ActionRetryEpic, `{}`),
		actionPlan(store.ActionRetryTask, `{"task":1}`),
		actionPlan(store.ActionWait, `{"for":"later"}`),
		actionPlan(store.ActionWait, `{"for":"merge","until":[{"task":1}]}`),
		actionPlan(store.ActionWait, cutoverWaitsTimes),
	} {
		if got := check(t.Context(), raw); got != nil {
			t.Errorf("valid action refused: %v", got)
		}
	}
}

func TestFreshPlannerChecksNestedFields(t *testing.T) {
	t.Parallel()
	epic := selectionEpic()
	epic.Questions = callsQuestions()[:1]
	check := returnCheck(t.Context(), epic, store.Review{}, testResolver{}, false, nil)
	for _, calls := range []string{
		`[{"question":"Q1","call":"stands","call":"overtaken","reason":"why"}]`,
		`[{"question":"Q1","call":"stands","Reason":"why"}]`,
	} {
		if got := check(t.Context(), callsReturn("wait", calls)); len(got) == 0 {
			t.Errorf("accepted %s", calls)
		}
	}
	epic.Questions = nil
	check = returnCheck(t.Context(), epic, store.Review{}, testResolver{}, false, nil)
	for _, payload := range []string{
		`{"for":"merge","until":[{"epic":"x","owner":"y"}]}`,
		`{"for":"merge","until":[{"task":42}]}`,
		`{"for":"merge","max":"10m","max":"1h"}`,
		`{"for":"merge","until":[{"epic":"x","task":0}]}`,
	} {
		quoted, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		question := strings.Replace(storeQuestion, `"id":"files"`, `"id":"files","waits":`+string(quoted), 1)
		raw := strings.Replace(ordinaryAnswer, `"questions":[]`, `"questions":[`+question+`]`, 1)
		raw = strings.Replace(raw, "complete", "wait", 1)
		if got := check(t.Context(), json.RawMessage(raw)); !strings.Contains(strings.Join(got, " "), "waits") {
			t.Errorf("accepted invalid choice %s or missing path: %q", payload, got)
		}
	}
	gap := strings.Replace(gapCallDeclaringRaw, `"reason\":`, `"reason\":\"first\",\"reason\":`, 1)
	if got := check(t.Context(), json.RawMessage(gap)); len(got) == 0 {
		t.Error("accepted duplicate gap reason")
	}
}

func TestFreshPlannerChecksSplitProofs(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{Requirements: []store.ChangeRequirement{{ID: "R1"}, {ID: "R2"}}}
	check := returnCheck(t.Context(), epic, store.Review{}, testResolver{}, false, nil)
	args := splitArgs(t, 1, []map[string]any{splitPart("A", "a"), splitPart("B", "b")})
	if got := check(t.Context(), actionPlan(store.ActionSplit, args)); got != nil {
		t.Fatalf("valid split: %v", got)
	}
	for _, tc := range []struct{ from, to string }{
		{`"writer_reason":`, `"writer_reason":"other","writer_reason":`},
		{`"title":`, `"Title":`},
		{`"limit":`, `"afterRelease":null,"limit":`},
		{`"limit":`, `"Limit":`},
		{`"evidence":`, `"test_changes":null,"evidence":`},
	} {
		bad := strings.Replace(args, tc.from, tc.to, 1)
		if got := check(t.Context(), actionPlan(store.ActionSplit, bad)); len(got) == 0 {
			t.Errorf("accepted %s", tc.to)
		}
	}
}

func TestFreshPlannerAsksOnlyOnUnfinishedTurns(t *testing.T) {
	t.Parallel()
	check := returnCheck(t.Context(), selectionEpic(), store.Review{}, testResolver{}, false, nil)
	done := strings.Replace(ordinaryAnswer, `"questions":[]`, `"questions":[`+storeQuestion+`]`, 1)
	wait := strings.Replace(done, "complete", "wait", 1)
	if got := check(t.Context(), json.RawMessage(wait)); got != nil {
		t.Fatalf("owner escalation: %q", got)
	}
	for _, raw := range []string{
		done,
		strings.Replace(wait, "The tables already hold the epic.", " ", 1),
		strings.Replace(wait, "Keep the store in SQLite.", " ", 1),
		strings.Replace(wait, "which store?", " ", 1),
	} {
		if got := check(t.Context(), json.RawMessage(raw)); len(got) == 0 {
			t.Error("accepted question on success or blank question field")
		}
	}
}

func TestReadoptPlannerKeepsSavedGrammar(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	claimRunnerTurn(t, s)
	for _, tc := range []struct {
		schema string
		legacy bool
	}{{Schema, false}, {`{"properties":{"outline":{"type":"string"}}}`, true}} {
		row := store.StepRow{ID: "step-1", Schema: tc.schema}
		check, err := ReadoptCheck(s, testResolver{})(t.Context(), row)
		if err != nil || check == nil {
			t.Fatalf("readopt: %v", err)
		}
		if got := check(t.Context(), actionPlan(store.ActionRetryEpic, `{"task":0}`)); (len(got) == 0) != tc.legacy {
			t.Errorf("legacy=%t, old unused field: %v", tc.legacy, got)
		}
		if got := check(t.Context(), json.RawMessage(ordinaryAnswer)); (len(got) == 0) == tc.legacy {
			t.Errorf("legacy=%t, omitted verification: %v", tc.legacy, got)
		}
	}
}

func TestRecoveryChecksFinishedPlannerArguments(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	raw := actionPlan(store.ActionRetryEpic, `{"task":0}`)
	claimTurnKilledBeforeRecord(t, s, runnerTurnStepID, string(raw), "done")
	restartedRunner(s, newFakeSteps()).recoverTurns(t.Context())
	if got := epicOf(t, s).Turns[0].State; got != "failed" {
		t.Errorf("malformed action settled as %q", got)
	}
}

func TestFreshPlannerCanFinishStandingWait(t *testing.T) {
	t.Parallel()
	check := returnCheck(t.Context(), selectionEpic(), store.Review{}, testResolver{}, true, nil)
	if got := check(t.Context(), json.RawMessage(ordinaryAnswer)); got != nil {
		t.Errorf("complete with no action: %v", got)
	}
	chosen := `{"gates":[{"gate":"check","run":true,"reason":"Go changed"}],` +
		`"reproductions":[{"requirement":"R1","run":true,"reason":"show the defect"}]}`
	if got := check(t.Context(), selectionReturn(t, true, chosen)); got != nil {
		t.Errorf("complete with a final task: %v", got)
	}
	wait := strings.Replace(ordinaryAnswer, "complete", "wait", 1)
	if got := check(t.Context(), json.RawMessage(wait)); got != nil {
		t.Errorf("keep wait: %v", got)
	}
	for _, epic := range []store.ChangeRow{
		{Phase: store.PhaseVerifying},
		{Phase: store.PhaseStopped, Parked: "step failed", ParkClass: store.ParkClassReleaseStep},
		{Parked: "node failed", ParkClass: store.ParkClassNode},
	} {
		check := returnCheck(t.Context(), epic, store.Review{}, testResolver{}, true, nil)
		if got := check(t.Context(), json.RawMessage(ordinaryAnswer)); len(got) == 0 {
			t.Errorf("complete would strand phase %q park %q", epic.Phase, epic.Parked)
		}
	}
}

func TestFreshPlannerEncodesTaskLists(t *testing.T) {
	t.Parallel()
	task := validTask("build", "file.go")
	task.Writer, task.WriterReason = "feature", "shared behavior"
	raw, err := json.Marshal(&task)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "null") {
		t.Errorf("task encoder produced invalid lists: %s", raw)
	}
}

func TestFreshPlannerChecksActionBeforeSettlement(t *testing.T) {
	t.Parallel()
	for _, raw := range []json.RawMessage{
		actionPlan(store.ActionRetryTask, "{}"),
		[]byte(strings.Replace(string(actionPlan(store.ActionRetryEpic, "{}")), `"reason":"r"`, `"reason":" "`, 1)),
	} {
		ret, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := checkEncodedPlan(raw, ret, false); len(got) == 0 {
			t.Errorf("would settle incomplete action: %s", raw)
		}
	}
}

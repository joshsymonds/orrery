package planner

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestWriterAndSeparateProofs(t *testing.T) {
	t.Parallel()
	ret, err := Parse(
		[]byte(
			`{"tasks": [{"evidence": "{\"writer\": \"feature\", \"writer_reason\": \"shared implementation\", \"primary\": {}, \"additional_evidence\": [{\"kind\": \"capture\", \"judge\": \"review\"}]}"}]}`,
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	profiles := roles.File{
		Roles: map[string]roles.Role{
			"feature": {Name: "feature", WriterGuide: "coherent behavior"},
			"review":  {Name: "review"},
		},
	}
	if got := checkWriters(ret, profiles); len(got) > 0 {
		t.Fatal(got)
	}
	task := planOf(ret).Tasks[0]
	if task.Writer != "feature" || task.WriterReason != "shared implementation" || len(task.AdditionalEvidence) != 1 ||
		task.AdditionalEvidence[0].Judge != "review" {
		t.Fatalf("lost plan: %+v", task)
	}
	ret.Tasks[0].Writer = "review"
	ret.Tasks[0].WriterReason = " "
	if got := checkWriters(ret, profiles); len(got) != 2 {
		t.Fatalf("wanted writer and reason errors: %v", got)
	}
	ok := func(string) error { return nil }
	if got := strings.Join(Check(ret, nil, nil, ok, ok), " "); !strings.Contains(got, "additional_evidence[0]") {
		t.Errorf("unchecked extra proof: %s", got)
	}
}

func TestSplitWriterAndInvalidAdditionalEvidence(t *testing.T) {
	t.Parallel()
	rows, err := readDescendants(
		[]byte(`[{"writer":"small","writer_reason":"isolated","additional_evidence":[{"judge":"review"}]}]`),
	)
	if err != nil {
		t.Fatal(err)
	}
	got := splitTasksOf(rows)[0]
	if got.Writer != "small" || got.WriterReason != "isolated" || len(got.AdditionalEvidence) != 1 {
		t.Fatalf("lost split: %+v", got)
	}
	bad, err := Parse(
		[]byte(`{"tasks": [{"evidence": "{\"primary\": {}, \"additional_evidence\": [{\"unsupported\": true}]}"}]}`),
	)
	if err == nil && bad.Tasks[0].EvidenceError == "" {
		t.Fatal("silently lost invalid proof")
	}
}

// A step that began with the old role can still write just its evidence item. An active
// return needs the current grammar and the eligible names even if its prompt lacked them.
const legacyProof = `"{\"kind\":\"capture\",\"capture\":[\"check\"],\"limit\":60,` +
	`\"conclusion\":\"the runner runs\",\"judge\":\"a judge\"}"`

func TestReadoptGivesOldPlannerTheWriterFormatAndChecksEverySelection(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{true, false} {
		s := openRunnerStore(t)
		createRunnerEpic(t, s)
		if recorded {
			claimTurnLeftRunning(t, s, runnerTurnStepID, "", "")
		} else {
			claimTurnKilledBeforeRecord(t, s, runnerTurnStepID, "", "")
		}
		check, err := ReadoptCheck(s, testResolver{})(t.Context(), store.StepRow{ID: runnerTurnStepID})
		if err != nil || check == nil {
			t.Fatalf("readopt (recorded %t): check missing or error %v", recorded, err)
		}
		old := strings.Replace(validPlan, runnerProof, legacyProof, 1)
		got := strings.Join(check(t.Context(), json.RawMessage(old)), "\n")
		for _, word := range []string{"tasks[0]", "evidence", "writer_reason", "primary", "feature", "Keep related work together."} {
			if !strings.Contains(got, word) {
				t.Errorf("old return needs %q to correct its selection: %s", word, got)
			}
		}
		for _, change := range []struct{ from, to, field string }{
			{"feature", "review", "writer"}, {"Shared work", "   ", "writer_reason"},
		} {
			raw := strings.Replace(validPlan, change.from, change.to, 1)
			if bad := check(
				t.Context(),
				json.RawMessage(raw),
			); len(bad) != 1 ||
				!strings.Contains(bad[0], change.field) {
				t.Errorf("%s refusal: %q", change.field, bad)
			}
		}
		if got := check(t.Context(), json.RawMessage(validPlan)); got != nil {
			t.Errorf("corrected return: %q", got)
		}
	}
}

func TestResumedTurnCannotStoreUncheckedWriterChoices(t *testing.T) {
	t.Parallel()
	one, two := splitPart("One", "one.go"), splitPart("Two", "two.go")
	delete(one, "writer")
	two["writer_reason"] = " "
	split := actionPlan(store.ActionSplit, splitArgs(t, 1, []map[string]any{one, two}))
	malformed := splitPart("One", "one.go")
	malformed["writer_reason"] = []string{"invalid"}
	badSplit := actionPlan(store.ActionSplit, splitArgs(t, 1, []map[string]any{malformed, splitPart("Two", "two.go")}))
	for _, tc := range []struct{ name, raw, field string }{
		{"legacy", strings.Replace(validPlan, runnerProof, legacyProof, 1), "primary"},
		{"ineligible", strings.Replace(validPlan, "feature", "review", 1), "review"},
		{"blank reason", strings.Replace(validPlan, "Shared work", " ", 1), "writer_reason"},
		{"split", string(split), "tasks[1] writer_reason"},
		{"malformed split", string(badSplit), "writer_reason"},
		{"malformed extra", strings.Replace(validPlan, "[]}", "[1]}", 1), "additional_evidence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			steps := newFakeSteps()
			if tc.name == "legacy" {
				claimTurnLeftRunning(t, s, runnerTurnStepID, tc.raw, "done")
			} else {
				claimTurnLeftRunning(t, s, runnerTurnStepID, "", "")
				steps.end(runnerTurnStepID, store.StepRow{End: "done", Result: tc.raw})
			}
			runner := restartedRunner(s, steps)
			runner.Recover(t.Context())
			runner.WaitTurns()
			row := epicOf(t, s)
			actions, err := s.PendingActions(t.Context())
			if err != nil || len(row.Tasks) != 0 || len(actions) != 0 {
				t.Fatalf("stored invalid return: tasks %+v, actions %+v, %v", row.Tasks, actions, err)
			}
			if turn := row.Turns[0]; turn.State != "failed" || !strings.Contains(turn.Reason, tc.field) {
				t.Errorf("turn needs actionable %s correction: %+v", tc.field, turn)
			}
		})
	}
}

type emptyWriters struct{ testResolver }

func (emptyWriters) Writers() (roles.File, error) { return roles.File{}, nil }

func TestMissingWriterCatalogCannotDisableValidation(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{{ID: "R1"}},
		Tasks:        []store.ChangeTask{{Seq: 1, Title: "old task"}},
	}
	check := returnCheck(t.Context(), epic, store.Review{}, emptyWriters{}, false, nil)
	if got := check(t.Context(), json.RawMessage(validPlan)); len(got) != 1 || !strings.Contains(got[0], "writer") {
		t.Errorf("missing catalog: %q", got)
	}
	if got := check(t.Context(), json.RawMessage(emptyPlan)); got != nil {
		t.Errorf("existing work requires no new selection: %q", got)
	}
}

func TestPlannerProofPayloadRoundTrips(t *testing.T) {
	t.Parallel()
	task := validTask("Feature", "a.go", "a_test.go")
	task.Contributes = []string{}
	task.Writer, task.WriterReason = "feature", `One shared "fixture"`
	task.TestChanges, task.DependsOn = []string{"a_test.go"}, []string{"T1"}
	extra := splitEvidence("the entire result survives")
	extra.Sources = []evidence.Source{{Path: "before.go", Commit: "abc123"}}
	extra.Artifacts = []string{"log"}
	task.AdditionalEvidence = []evidence.Item{extra, splitEvidence("the second output is distinct")}
	part := splitPart("One", "one.go")
	part["additional_evidence"] = task.AdditionalEvidence
	ret := parseSplit(t, 2, []map[string]any{part, splitPart("Two", "two.go")})
	ret.Tasks = []Task{task}
	raw, err := json.Marshal(ret)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Tasks []struct {
			Evidence string `json:"evidence"`
		} `json:"tasks"`
	}
	if err = json.Unmarshal(
		raw,
		&wire,
	); err != nil || len(wire.Tasks) != 1 ||
		!strings.Contains(wire.Tasks[0].Evidence, `"additional_evidence"`) {
		t.Fatalf("want one evidence string with proofs: %s (%v)", raw, err)
	}
	got, err := Parse(raw)
	if err != nil || !reflect.DeepEqual(planOf(got), planOf(ret)) {
		t.Fatalf("proofs changed after encoding: %+v, want %+v: %v", got, ret, err)
	}
}

func TestWriterAndProofsSurviveRecoveredTurn(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	extra := []evidence.Item{splitEvidence("another outcome"), splitEvidence("one more outcome")}
	content, err := json.Marshal(
		map[string]any{
			"writer":              "feature",
			"writer_reason":       "Shared work",
			"primary":             runnerEvidenceItem(),
			"additional_evidence": extra,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	quoted, err := json.Marshal(string(content))
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(validPlan, runnerProof, string(quoted), 1)
	claimTurnLeftRunning(t, s, runnerTurnStepID, raw, "done")
	restartedRunner(s, newFakeSteps()).Recover(t.Context())
	row := epicOf(t, s)
	if len(row.Tasks) != 1 {
		t.Fatalf("missing task: %+v", row.Turns)
	}
	got := row.Tasks[0]
	if got.Writer != "feature" || got.WriterReason != "Shared work" ||
		!reflect.DeepEqual(got.Evidence, runnerEvidenceItem()) ||
		!reflect.DeepEqual(got.AdditionalEvidence, extra) {
		t.Fatalf("lost writer or proofs: %+v", got)
	}
}

func TestSplitReturnCorrectsSelectionAndChecksExtraJudge(t *testing.T) {
	t.Parallel()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	claimRunnerTurn(t, s)
	check, err := ReadoptCheck(s, testResolver{})(t.Context(), store.StepRow{ID: "step-1"})
	if err != nil || check == nil {
		t.Fatalf("missing return check: %v", err)
	}
	one, two := splitPart("One", "one.go"), splitPart("Two", "two.go")
	delete(one, "writer")
	delete(one, "writer_reason")
	extra := splitEvidence("more")
	extra.Judge = "nobody"
	two["additional_evidence"] = []evidence.Item{extra}
	raw := actionPlan(store.ActionSplit, splitArgs(t, 1, []map[string]any{one, two}))
	got := strings.Join(check(t.Context(), raw), "\n")
	for _, want := range []string{"tasks[0] writer:", "tasks[0] writer_reason:", "split descendants", "feature", "additional_evidence[0].judge", "nobody"} {
		if !strings.Contains(got, want) {
			t.Errorf("refusals lack %s: %s", want, got)
		}
	}
}

package enginehost

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

func designSchema(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDesignReturnAtIngestion(t *testing.T) {
	t.Parallel()
	scout := designSchema(t, "../stage/scout.json")
	runner := designSchema(t, "../testrunner/schema.json")
	discovery := designSchema(t, "../stage/steelman.json")
	const research = `{"status":"done","answer":"yes","evidence":["a.go:1"]}`
	const discoveryStart = `{"status":"done","strongest_case":"one","strongest_alternative":"two",` +
		`"evidence_and_coverage":"a.go:1",`
	const finding = `"findings":[{"contract":"R1","impact":"loss","evidence":"a.go:1","change":"fix"}]}`
	for _, tc := range []struct {
		name, role, schema, input, want string
	}{
		{"source", "scout", scout, research, "actual-sha"},
		{"invented checkout", "scout", scout, strings.TrimSuffix(research, "}") + `,"checkout":"fake"}`, ""},
		{"blank answer", "scout", scout, strings.Replace(research, "yes", " ", 1), ""},
		{"silent failure", "test-runner", runner,
			`{"status":"done","summary":"failed silently","exit_code":2,"output":""}`, "failed silently"},
		{"no output", "test-runner", runner, `{"status":"done","summary":"failed","exit_code":2}`, ""},
		{"no exit", "test-runner", runner, `{"status":"done","summary":"failed","output":"err"}`, ""},
		{"blocked", "test-runner", runner, `{"status":"blocked","summary":"missing binary"}`, "missing binary"},
		{"fake exit", "test-runner", runner, `{"status":"blocked","summary":"missing binary","exit_code":0}`, ""},
		{"discovery", "steelman", discovery, discoveryStart + `"verdict":"REVISE",` + finding, `"id":"S1"`},
		{"ready", "steelman", discovery, discoveryStart + `"verdict":"READY"}`, `"pass":"discovery"`},
		{"ready with finding", "steelman", discovery, discoveryStart + `"verdict":"READY",` + finding, ""},
		{"no finding", "steelman", discovery, discoveryStart + `"verdict":"NEEDS_DECISION"}`, ""},
		{"blocked discovery", "steelman", discovery,
			`{"status":"blocked","blocked_on":"missing references","evidence_and_coverage":"read draft"}`,
			`"verdict":"BLOCKED"`},
		{"empty blocker", "steelman", discovery,
			`{"status":"blocked","blocked_on":" ","evidence_and_coverage":"read draft"}`, ""},
		{"contradiction", "steelman", discovery,
			discoveryStart + `"verdict":"READY","blocked_on":"missing references"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			verifyDesignReturn(t, tc.role, tc.schema, tc.input, tc.want)
		})
	}
}

func verifyDesignReturn(t *testing.T, role, schema, input, want string) {
	t.Helper()
	r := newStepRun(stepRunConfig{role: role, schema: schema, start: "actual-sha",
		prompt: "role\n## Checkout\n\norigin behind\n\n## Question\n\nquestion"})
	value := json.RawMessage(input)
	err := validateReturn(schema, value)
	if err == nil {
		value, err = r.designReturn(value)
	}
	if want == "" {
		if err == nil || string(value) != input {
			t.Fatalf("expected rejection retaining original, got %s, %v", value, err)
		}
		return
	}
	if err != nil || !strings.Contains(string(value), want) {
		t.Fatalf("want %s in %s, got error %v", want, value, err)
	}
}

func TestDesignClosureBoundToOfferedJudgments(t *testing.T) {
	t.Parallel()
	schema := designSchema(t, "../stage/closure.json")
	schema = strings.Replace(schema, `"id": {`, `"id": {"enum":["S1","discovery-2.S1"],`, 1)
	const start = `{"status":"done","evidence_and_coverage":"R1 and R2","ledger":[`
	const first = `{"id":"S1","word":"satisfied","note":"R1 covers retry"}`
	const second = `{"id":"discovery-2.S1","word":"not_satisfied","note":"bound R2"}`
	const ready = `],"verdict":"READY"}`
	const open = `],"verdict":"STILL_OPEN"}`
	const concern = `],"verdict":"CHANGE_INDUCED_CONCERN","concerns":[` +
		`{"contract":"R2","text":"loses input","evidence":"a:1","change":"restore it"}]}`
	both := start + first + "," + second
	all := strings.Replace(both, "not_satisfied", "satisfied", 1)
	verifyDesignReturn(t, "steelman", schema, both+open, `"pass":"closure"`)
	verifyDesignReturn(t, "steelman", schema, both+concern, `"id":"C1"`)
	verifyDesignReturn(t, "steelman", schema, all+ready, `"verdict":"READY"`)
	for _, bad := range []string{
		start + first + ready, start + first + "," + first + ready, both + ready, all + open,
		strings.Replace(both+open, "bound R2", " ", 1),
		strings.Replace(both+open, "discovery-2.S1", "S3", 1),
		strings.TrimSuffix(all+ready, "}") + `,"asks_for":"more"}`,
		strings.Replace(both+open, "STILL_OPEN", "CHANGE_INDUCED_CONCERN", 1),
	} {
		verifyDesignReturn(t, "steelman", schema, bad, "")
	}
}

func TestDesignReturnKeepsExistingSchemaInterpretation(t *testing.T) {
	t.Parallel()
	const earlier = `{"type":"object","title":"Steelman return","properties":{"status":{"type":"string"}}}`
	const history = `{"pass":"discovery","status":"done","verdict":"READY","asks_for":"unchanged"}`
	verifyDesignReturn(t, "steelman", earlier, history, history)
	verifyDesignReturn(t, "", designSchema(t, "../stage/scout.json"),
		`{"status":"done","answer":"","evidence":[]}`, `"answer":""`)
}

func TestDesignReturnCorrectionPrecedesIndependentJudge(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.role = "steelman"
	f.run.schema = designSchema(t, "../stage/steelman.json")
	f.run.doneValue = "done"
	f.run.haiku = &lossFakeHaiku{reply: json.RawMessage(`{"verdict":"met","reason":"complete"}`)}
	_, done := f.start(t)
	const ready = `{"status":"done","verdict":"READY","evidence_and_coverage":"a:1"`
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(ready + "}")})
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(ready +
		`,"strongest_case":"simple","strongest_alternative":"faster"}`)})
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != "done" || !strings.Contains(row.Result, `"pass":"discovery"`) ||
		len(row.Verdicts) != 1 || len(f.sessions.continuedTexts()) != 1 {
		t.Fatalf(
			"end %s return %s verdicts %v continues %v",
			row.End,
			row.Result,
			row.Verdicts,
			f.sessions.continuedTexts(),
		)
	}
}

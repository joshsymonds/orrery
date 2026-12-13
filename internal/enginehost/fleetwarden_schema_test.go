package enginehost

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetR8_StepContract(t *testing.T) {
	f := newGuidanceFixture(t)
	step := startFleetGuidanceStep(t, f, guidanceRepo(t, nil, true), nil)
	run := stepsRunOf(t, f.steps, step.ID)
	if run.doneValue != "done" || run.returnCheck == nil {
		t.Fatal("fleet step needs done status and a return check")
	}
	const example = `{"status":"done","choice":"wait","reason":"the queue is moving","nextLook":300}`
	if !strings.Contains(step.Prompt, example) {
		t.Fatalf("fleet prompt lacks example %s", example)
	}
	for _, tc := range []struct {
		value      string
		wantSchema bool
		wantReturn bool
	}{
		{example, true, true},
		{strings.Replace(example, `"done"`, `"blocked"`, 1), false, false},
		{strings.Replace(example, "300", "0", 1), true, false},
	} {
		value := json.RawMessage(tc.value)
		err := validateReturn(run.schema, value)
		t.Logf("%s schema error: %v", value, err)
		if (err == nil) != tc.wantSchema {
			t.Fatalf("want schema pass=%t", tc.wantSchema)
		}
		if err != nil {
			continue
		}
		failures := run.returnCheck(t.Context(), value)
		t.Logf("return check pass=%t failures=%v", len(failures) == 0, failures)
		if (len(failures) == 0) != tc.wantReturn {
			t.Fatalf("want return check pass=%t", tc.wantReturn)
		}
	}
	legacy := strings.Replace(example, `"status":"done",`, "", 1)
	for status, result := range map[string]string{"done": example, "": legacy} {
		ret, err := fleetReturnOf(wardenDoneRow(result))
		if err != nil || ret.Choice != FleetWait || ret.NextLook != 300 || ret.Status != status {
			t.Fatalf("read completed row %s: %+v, %v", result, ret, err)
		}
	}
}

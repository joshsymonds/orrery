package planner

import (
	"encoding/json"
	"reflect"
	"testing"
)

// handOverReturn is a planner return that waits, with the actions each a JSON object joined by commas.
func handOverReturn(actions string) json.RawMessage {
	return json.RawMessage(
		`{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],"actions":[` +
			actions + `],"outcome":"wait"}`,
	)
}

// checkHandOverReturn returns the refusals Check gives raw, with no Requirement or task of the epic, and gates and judges
// that resolve every name.
func checkHandOverReturn(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	ret, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	resolves := func(string) error { return nil }
	return Check(ret, nil, nil, resolves, resolves)
}

// TestHandOverParkCheck checks the planner's check of its actions on a park it hands to the owner: a hand_over is the
// return's only action, and park_recurs and park_new, which the planner no longer has, are refused as unknown kinds.
func TestHandOverParkCheck(t *testing.T) {
	t.Parallel()
	t.Run("alone_passes", func(t *testing.T) {
		t.Parallel()
		raw := handOverReturn(`{"kind":"hand_over","args":"{}","reason":"the verdict cannot come"}`)
		if got := checkHandOverReturn(t, raw); len(got) != 0 {
			t.Errorf("Check of a return with only a hand_over = %q, want none", got)
		}
	})

	t.Run("beside_another_action_refused", func(t *testing.T) {
		t.Parallel()
		raw := handOverReturn(`{"kind":"hand_over","args":"{}","reason":"the verdict cannot come"},` +
			`{"kind":"retry_epic","args":"","reason":"the check runs again"}`)
		want := []string{
			`actions[0] "hand_over": a hand_over is the return's only action; return it with no other action`,
		}
		if got := checkHandOverReturn(t, raw); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of a hand_over beside a retry_epic = %q, want %q", got, want)
		}
	})

	t.Run("park_recurs_unknown", func(t *testing.T) {
		t.Parallel()
		raw := handOverReturn(`{"kind":"park_recurs","args":"{}","reason":"the same problem back"}`)
		want := []string{
			`actions[0] "park_recurs" kind: not one of retry_node, retry_epic, retry_task, fail_task, ` +
				`resume_release, close_epic, amend_evidence, change_approach, send_back, rerun_review, reopen_design, ` +
				`split, revise_dependencies, take_main, wait, hand_over, request_plan_review`,
		}
		if got := checkHandOverReturn(t, raw); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of a park_recurs = %q, want %q", got, want)
		}
	})

	t.Run("park_new_unknown", func(t *testing.T) {
		t.Parallel()
		raw := handOverReturn(`{"kind":"park_new","args":"{}","reason":"a different failure"}`)
		want := []string{
			`actions[0] "park_new" kind: not one of retry_node, retry_epic, retry_task, fail_task, ` +
				`resume_release, close_epic, amend_evidence, change_approach, send_back, rerun_review, reopen_design, ` +
				`split, revise_dependencies, take_main, wait, hand_over, request_plan_review`,
		}
		if got := checkHandOverReturn(t, raw); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of a park_new = %q, want %q", got, want)
		}
	})
}

package kinds

import "testing"

func TestReleaseAnswerRestoredFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		schema, raw string
		valid       bool
	}{
		{ReleaseStepSchema, `{"status":"done","evidence":"target already runs build 52"}`, true},
		{ReleaseStepSchema, `{"status":"blocked","evidence":"mirror offline"}`, true},
		{ReleaseStepSchema, `{"status":"done","evidence":" "}`, false},
		{ReleaseStepSchema, `{"status":"blocked"}`, false},
		{ReleaseJudgeSchema, `{"status":"done","released":true}`, true},
		{ReleaseJudgeSchema, `{"status":"done","released":true,"uncovered":[]}`, false},
		{ReleaseJudgeSchema, `{"status":"done","released":false,"uncovered":["tag missing"]}`, true},
		{ReleaseJudgeSchema, `{"status":"done","released":false,"uncovered":[" "]}`, false},
		{ReleaseJudgeSchema, `{"status":"done","released":false}`, false},
		{"older", `{"status":"done","released":true,"uncovered":[]}`, true},
	} {
		if why := ReleaseAnswerFailure(tc.schema, []byte(tc.raw)); (why == "") != tc.valid {
			t.Errorf("%s valid=%v, got %q", tc.raw, tc.valid, why)
		}
	}
}

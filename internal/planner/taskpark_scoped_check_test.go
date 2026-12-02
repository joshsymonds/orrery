package planner

import (
	"slices"
	"testing"
)

// TestTaskParkScopedRetryTaskArgsChecked checks that the planner's check accepts a retry_task that names its task, and
// refuses one that names no task or task 0, and one that sets a field retry_task does not use, as it refuses the args
// of the other kinds.
func TestTaskParkScopedRetryTaskArgsChecked(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, args string
		want       []string
	}{
		{"names its task", `{"task":2}`, nil},
		{"names no task", `{}`, []string{`actions[0] "retry_task" task: ` + reasonAboveZero}},
		{"names task 0", `{"task":0}`, []string{`actions[0] "retry_task" task: ` + reasonAboveZero}},
		{"sets a node", `{"task":2,"node":"n"}`, []string{`actions[0] "retry_task" node: ` + reasonUnused}},
		{"sets a key no kind uses", `{"task":2,"undo_none":[2]}`,
			[]string{`actions[0] "retry_task" args: no kind uses the key undo_none`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ret, err := Parse(actionPlan("retry_task", tc.args))
			if err != nil {
				t.Fatalf("Parse(retry_task %s): %v", tc.args, err)
			}
			if got := checkAction(0, ret.Actions[0]); !slices.Equal(got, tc.want) {
				t.Errorf("checkAction(retry_task %s) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

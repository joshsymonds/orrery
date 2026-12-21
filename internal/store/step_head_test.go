package store

import "testing"

func TestCheckedHeadRequiresOneSuccessfulReceiptInTheCurrentRound(t *testing.T) {
	t.Parallel()
	head := StepCheck{Round: 2, Name: "head", OK: true, Revision: "current", Detail: "arbitrary display"}
	for _, tc := range []struct {
		name   string
		checks []StepCheck
		want   string
	}{
		{"complete", []StepCheck{{Round: 1, Name: "head", Revision: "earlier"}, head}, "current"},
		{"earlier", []StepCheck{{Round: 1, Name: "head", OK: true, Revision: "earlier"}}, ""},
		{"display", []StepCheck{{Round: 2, Name: "head", OK: true, Detail: "HEAD is invented"}}, ""},
		{"duplicate", []StepCheck{head, head}, ""},
		{"failed", []StepCheck{head, {Round: 2, Name: "clean"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := StepRow{LoopRound: 2, Checks: tc.checks}
			if got := row.CheckedHead(); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			row.ReadOnly = true
			if got := row.CheckedHead(); got != "" {
				t.Errorf("read-only step credited %q", got)
			}
		})
	}
}

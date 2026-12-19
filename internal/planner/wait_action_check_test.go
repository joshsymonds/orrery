package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// waitActionReturn returns a planner return with outcome that holds one wait action for each of args, each args written as the
// JSON string a return gives it.
func waitActionReturn(t *testing.T, outcome string, args ...string) json.RawMessage {
	t.Helper()
	actions := make([]string, 0, len(args))
	for _, arg := range args {
		encoded, err := json.Marshal(arg)
		if err != nil {
			t.Fatalf("marshal wait args %q: %v", arg, err)
		}
		actions = append(actions, `{"kind":"wait","args":`+string(encoded)+`,"reason":"the owner's call waits"}`)
	}
	return json.RawMessage(
		`{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],` +
			`"actions":[` + strings.Join(actions, ",") + `],"outcome":"` + outcome + `"}`,
	)
}

// waitLines returns the refusals Check gives a planner return with outcome that holds one wait for each of args.
func waitLines(t *testing.T, outcome string, args ...string) []string {
	t.Helper()
	ret, err := Parse(waitActionReturn(t, outcome, args...))
	if err != nil {
		t.Fatalf("Parse(wait %q, outcome %s): %v", args, outcome, err)
	}
	passes := func(string) error { return nil }
	return Check(ret, nil, nil, passes, passes)
}

// TestWaitActionHoldsCheck checks the return check of a wait: that Check reads a wait's args and refuses each bad one with
// a line that names the field, that a complete plan and a second wait are refused, and that a standing wait keeps the
// epic's park, so that a return with no action passes the park check.
func TestWaitActionHoldsCheck(t *testing.T) {
	t.Parallel()
	const noShape = "until[0]: no known shape; a condition is {epic}, or {repository, ref} with exactly one of " +
		"contains, path, or path and text"
	t.Run("defaults_applied", func(t *testing.T) {
		t.Parallel()
		spec, lines := store.ReadWaitSpec(`{"for":"main","until":[{"epic":"repo/other"}]}`)
		if len(lines) != 0 || spec.Check != 30*time.Minute || spec.Max != 8*time.Hour || spec.For != "main" ||
			len(spec.Until) != 1 {
			t.Errorf("ReadWaitSpec of a spec with no check or max = %+v, %q; want for main, check 30m, max 8h, no line",
				spec, lines)
		}
		if got := waitLines(t, "wait", `{"for":"main","until":[{"epic":"repo/other"}]}`); len(got) != 0 {
			t.Errorf("Check of a wait with no check or max = %q, want none", got)
		}
		if got := waitLines(t, "wait",
			`{"for":"main","until":[{"epic":"repo/other"}],"check":"5m","max":"1h"}`); len(got) != 0 {
			t.Errorf("Check of a wait with check 5m and max 1h = %q, want none", got)
		}
	})
	t.Run("empty_for_refused", func(t *testing.T) {
		t.Parallel()
		for _, args := range []string{
			`{"for":" ","until":[{"epic":"repo/other"}]}`,
			`{"until":[{"epic":"repo/other"}]}`,
		} {
			want := []string{"actions[0] wait for: empty"}
			if got := waitLines(t, "wait", args); !reflect.DeepEqual(got, want) {
				t.Errorf("Check of wait %s = %q, want %q", args, got, want)
			}
		}
	})
	t.Run("unknown_condition_refused", func(t *testing.T) {
		t.Parallel()
		for _, args := range []string{
			`{"for":"x","until":[{"epic":"repo/other","ref":"main"}]}`,
			`{"for":"x","until":[{"repository":"/r","ref":"main","text":"hi"}]}`,
			`{"for":"x","until":[{"repository":"/r","ref":"main","contains":"a","path":"b"}]}`,
			`{"for":"x","until":[{}]}`,
		} {
			want := []string{"actions[0] wait " + noShape}
			if got := waitLines(t, "wait", args); !reflect.DeepEqual(got, want) {
				t.Errorf("Check of wait %s = %q, want %q", args, got, want)
			}
		}
	})
	t.Run("missing_field_refused", func(t *testing.T) {
		t.Parallel()
		cases := []struct{ args, want string }{
			{`{"for":"x","until":[{"repository":"/r","contains":"a"}]}`, "actions[0] wait until[0].ref: missing"},
			{
				`{"for":"x","until":[{"repository":"/r","ref":"main"}]}`,
				"actions[0] wait until[0]: missing contains or path",
			},
			{`{"for":"x","until":[{"ref":"main","path":"a/b"}]}`, "actions[0] wait until[0].repository: missing"},
		}
		for _, tc := range cases {
			if got := waitLines(t, "wait", tc.args); !reflect.DeepEqual(got, []string{tc.want}) {
				t.Errorf("Check of wait %s = %q, want %q", tc.args, got, tc.want)
			}
		}
	})
	t.Run("relative_repository_refused", func(t *testing.T) {
		t.Parallel()
		args := `{"for":"x","until":[{"repository":"repo","ref":"main","contains":"a"}]}`
		want := []string{"actions[0] wait until[0].repository: not an absolute path"}
		if got := waitLines(t, "wait", args); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of wait %s = %q, want %q", args, got, want)
		}
	})
	t.Run("nonpositive_duration_refused", func(t *testing.T) {
		t.Parallel()
		cases := []struct{ args, want string }{
			{`{"for":"x","until":[{"epic":"e"}],"check":"0s"}`, "actions[0] wait check: not a positive Go duration"},
			{`{"for":"x","until":[{"epic":"e"}],"check":"-5m"}`, "actions[0] wait check: not a positive Go duration"},
			{`{"for":"x","until":[{"epic":"e"}],"check":"soon"}`, "actions[0] wait check: not a positive Go duration"},
			{`{"for":"x","until":[{"epic":"e"}],"max":"0"}`, "actions[0] wait max: not a positive Go duration"},
		}
		for _, tc := range cases {
			if got := waitLines(t, "wait", tc.args); !reflect.DeepEqual(got, []string{tc.want}) {
				t.Errorf("Check of wait %s = %q, want %q", tc.args, got, tc.want)
			}
		}
	})
	t.Run("check_over_max_refused", func(t *testing.T) {
		t.Parallel()
		cases := []struct{ args, want string }{
			{`{"for":"x","until":[{"epic":"e"}],"check":"10h"}`, "actions[0] wait check: longer than max 8h0m0s"},
			{
				`{"for":"x","until":[{"epic":"e"}],"check":"5m","max":"1m"}`,
				"actions[0] wait check: longer than max 1m0s",
			},
		}
		for _, tc := range cases {
			if got := waitLines(t, "wait", tc.args); !reflect.DeepEqual(got, []string{tc.want}) {
				t.Errorf("Check of wait %s = %q, want %q", tc.args, got, tc.want)
			}
		}
	})
	t.Run("beside_complete_refused", func(t *testing.T) {
		t.Parallel()
		valid := `{"for":"x","until":[{"epic":"e"}]}`
		want := []string{"actions: a wait beside outcome complete; a complete plan holds no wait, so return outcome " +
			"wait, or drop the wait"}
		if got := waitLines(t, "complete", valid); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of a complete return with a wait = %q, want %q", got, want)
		}
	})
	t.Run("more_than_one_wait_refused", func(t *testing.T) {
		t.Parallel()
		valid := `{"for":"x","until":[{"epic":"e"}]}`
		second := "actions[1] wait: a second wait; a return holds one wait, so return one"
		if got := waitLines(t, "wait", valid, valid); !reflect.DeepEqual(got, []string{second}) {
			t.Errorf("Check of a return with two waits = %q, want %q", got, []string{second})
		}
		want := []string{
			"actions: a wait beside outcome complete; a complete plan holds no wait, so return outcome wait, or drop " +
				"the wait",
			second,
		}
		if got := waitLines(t, "complete", valid, valid); !reflect.DeepEqual(got, want) {
			t.Errorf("Check of a complete return with two waits = %q, want %q", got, want)
		}
	})
	t.Run("standing_wait_passes_park_check", func(t *testing.T) {
		t.Parallel()
		const reason = "workflow node check failed: boom"
		ctx := context.Background()
		nodePark := store.ChangeRow{Parked: reason, ParkClass: store.ParkClassNode}
		bare := json.RawMessage(
			`{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],` +
				`"outcome":"wait"}`,
		)
		want := []string{
			"actions: the epic is parked (" + reason + "); " +
				"return an action for the park, a wait, or a catastrophe question",
		}
		waiting := returnCheck(ctx, nodePark, store.Review{}, testResolver{}, true, nil)
		if got := waiting(t.Context(), bare); len(got) != 0 {
			t.Errorf("ReturnCheck of a return with no action or question under a standing wait = %q, want none", got)
		}
		unwaited := returnCheck(ctx, nodePark, store.Review{}, testResolver{}, false, nil)
		if got := unwaited(t.Context(), bare); !reflect.DeepEqual(got, want) {
			t.Errorf("ReturnCheck of a return with no action or question and no wait = %q, want %q", got, want)
		}
	})
}

// waitingStore is a Store whose epic holds a standing wait, so a check read through it keeps the park of the epic.
type waitingStore struct {
	Store
}

// StandingWait reports that the epic holds a standing wait.
func (waitingStore) StandingWait(context.Context, string) (store.Wait, bool, error) {
	return store.Wait{}, true, nil
}

// TestReadoptCheckKeepsTheStandingWaitsPark checks that the check a re-adopted step of a parked epic's running turn is
// restored with passes a return with no action and no question while a standing wait holds the epic, and refuses the
// same return without one.
func TestReadoptCheckKeepsTheStandingWaitsPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	const reason = "workflow node check failed: boom"
	if err := s.ParkEpic(ctx, runnerEpicID, store.ParkClassNode, reason, claimedAt()); err != nil {
		t.Fatalf("ParkEpic: %v", err)
	}
	claimRunnerTurn(t, s)
	bare := json.RawMessage(
		`{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],` +
			`"outcome":"wait"}`,
	)
	want := []string{
		"actions: the epic is parked (" + reason + "); " +
			"return an action for the park, a wait, or a catastrophe question",
	}

	waited, err := ReadoptCheck(waitingStore{Store: s}, testResolver{})(ctx, store.StepRow{ID: "step-1"})
	if err != nil || waited == nil {
		t.Fatalf("ReadoptCheck under a standing wait = nil check %v, error %v, want the plan check", waited == nil, err)
	}
	if got := waited(t.Context(), bare); len(got) != 0 {
		t.Errorf("check of a bare return under a standing wait = %q, want none", got)
	}
	unwaited, err := ReadoptCheck(s, testResolver{})(ctx, store.StepRow{ID: "step-1"})
	if err != nil || unwaited == nil {
		t.Fatalf("ReadoptCheck = nil check %v, error %v, want the plan check", unwaited == nil, err)
	}
	if got := unwaited(t.Context(), bare); !reflect.DeepEqual(got, want) {
		t.Errorf("check of a bare return with no wait = %q, want %q", got, want)
	}
}

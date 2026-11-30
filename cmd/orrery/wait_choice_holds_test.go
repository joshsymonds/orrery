package main

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestWaitChoiceHoldsCLI checks `orrery epic answer` with --check and --max. The flags reach AnswerEpic as the request's
// check and max, a refusal of a time for a choice that holds no wait returns with nothing printed, and the form names both
// flags.
func TestWaitChoiceHoldsCLI(t *testing.T) {
	t.Parallel()
	t.Run("times_passed_through", func(t *testing.T) {
		t.Parallel()
		cliFake := newRecordingEpics()
		_, _, err := runEpicCommand(t, cliFake, nil,
			"answer", epicTestID, "--id", "d2", "--question", "Q2", "--choice", "hold", "--check", "5m", "--max", "1h")
		if err != nil {
			t.Fatalf("epicCommand answer with --check 5m --max 1h = %v, want nil", err)
		}
		requests := cliFake.recorded()
		if len(requests) == 0 {
			t.Fatal("no request reached the epics, want AnswerEpic")
		}
		answer, ok := requests[0].(*v1.AnswerEpicRequest)
		if !ok {
			t.Fatalf("first request is %T, want *v1.AnswerEpicRequest", requests[0])
		}
		if answer.GetCheck() != "5m" || answer.GetMax() != "1h" {
			t.Errorf("AnswerEpic request check %q max %q, want 5m and 1h", answer.GetCheck(), answer.GetMax())
		}
	})
	t.Run("refusal_prints_nothing", func(t *testing.T) {
		t.Parallel()
		const message = "question 2 of epic " + epicTestID +
			": choice plain holds no wait, so its answer names no check or max"
		cliFake := newRecordingEpics()
		cliFake.err = connect.NewError(connect.CodeFailedPrecondition, errors.New(message))
		stdout, _, err := runEpicCommand(t, cliFake, nil,
			"answer", epicTestID, "--id", "d2", "--question", "Q2", "--choice", "plain", "--check", "5m")
		if want := "failed_precondition: " + message; err == nil || err.Error() != want {
			t.Fatalf("epicCommand answer error = %v, want the refusal %q", err, want)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})
	t.Run("form_names_the_flags", func(t *testing.T) {
		t.Parallel()
		_, _, err := runEpicCommand(t, newRecordingEpics(), nil, "answer", epicTestID)
		if _, ok := errors.AsType[usageError](err); !ok {
			t.Fatalf("epicCommand answer without --id = %v, want a usage error", err)
		}
		if !strings.Contains(err.Error(), "[--check D] [--max D]") {
			t.Errorf("usage error %q does not name the --check and --max flags", err)
		}
	})
}

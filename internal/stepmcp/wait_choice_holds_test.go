package stepmcp

import (
	"encoding/json"
	"errors"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestWaitChoiceHoldsEpicAnswer checks the change_answer tool's check and max. The tool passes them to AnswerEpic as the
// request's check and max, and a refusal of a time for a choice that holds no wait comes back as the tool's error text.
func TestWaitChoiceHoldsEpicAnswer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	t.Run("times_passed_through", func(t *testing.T) {
		t.Parallel()
		fake := &fakeEpics{answerReply: &v1.AnswerEpicResponse{Decision: &v1.EpicDecision{Id: "D3", Question: "Q2"}}}
		result, err := epicTableForTest(t, fake).Call(ctx, "change_answer", json.RawMessage(
			`{"changeId":"`+testEpicID+`","id":"D3","question":"Q2","choice":"hold","check":"5m","max":"1h"}`,
		))
		if err != nil {
			t.Fatalf("Table.Call: %v", err)
		}
		if result.IsError {
			t.Fatalf("change_answer returned an error: %s", result.Content[0].Text)
		}
		answers := fake.calls().answers
		if len(answers) != 1 {
			t.Fatalf("AnswerEpic calls = %d, want 1", len(answers))
		}
		if got := answers[0]; got.GetCheck() != "5m" || got.GetMax() != "1h" {
			t.Errorf("AnswerEpic request check %q max %q, want 5m and 1h", got.GetCheck(), got.GetMax())
		}
	})
	t.Run("refusal_comes_back_as_the_tool_text", func(t *testing.T) {
		t.Parallel()
		refusal := connect.NewError(connect.CodeFailedPrecondition, errors.New(
			"question 2 of epic "+testEpicID+": choice plain holds no wait, so its answer names no check or max",
		))
		fake := &fakeEpics{err: refusal}
		result, err := epicTableForTest(t, fake).Call(ctx, "change_answer", json.RawMessage(
			`{"changeId":"`+testEpicID+`","id":"D3","question":"Q2","choice":"plain","check":"5m"}`,
		))
		if err != nil {
			t.Fatalf("Table.Call = %v, want a refusal result", err)
		}
		want := "failed_precondition: question 2 of epic " + testEpicID +
			": choice plain holds no wait, so its answer names no check or max"
		if !result.IsError || len(result.Content) != 1 || result.Content[0].Text != want {
			t.Errorf("change_answer result = %+v, want the error text %q", result, want)
		}
	})
}

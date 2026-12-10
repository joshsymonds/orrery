package session

import "testing"

// TestErrorTurnEndNamesItsError checks that a turn end that ended in error carries the error's text in Error: the
// result text of a successful result that is_error, and the errors of an error result joined with "; ".
func TestErrorTurnEndNamesItsError(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(
		t,
		tr,
		`{"type":"result","subtype":"success","is_error":true,"result":"Prompt is too long","session_id":"session_1"}`,
		`{"type":"result","subtype":"error_during_execution","is_error":true,`+
			`"errors":["made-up failure","second made-up"],"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		TurnEnded{Subtype: "success", IsError: true, Result: "Prompt is too long", Error: "Prompt is too long"},
		TurnEnded{
			Subtype: "error_during_execution", IsError: true, Error: "made-up failure; second made-up",
		},
	})
}

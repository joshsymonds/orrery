package session

import "testing"

// A prompt the API refuses as too long comes back as an errored assistant message whose text is the refusal. Every
// block of that message carries the error, so the recorder can tell the refusal from work.
func TestPromptRefusedBlocksCarryTheAPIError(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(t, tr,
		`{"type":"assistant","message":{"id":"msg_refused","type":"message","role":"assistant","content":[`+
			`{"type":"text","text":"Prompt is too long"}]},`+
			`"error":"invalid_request","parent_tool_use_id":null,"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		AssistantError{Error: "invalid_request"},
		Block{
			Kind: BlockText, Role: "assistant", MessageID: "msg_refused", Text: "Prompt is too long",
			APIError: "invalid_request",
		},
	})
}

// The error belongs to the message that carries it alone: a plain message after an errored one has blocks with no
// APIError, and every block of the errored message has it.
func TestPromptRefusedPlainMessageAfterErroredOneCarriesNoAPIError(t *testing.T) {
	t.Parallel()
	tr := newTranslator()
	got := translateLines(t, tr,
		`{"type":"assistant","message":{"id":"msg_refused","type":"message","role":"assistant","content":[`+
			`{"type":"text","text":"first words"},{"type":"text","text":"second words"}]},`+
			`"error":"invalid_request","parent_tool_use_id":null,"session_id":"session_1"}`,
		`{"type":"assistant","message":{"id":"msg_plain","type":"message","role":"assistant","content":[`+
			`{"type":"text","text":"plain words"}]},`+
			`"parent_tool_use_id":null,"session_id":"session_1"}`,
	)
	requireEvents(t, got, []Event{
		AssistantError{Error: "invalid_request"},
		Block{
			Kind: BlockText, Role: "assistant", MessageID: "msg_refused", Text: "first words",
			APIError: "invalid_request",
		},
		Block{
			Kind: BlockText, Role: "assistant", MessageID: "msg_refused", Text: "second words",
			APIError: "invalid_request",
		},
		Block{Kind: BlockText, Role: "assistant", MessageID: "msg_plain", Text: "plain words"},
	})
}

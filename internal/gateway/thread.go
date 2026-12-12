package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
)

// A thread is Anthropic's server-side conversation state. Claude Code's create asks the server to keep a request's
// system, tools and messages under the answer's message id; its continue then sends only the messages after that id,
// with no system or tools, and the server rebuilds the rest. No upstream but Anthropic's keeps a thread, so a continue
// sent anywhere else arrives as a fragment the model answers without its instructions, its tools or its history.
const (
	threadField              = "thread"
	threadContinue           = "continue"
	errorCodeThreadUnsupport = "thread_unsupported_request"
	msgThreadUnsupported     = "gateway: the seat's upstream keeps no thread, so send the whole conversation"
)

// threadMarker is what a body that names a thread contains. A body without it is passed on without being decoded.
var threadMarker = []byte(`"thread"`)

// errorDetails is the details object an Anthropic error may carry. Claude Code reads its error_code to tell the thread
// errors apart.
type errorDetails struct {
	ErrorCode string `json:"error_code"`
}

// withoutThread returns body without its thread member, and reports whether that thread was a continue, which no
// removal can serve because the conversation it continues is not in the body. A body that names no thread, or is not a
// JSON object, is returned as it is, for its upstream to judge.
func withoutThread(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, threadMarker) {
		return body, false
	}

	var document map[string]json.RawMessage
	if err := json.Unmarshal(body, &document); err != nil {
		return body, false
	}
	raw, ok := document[threadField]
	if !ok {
		return body, false
	}

	var thread struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &thread); err == nil && thread.Type == threadContinue {
		return body, true
	}

	delete(document, threadField)
	stripped, err := json.Marshal(document)
	if err != nil {
		return body, false
	}

	return stripped, false
}

// refuseThreadContinue answers a thread continue sent to a seat whose upstream keeps no thread. Claude Code answers
// this error code by resending the turn with the whole conversation, and by sending that model no thread again for the
// rest of the session, so the refusal costs one round trip and no upstream call.
func (g *Gateway) refuseThreadContinue(ctx context.Context, w http.ResponseWriter, seatID string) {
	body, err := json.Marshal(errorEnvelope{
		Type: "error",
		Error: errorPayload{
			Type:    errorTypeInvalidRequest,
			Message: msgThreadUnsupported,
			Details: &errorDetails{ErrorCode: errorCodeThreadUnsupport},
		},
	})
	if err != nil {
		body = []byte(fallbackErrorBody)
	}

	w.Header().Set(headerContentType, "application/json")
	w.WriteHeader(http.StatusBadRequest)
	if _, writeErr := w.Write(body); writeErr != nil {
		g.logger.WarnContext(ctx, "client went away before the error reached it", slog.Any("error", writeErr))
	}
	g.logger.InfoContext(ctx, "gateway: refused a thread continue to a seat whose upstream keeps no thread",
		slog.String("seat", seatID))
}

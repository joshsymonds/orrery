package gateway_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The thread fields Claude Code sends. A create asks the server to keep the conversation; a continue sends only the
// messages after previous_message_id, with no system or tools, and asks the server to rebuild the rest from what it
// kept. The message id is invented.
const (
	threadCreate   = `"thread":{"type":"create"}`
	threadContinue = `"thread":{"type":"continue","previous_message_id":"msg_example"}`
)

// threadBody returns a request body naming model and carrying thread, with an example message.
func threadBody(model, thread string) string {
	return `{"model":"` + model + `","max_tokens":16,` + thread +
		`,"messages":[{"role":"user","content":"example"}]}`
}

// requireThreadUnsupported fails the test unless rec refuses a thread continue the way Claude Code recovers from: a
// 400 invalid_request_error whose details carry the error code thread_unsupported_request, with no upstream call.
func requireThreadUnsupported(t *testing.T, rec *httptest.ResponseRecorder, fake *fakeAnthropic) {
	t.Helper()

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d; want 400 for a thread continue to a seat whose upstream keeps no thread", rec.Code)
	}
	body := rec.Body.Bytes()
	var envelope struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Details struct {
				ErrorCode string `json:"error_code"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("error body %q is not JSON: %v", body, err)
	}
	if envelope.Type != "error" || envelope.Error.Type != "invalid_request_error" {
		t.Errorf("error body %s; want an Anthropic invalid_request_error", body)
	}
	if envelope.Error.Details.ErrorCode != "thread_unsupported_request" {
		t.Errorf("error code = %q; want thread_unsupported_request, which Claude Code answers by resending stateless",
			envelope.Error.Details.ErrorCode)
	}
	requireNoUpstream(t, fake)
}

// TestGatewayThreadContinueToInjectSeatRefused: an inject seat's upstream (the Codex translator, OpenRouter) keeps no
// Anthropic thread, so a continue would reach it as a fragment with no system or tools. The gateway refuses it with the
// error Claude Code resends the whole conversation for.
func TestGatewayThreadContinueToInjectSeatRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newCallerKeyGateway(t, fake.url(), writeKeyFile(t, exampleCallerKey), seatEnv(t))

	rec := postWithHeaders(t, gw, threadBody("model-one", threadContinue),
		map[string]string{patchbayKeyHeader: exampleCallerKey})

	requireThreadUnsupported(t, rec, fake)
}

// TestGatewayThreadContinueToSigV4SeatRefused: Bedrock keeps no Anthropic thread either.
func TestGatewayThreadContinueToSigV4SeatRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newBedrockGateway(t, fake.url(), bedrockCredentials, discardLogger())

	rec := postAsCaller(t, gw, "/v1/messages", threadBody("caller-model", threadContinue), nil)

	requireThreadUnsupported(t, rec, fake)
}

// TestGatewayThreadContinueWithoutCallerKeyRefusedForKey: the caller key is judged first, so a caller without it learns
// nothing about the seat's threads.
func TestGatewayThreadContinueWithoutCallerKeyRefusedForKey(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newCallerKeyGateway(t, fake.url(), writeKeyFile(t, exampleCallerKey), seatEnv(t))

	rec := postWithHeaders(t, gw, threadBody("model-one", threadContinue), nil)

	requireCallerKeyRefusal(t, rec, fake)
}

// TestGatewayThreadCreateToInjectSeatSentWithoutThread: a create carries the whole conversation, so an inject seat
// serves it, without the thread field its upstream does not know.
func TestGatewayThreadCreateToInjectSeatSentWithoutThread(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newCallerKeyGateway(t, fake.url(), writeKeyFile(t, exampleCallerKey), seatEnv(t))

	rec := postWithHeaders(t, gw, threadBody("model-one", threadCreate),
		map[string]string{patchbayKeyHeader: exampleCallerKey})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want the upstream's 200", rec.Code)
	}
	got := onlyRequest(t, fake)
	if thread := bodyField(t, got.body, "thread"); thread != "" {
		t.Errorf("upstream got thread %s; want the field removed", thread)
	}
	if model := bodyField(t, got.body, "model"); model != `"example-model"` {
		t.Errorf("upstream got model %s; want the seat's \"example-model\"", model)
	}
	if messages := bodyField(t, got.body, "messages"); messages != `[{"role":"user","content":"example"}]` {
		t.Errorf("upstream got messages %s; want the caller's conversation kept", messages)
	}
}

// TestGatewayThreadCreateToSigV4SeatSentWithoutThread: Bedrock gets a create's conversation without the thread field.
func TestGatewayThreadCreateToSigV4SeatSentWithoutThread(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newBedrockGateway(t, fake.url(), bedrockCredentials, discardLogger())

	rec := postAsCaller(t, gw, "/v1/messages", threadBody("caller-model", threadCreate), nil)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 for a sigv4 seat that answers", rec.Code)
	}
	got := onlyRequest(t, fake)
	if thread := bodyField(t, got.body, "thread"); thread != "" {
		t.Errorf("upstream got thread %s; want the field removed", thread)
	}
	if messages := bodyField(t, got.body, "messages"); messages != `[{"role":"user","content":"example"}]` {
		t.Errorf("upstream got messages %s; want the caller's conversation kept", messages)
	}
}

// TestGatewayThreadContinueToForwardSeatRelayed: Anthropic keeps threads, so a forward seat relays a continue with its
// thread field as the caller sent it.
func TestGatewayThreadContinueToForwardSeatRelayed(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newCallerKeyGateway(t, fake.url(), writeKeyFile(t, exampleCallerKey), seatEnv(t))

	body := threadBody("example-plain-model", threadContinue)
	rec := postWithHeaders(t, gw, body, map[string]string{"Authorization": "Bearer example-caller-token"})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want the upstream's 200", rec.Code)
	}
	got := onlyRequest(t, fake)
	if !bytes.Equal(got.body, []byte(body)) {
		t.Errorf("upstream got body %s; want the caller's %s unchanged", got.body, body)
	}
}

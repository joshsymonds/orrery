package enginehost

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestOldNoticeCallsGoneEngine checks that orreryd's engine handler no longer serves the Notices calls. It builds the
// handler the way the session socket mounts it, and POSTs each call to its path. Each answers what a POST to a path the
// handler never served answers: the same status and the same body.
func TestOldNoticeCallsGoneEngine(t *testing.T) {
	t.Parallel()
	handler := NewHandler(ServeConfig{})

	want := postEngineJSON(t, handler, "/orrery.engine.v1.Nowhere/Call")
	if want.Code != http.StatusNotFound {
		t.Fatalf("POST /orrery.engine.v1.Nowhere/Call: status = %d, want %d for a path the handler never served",
			want.Code, http.StatusNotFound)
	}
	for _, call := range []string{"Watch", "Seen", "List", "ReadAll"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			path := "/orrery.engine.v1.Notices/" + call
			got := postEngineJSON(t, handler, path)
			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Fatalf("POST %s: status = %d, body = %q; want status %d, body %q as for a path the handler never "+
					"served", path, got.Code, got.Body.String(), want.Code, want.Body.String())
			}
		})
	}
}

// postEngineJSON POSTs an empty JSON object to path on handler and returns the recorded response.
func postEngineJSON(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

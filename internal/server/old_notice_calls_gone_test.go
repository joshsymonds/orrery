package server_test

import (
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/joshsymonds/orrery/internal/server"
)

// TestOldNoticeCallsGoneServe checks that serve no longer serves the orrery.v1.Notices calls. It builds the handler the
// way serve mounts it, over a fake orreryd Engine, and POSTs each call to its path. Each answers what a POST to a path
// serve never served answers: the same status and the same body.
func TestOldNoticeCallsGoneServe(t *testing.T) {
	t.Parallel()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Engine: newFakeOrreryd(t, &fakeEngine{}),
		Web:    fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	header := connectHeader(allowedLogin, "application/json", true)
	want := serve(t, handler, http.MethodPost, "/orrery.v1.Nowhere/Call", header, "{}")
	if want.Code != http.StatusNotFound {
		t.Fatalf("POST /orrery.v1.Nowhere/Call: status = %d, want %d for a path serve never served",
			want.Code, http.StatusNotFound)
	}
	for _, call := range []string{"Watch", "Seen", "List", "ReadAll"} {
		t.Run(call, func(t *testing.T) {
			t.Parallel()
			path := "/orrery.v1.Notices/" + call
			rec := serve(t, handler, http.MethodPost, path, header, "{}")
			if rec.Code != want.Code || rec.Body.String() != want.Body.String() {
				t.Fatalf("POST %s: status = %d, body = %q; want status %d, body %q as for a path serve never served",
					path, rec.Code, rec.Body.String(), want.Code, want.Body.String())
			}
		})
	}
}

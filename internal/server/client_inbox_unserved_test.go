package server_test

import (
	"net/http"
	"testing"

	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// unservedConnectPath is a Connect path no service serves, so the mux answers it 404. The client inbox's paths must answer
// as it does until a later contract serves them.
const unservedConnectPath = "/orrery.v1.Nothing/Call"

// TestClientInboxUnservedPaths proves that the client inbox's orrery.v1 calls are not served yet: without an allowed
// login each answers 403, and with the allowed login, the client header and a Connect content type each answers what an
// unserved path answers.
func TestClientInboxUnservedPaths(t *testing.T) {
	t.Parallel()
	handler := newHandler(t, newTmuxClient(t))
	paths := []struct {
		name string
		path string
	}{
		{name: "orrery.v1.Devices.Register", path: orreryv1connect.DevicesRegisterProcedure},
		{name: "orrery.v1.Inbox.Take", path: orreryv1connect.InboxTakeProcedure},
		{name: "orrery.v1.Inbox.Ack", path: orreryv1connect.InboxAckProcedure},
		{name: "orrery.v1.Inbox.Send", path: orreryv1connect.InboxSendProcedure},
		{name: "orrery.v1.Inbox.List", path: orreryv1connect.InboxListProcedure},
	}
	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, login := range []string{"", otherLogin} {
				rec := serve(t, handler, http.MethodPost, tc.path,
					connectHeader(login, "application/proto", true), "")
				if rec.Code != http.StatusForbidden {
					t.Fatalf("POST %s with login %q: status = %d, want 403", tc.path, login, rec.Code)
				}
			}

			got := serve(t, handler, http.MethodPost, tc.path,
				connectHeader(allowedLogin, "application/proto", true), "")
			want := serve(t, handler, http.MethodPost, unservedConnectPath,
				connectHeader(allowedLogin, "application/proto", true), "")
			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Fatalf("POST %s past the login check: status %d body %q, want the unserved path's status %d body %q",
					tc.path, got.Code, got.Body.String(), want.Code, want.Body.String())
			}
		})
	}
}

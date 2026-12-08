package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// TestClientInboxUnservedPaths proves the client inbox's orrery.v1 calls past the login check. Without an allowed login
// each path answers 403. With the allowed login, Send and List answer unavailable: serve forwards each to orreryd,
// and this handler has no session socket to forward to.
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
		})
	}

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	if _, err := orreryv1connect.NewInboxClient(httpClient, srv.URL).Send(
		t.Context(), connect.NewRequest(&orreryv1.InboxSendRequest{}),
	); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("Inbox.Send with the allowed login: %v, want unavailable", err)
	}
	if _, err := orreryv1connect.NewInboxClient(httpClient, srv.URL).List(
		t.Context(), connect.NewRequest(&orreryv1.InboxListRequest{}),
	); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("Inbox.List with the allowed login: %v, want unavailable", err)
	}
}

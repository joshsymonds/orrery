package server_test

import (
	"net/http"
	"testing"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/server"
)

// TestOldSendCallsGoneAnswersUnserved proves that the four calls the client inbox's Inbox.Send replaced are no longer
// served. Through serve, with the allowed login and a registered device, each path answers 404, the Connect mux's
// answer to a procedure it does not serve.
func TestOldSendCallsGoneAnswersUnserved(t *testing.T) {
	t.Parallel()
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin},
		Tmux:   newTmuxClient(t),
		Push:   newPushStore(t),
		Devices: fakeDevices{
			guardRegisteredDevice: {ID: guardRegisteredDevice, User: allowedLogin},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	calls := []struct {
		name string
		path string
	}{
		{name: "Epics.Answer", path: "/orrery.v1.Epics/Answer"},
		{name: "Designs.Answer", path: "/orrery.v1.Designs/Answer"},
		{name: "Designs.Say", path: "/orrery.v1.Designs/Say"},
		{name: "Contracts.Answer", path: "/orrery.v1.Contracts/Answer"},
	}
	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			header := connectHeader(allowedLogin, "application/proto", true)
			header.Set(clientinbox.HeaderDevice, guardRegisteredDevice)
			rec := serve(t, handler, http.MethodPost, tc.path, header, "")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("POST %s: status = %d, want 404 for a call no longer served", tc.path, rec.Code)
			}
		})
	}
}

package server_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// TestOldSendCallsGonePaneSendsRefused sends a text and a key to a host's pane through serve, as an allowed login and a
// registered device. Each is refused unimplemented with a message that names Inbox.Send, and the Hosts client of the
// controller sees no call, so no Work is queued.
func TestOldSendCallsGonePaneSendsRefused(t *testing.T) {
	t.Parallel()
	fleet := &hostsRecorder{}
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		Tmux:     newTmuxClient(t),
		Push:     newPushStore(t),
		HostName: routingController,
		Hosts:    []string{routingHost},
		Fleet:    hostsFleet(t, fleet),
		NewTimer: neverTimer,
		Devices: fakeDevices{
			guardRegisteredDevice: {ID: guardRegisteredDevice, User: allowedLogin},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	hc := &http.Client{Transport: deviceGuardTransport{base: http.DefaultTransport, login: allowedLogin}}
	panes := orreryv1connect.NewPanesClient(hc, srv.URL)

	calls := []struct {
		name string
		call func() error
	}{
		{"Panes.SendText", func() error {
			_, err := panes.SendText(t.Context(), withDevice(&orreryv1.SendTextRequest{
				Pane: routingPane, Text: routedText, Host: routingHost,
			}, guardRegisteredDevice))
			return err
		}},
		{"Panes.SendKeys", func() error {
			_, err := panes.SendKeys(t.Context(), withDevice(&orreryv1.SendKeysRequest{
				Pane: routingPane, Keys: []string{"Escape"}, Host: routingHost,
			}, guardRegisteredDevice))
			return err
		}},
	}
	for _, c := range calls {
		var connectErr *connect.Error
		err := c.call()
		want := c.name + " is not served; send through Inbox.Send"
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnimplemented ||
			connectErr.Message() != want {
			t.Fatalf("%s = %v, want unimplemented %q", c.name, err, want)
		}
	}
	if got := fleet.namedHosts(); len(got) != 0 {
		t.Fatalf("the Hosts client saw calls naming %v, want none: serve queues no send", got)
	}
}

// TestOldSendCallsGoneControlSayAndAnswer makes Control.Say and Control.Answer through serve with the requests that
// `orrery session --url` sends for say and answer, which name no prompt id. The engine receives each request, and each
// call answers as it did: with an empty Say and an empty Answer.
func TestOldSendCallsGoneControlSayAndAnswer(t *testing.T) {
	t.Parallel()
	fake := &fakeEngine{}
	control := controlClient(t, newControlHandler(t, newFakeOrreryd(t, fake), 0))

	say, err := control.Say(t.Context(), connect.NewRequest(&orreryv1.SayRequest{Id: "s1", Text: "hello there"}))
	if err != nil {
		t.Fatalf("Control.Say: %v", err)
	}
	if !proto.Equal(say.Msg, &orreryv1.SayResponse{}) {
		t.Fatalf("Control.Say = %v, want an empty response", say.Msg)
	}
	answer, err := control.Answer(t.Context(), connect.NewRequest(&orreryv1.AnswerRequest{
		Id: "s1", RequestId: "q-3", Answer: "Option B",
	}))
	if err != nil {
		t.Fatalf("Control.Answer: %v", err)
	}
	if !proto.Equal(answer.Msg, &orreryv1.AnswerResponse{}) {
		t.Fatalf("Control.Answer = %v, want an empty response", answer.Msg)
	}

	want := []proto.Message{
		&enginev1.SayRequest{Id: "s1", Text: "hello there", Client: client},
		&enginev1.AnswerRequest{Id: "s1", RequestId: "q-3", Answer: "Option B"},
	}
	got := fake.recorded()
	if len(got) != len(want) {
		t.Fatalf("the engine received %d requests, want %d", len(got), len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("engine request %d = %v, want %v", i, got[i], want[i])
		}
	}
}

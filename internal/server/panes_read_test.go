package server_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
)

// readFixtureAt is the synthetic read time the read tests fix as the node's clock, in unix seconds.
const readFixtureAt int64 = 1600000000

// readClock is the clock the read tests give the node: every read is dated at readFixtureAt.
func readClock() time.Time {
	return time.Unix(readFixtureAt, 0)
}

// readClient serves handler on an httptest server and returns a generated Panes client whose requests carry
// allowedLogin and the client header. It speaks Connect's JSON codec when protoJSON is set, else the default codec.
func readClient(t *testing.T, handler http.Handler, protoJSON bool) orreryv1connect.PanesClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	var opts []connect.ClientOption
	if protoJSON {
		opts = append(opts, connect.WithProtoJSON())
	}
	return orreryv1connect.NewPanesClient(httpClient, srv.URL, opts...)
}

func TestPanesReadReportsScreenAndConversation(t *testing.T) {
	t.Parallel()

	codecs := []struct {
		name      string
		protoJSON bool
	}{
		{"default codec", false},
		{"proto JSON", true},
	}
	for _, codec := range codecs {
		t.Run(codec.name, func(t *testing.T) {
			t.Parallel()
			tmux := newTmuxServer(t)
			pane := conversationPane(t, tmux, liveOptions(writeConversation(t, 1)))
			reports := &hostReports{}
			client := readClient(t, hostPanesMux(server.HostPanesConfig{
				Tmux: tmux, Host: "synthetic-host", Now: readClock, NewTimer: neverTimer, Read: reports.reportRead,
			}), codec.protoJSON)
			one := []readCall{{pane: pane, at: readFixtureAt}}

			if _, err := client.Screen(
				t.Context(),
				connect.NewRequest(&orreryv1.ScreenRequest{Pane: pane}),
			); err != nil {
				t.Fatalf("Panes.Screen: %v", err)
			}
			if got := reports.readCalls(); !slices.Equal(got, one) {
				t.Fatalf("Panes.Screen reports = %+v, want %+v", got, one)
			}
			got, err := client.Conversation(t.Context(), connect.NewRequest(&orreryv1.ConversationRequest{Pane: pane}))
			if err != nil {
				t.Fatalf("Panes.Conversation: %v", err)
			}
			if got.Msg.GetOrigin() != synthOrigin {
				t.Fatalf("Panes.Conversation origin = %q, want %q", got.Msg.GetOrigin(), synthOrigin)
			}
			if calls := reports.readCalls(); !slices.Equal(calls, []readCall{one[0], one[0]}) {
				t.Fatalf("reports after Panes.Conversation = %+v, want one more of %+v", calls, one)
			}
		})
	}
}

func TestPanesReadReportsNothingWhenRefused(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	// A live pane keeps the server running, so the absent pane is absent from a listing that has panes.
	conversationPane(t, tmux, liveOptions(writeConversation(t, 1)))
	cases := []struct {
		name string
		pane string
	}{
		{"absent pane", "%999999"},
		{"malformed pane id", "abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			reports := &hostReports{}
			client := panesClient(t, hostPanesMux(server.HostPanesConfig{
				Tmux: tmux, Host: "synthetic-host", Now: readClock, NewTimer: neverTimer, Read: reports.reportRead,
			}))

			_, err := client.Screen(t.Context(), connect.NewRequest(&orreryv1.ScreenRequest{Pane: c.pane}))
			if err == nil {
				t.Fatalf("Panes.Screen(%q) succeeded, want a refusal", c.pane)
			}
			_, err = client.Conversation(t.Context(),
				connect.NewRequest(&orreryv1.ConversationRequest{Pane: c.pane}))
			if err == nil {
				t.Fatalf("Panes.Conversation(%q) succeeded, want a refusal", c.pane)
			}
			if calls := reports.readCalls(); len(calls) != 0 {
				t.Fatalf("reports = %+v, want none for refused calls", calls)
			}
		})
	}
}

func TestPanesReadNilReporterStillAnswers(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	pane := conversationPane(t, tmux, liveOptions(writeConversation(t, 1)))
	client := hostPanesClient(t, tmux, "synthetic-host")

	if _, err := client.Screen(t.Context(), connect.NewRequest(&orreryv1.ScreenRequest{Pane: pane})); err != nil {
		t.Fatalf("Panes.Screen: %v", err)
	}
	got, err := client.Conversation(t.Context(), connect.NewRequest(&orreryv1.ConversationRequest{Pane: pane}))
	if err != nil {
		t.Fatalf("Panes.Conversation: %v", err)
	}
	if got.Msg.GetOrigin() != synthOrigin {
		t.Fatalf("Panes.Conversation origin = %q, want %q", got.Msg.GetOrigin(), synthOrigin)
	}
}

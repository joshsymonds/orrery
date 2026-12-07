package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/conversation"
	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

const (
	// sendsPromptText is the text of the prompt the echo test's transcript holds, and of the send that echoes it.
	sendsPromptText = "synthetic phone prompt"
	// sendsPromptAt is the unix second the echo test's prompt is stamped at, which its send is recorded at too.
	sendsPromptAt = 1_800_000_000
	// sendsClient is the client of the echo test's send, which the prompt is marked with.
	sendsClient = "synthetic phone"
)

// paneSendsFleet is the controller's Fleet service of the echo test, a fake that serves PaneSends. Each PaneSends
// request is recorded in calls, and answered with sends, or refused with err when err is set. Its other RPCs are
// unimplemented.
type paneSendsFleet struct {
	fleetv1connect.UnimplementedFleetHandler
	mu    sync.Mutex
	calls []*fleetv1.PaneSendsRequest
	sends []*fleetv1.PaneSend
	err   error
}

// PaneSends records the request, and answers with the fake's sends, or with its error.
func (f *paneSendsFleet) PaneSends(
	_ context.Context, req *connect.Request[fleetv1.PaneSendsRequest],
) (*connect.Response[fleetv1.PaneSendsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&fleetv1.PaneSendsResponse{Sends: f.sends}), nil
}

// recorded returns the PaneSends requests the fake has received, oldest first.
func (f *paneSendsFleet) recorded() []*fleetv1.PaneSendsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// serveFleet serves fake as the controller's Fleet service over httptest, and returns the client that dials it. The
// server closes at cleanup.
func serveFleet(t *testing.T, fake fleetv1connect.FleetHandler) fleetv1connect.FleetClient {
	t.Helper()
	path, handler := fleetv1connect.NewFleetHandler(fake)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fleetv1connect.NewFleetClient(srv.Client(), srv.URL)
}

// echoPromptLine returns the transcript line of a prompt with text, stamped at the unix second at.
func echoPromptLine(text string, at int64) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%q}}`+"\n",
		time.Unix(at, 0).UTC().Format(time.RFC3339), text)
}

// TestControllerPanesThroughNodeEchoNodeMarksFromFleet reads a node's sends through the controller's PaneSends. The
// node's sends reader asks for the pane and range it is given and returns the sends the fake answers. A refusal as
// unavailable or unimplemented reads as store.ErrUnavailable, and any other refusal does not. The node's panes carry
// the reader into their echo marking, so the prompt of a pane takes the client of the send the controller holds.
func TestControllerPanesThroughNodeEchoNodeMarksFromFleet(t *testing.T) {
	t.Run("reader asks for the pane and range", func(t *testing.T) {
		fake := &paneSendsFleet{sends: []*fleetv1.PaneSend{{Text: "hello", Client: sendsClient, At: 150}}}
		sends := nodeSends(serveFleet(t, fake))
		got, err := sends(t.Context(), "%7", 100, 200)
		if err != nil {
			t.Fatalf("sends: %v", err)
		}
		want := []conversation.Send{{Text: "hello", Client: sendsClient, At: 150}}
		if !slices.Equal(got, want) {
			t.Errorf("sends = %v, want %v", got, want)
		}
		calls := fake.recorded()
		if len(calls) != 1 || calls[0].GetPane() != "%7" || calls[0].GetFrom() != 100 || calls[0].GetTo() != 200 {
			t.Errorf("PaneSends calls = %v, want one call for pane %%7 from 100 to 200", calls)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		unavailable := connect.NewError(connect.CodeUnavailable, errors.New("pane sends unavailable"))
		internal := connect.NewError(connect.CodeInternal, errors.New("read failed"))
		tests := []struct {
			name            string
			fake            fleetv1connect.FleetHandler
			wantUnavailable bool
		}{
			{
				name:            "unavailable",
				fake:            &paneSendsFleet{err: unavailable},
				wantUnavailable: true,
			},
			{
				// A controller of an older build has no PaneSends, so it answers every call unimplemented.
				name:            "unimplemented",
				fake:            fleetv1connect.UnimplementedFleetHandler{},
				wantUnavailable: true,
			},
			{
				name:            "other error",
				fake:            &paneSendsFleet{err: internal},
				wantUnavailable: false,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				sends := nodeSends(serveFleet(t, tt.fake))
				_, err := sends(t.Context(), "%7", 100, 200)
				if err == nil {
					t.Fatal("sends = nil error, want a refusal")
				}
				if got := errors.Is(err, store.ErrUnavailable); got != tt.wantUnavailable {
					t.Errorf("errors.Is(err, store.ErrUnavailable) = %v for %v, want %v", got, err, tt.wantUnavailable)
				}
			})
		}
	})
	t.Run("node panes mark the echo from the fleet", func(t *testing.T) {
		server, pane := nodeAgentTmux(t)
		socket := tmuxSocketPath(t, server)
		transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
		exectest.WriteFile(t, transcript, []byte(echoPromptLine(sendsPromptText, sendsPromptAt)), 0o600)
		tmux, err := tmuxctl.New(server)
		if err != nil {
			t.Fatalf("tmuxctl.New: %v", err)
		}
		// The pane is a live session once it has a state, and a transcript to read. The host writes both from the
		// session registry, and the test writes them as the host would.
		for _, option := range []struct{ name, value string }{
			{protocol.OptionState, string(protocol.StateWorking)},
			{protocol.OptionTranscript, transcript},
		} {
			if _, err := tmux.Run(t.Context(), "set-option", "-p", "-t", pane, option.name, option.value); err != nil {
				t.Fatalf("set %s of pane %s: %v", option.name, pane, err)
			}
		}
		sent := &fleetv1.PaneSend{Text: sendsPromptText, Client: sendsClient, At: sendsPromptAt}
		fake := &paneSendsFleet{sends: []*fleetv1.PaneSend{sent}}
		claude := filepath.Join(t.TempDir(), "claude")
		exectest.WriteFile(t, claude, []byte("#!/bin/sh\nexit 0\n"), 0o700)
		logs := newNodeAgentLog(t)
		cfg := nodeConfig{server: tmuxctl.Server{Socket: socket}}
		cfg.seams = nodeSeams{now: seenTime, viewer: seenViewer}
		getenv := envFrom(map[string]string{"HOME": t.TempDir()})
		local := localSockets{fleet: serveFleet(t, fake), logger: logs.logger()}
		host, err := nodePanes(t.Context(), cfg, claude, logs.logger(), getenv, local)
		if err != nil {
			t.Fatalf("nodePanes: %v", err)
		}
		panes := httptest.NewServer(host.Handler())
		t.Cleanup(panes.Close)
		client := orreryv1connect.NewPanesClient(panes.Client(), panes.URL)
		resp, err := client.Conversation(t.Context(), connect.NewRequest(&orreryv1.ConversationRequest{Pane: pane}))
		if err != nil {
			t.Fatalf("Panes.Conversation: %v", err)
		}

		var prompt *orreryv1.ConversationItem
		for _, item := range resp.Msg.GetItems() {
			if item.GetKind() == "prompt" {
				prompt = item
			}
		}
		if prompt == nil {
			t.Fatalf("the conversation holds no prompt: %v", resp.Msg.GetItems())
		}
		if prompt.GetClient() != sendsClient {
			t.Errorf("prompt client = %q, want %q: the node's echo marking did not read the fleet's sends",
				prompt.GetClient(), sendsClient)
		}
		calls := fake.recorded()
		if len(calls) == 0 {
			t.Fatal("PaneSends was never asked")
		}
		for _, call := range calls {
			if call.GetPane() != pane || call.GetFrom() > sendsPromptAt || call.GetTo() < sendsPromptAt {
				t.Errorf("PaneSends asked for pane %s from %d to %d, want pane %s with the prompt at %d inside",
					call.GetPane(), call.GetFrom(), call.GetTo(), pane, sendsPromptAt)
			}
		}
	})
}

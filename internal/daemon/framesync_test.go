package daemon_test

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestFrameSyncUnchangedFrameUpdatesRow(t *testing.T) {
	srv := startServer(t)
	transitions := make(chan daemon.Transition, 4)
	updates := make(chan daemon.PaneUpdate)
	serve(t, daemon.Config{
		Server:    srv.server,
		Updates:   updates,
		Observers: []daemon.Observer{func(transition daemon.Transition) { transitions <- transition }},
	})

	first := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	first.SessionID = "synthetic-session-1"
	first.Transcript = "/synthetic/transcripts/one.jsonl"
	applyUpdate(updates, first)
	wantOption(t, srv, protocol.OptionClaudeSession, "synthetic-session-1")
	wantOption(t, srv, protocol.OptionTranscript, "/synthetic/transcripts/one.jsonl")
	if got := drain(transitions); len(got) != 1 {
		t.Fatalf("first update observed %d transitions, want 1", len(got))
	}

	next := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	next.SessionID = "synthetic-session-2"
	next.Transcript = "/synthetic/transcripts/two.jsonl"
	applyUpdate(updates, next)
	wantOption(t, srv, protocol.OptionClaudeSession, "synthetic-session-2")
	wantOption(t, srv, protocol.OptionTranscript, "/synthetic/transcripts/two.jsonl")
	if got := drain(transitions); len(got) != 0 {
		t.Fatalf("unchanged update observed %d transitions, want 0: %+v", len(got), got)
	}
}

func TestFrameSyncObserversReceiveEachTransitionOnce(t *testing.T) {
	srv := startServer(t)
	transitions := make(chan daemon.Transition, 16)
	updates := make(chan daemon.PaneUpdate)
	serve(t, daemon.Config{
		Server:    srv.server,
		Updates:   updates,
		Observers: []daemon.Observer{func(transition daemon.Transition) { transitions <- transition }},
	})

	unbound := registryPaneUpdate(t, srv, paneregistry.StatusIdle, "", registryPrompt)
	unbound.Unbound = true
	steps := []struct {
		name   string
		update daemon.PaneUpdate
		want   [][2]protocol.State // nil when the update changes no state
	}{
		{"prompt submitted", registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt),
			[][2]protocol.State{{"", protocol.StateWorking}}},
		{"prompt repeated", registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt), nil},
		{"permission requested", registryPaneUpdate(t, srv, paneregistry.StatusWaiting,
			paneregistry.WaitingPermission, registryPrompt, registryBash),
			[][2]protocol.State{{protocol.StateWorking, protocol.StateWaiting}}},
		{"stopped", registryPaneUpdate(t, srv, paneregistry.StatusIdle, "", registryPrompt, registryFinal),
			[][2]protocol.State{{protocol.StateWaiting, protocol.StateDone}}},
		{"session ended", unbound, [][2]protocol.State{{protocol.StateDone, ""}}},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			applyUpdate(updates, step.update)
			observed := drain(transitions)
			got := make([][2]protocol.State, 0, len(observed))
			for _, transition := range observed {
				if transition.PaneID != srv.pane {
					t.Fatalf("transition pane = %s, want %s", transition.PaneID, srv.pane)
				}
				got = append(got, [2]protocol.State{transition.From, transition.To})
			}
			if !slices.Equal(got, step.want) {
				t.Fatalf("transitions = %v, want %v", got, step.want)
			}
		})
	}
}

package server_test

import (
	"testing"

	"connectrpc.com/connect"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

func TestPaneExpectedSession(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	pane, file := startInputPane(t, tmux, "connect", synthScreen)
	for name, value := range liveOptions(writeNewestTranscript(t)) {
		if err := tmux.SetPaneOption(t.Context(), pane, name, value); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "current"); err != nil {
		t.Fatal(err)
	}
	client := hostPanesClient(t, tmux, "synthetic-host")
	send := func(session string) error {
		_, err := client.SendText(
			ctx,
			connect.NewRequest(&vadav1.SendTextRequest{Pane: pane, Text: synthText, ExpectedSession: session}),
		)
		return err
	}
	keys := func(session string) error {
		_, err := client.SendKeys(
			ctx,
			connect.NewRequest(&vadav1.SendKeysRequest{Pane: pane, Keys: []string{"K"}, ExpectedSession: session}),
		)
		return err
	}
	seen := func(session string) error {
		_, err := client.MarkSeen(
			ctx,
			connect.NewRequest(&vadav1.MarkSeenRequest{Pane: pane, ExpectedSession: session}),
		)
		return err
	}
	_, pullErr := client.PullQueued(
		ctx,
		connect.NewRequest(&vadav1.PullQueuedRequest{Pane: pane, ExpectedSession: "old"}),
	)
	for name, err := range map[string]error{"pull": pullErr, "keys": keys("old"), "text": send("old"), "seen": seen("old")} {
		if connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("stale %s = %v, want aborted", name, err)
		}
	}
	// Rebind the pane immediately after tmux has produced a matching listing. Each action
	// must read the owner again before acting, including after acquiring its lock.
	hook := "set-option -p -t " + pane + " " + protocol.OptionID + " replacement"
	if _, err := tmux.Run(ctx, "set-hook", "-g", "after-list-panes", hook); err != nil {
		t.Fatal(err)
	}
	for name, action := range map[string]func(string) error{"keys": keys, "text": send, "seen": seen} {
		if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "original"); err != nil {
			t.Fatal(err)
		}
		if err := action("original"); connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("%s after owner change = %v, want aborted", name, err)
		}
	}
	if _, err := tmux.Run(ctx, "set-hook", "-gu", "after-list-panes"); err != nil {
		t.Fatal(err)
	}
	if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "current"); err != nil {
		t.Fatal(err)
	}
	if value, set, err := tmux.PaneOption(ctx, pane, protocol.OptionSeen); err != nil || set {
		t.Fatalf("stale seen = %q, %v, want unset", value, err)
	}
	pqAssertQuiet(t, tmux, pane, file)
	if err := seen("current"); err != nil {
		t.Fatal(err)
	}
	if value, set, err := tmux.PaneOption(ctx, pane, protocol.OptionSeen); err != nil || !set || value == "" {
		t.Fatalf("seen = %q, %v, want timestamp", value, err)
	}
	if err := keys("current"); err != nil {
		t.Fatal(err)
	}
	if err := send("current"); err != nil {
		t.Fatal(err)
	}
	awaitInput(t, paneExited(t, tmux, pane), file, pqMarker+"K\x1b[200~"+synthText+"\x1b[201~\r")
}

package server_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/waittest"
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
	// Rebind after a matching listing, then later during each action.
	hook := "set-option -p -t " + pane + " " + protocol.OptionID + " replacement"
	read := int64(123)
	seenUpTo := func(session string) error {
		_, err := client.MarkSeen(ctx, connect.NewRequest(&vadav1.MarkSeenRequest{
			Pane: pane, ExpectedSession: session, ReadUpTo: &read,
		}))
		return err
	}
	for _, tc := range []struct {
		event  string
		action func(string) error
	}{
		{"after-list-panes", keys},
		{"after-list-panes", send},
		{"after-list-panes", seen},
		{"after-display-message", keys},
		{"after-set-buffer", send},
		{"after-show-options", seenUpTo},
	} {
		if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "original"); err != nil {
			t.Fatal(err)
		}
		if _, err := tmux.Run(ctx, "set-hook", "-g", tc.event, hook); err != nil {
			t.Fatal(err)
		}
		if err := tc.action("original"); connect.CodeOf(err) != connect.CodeAborted {
			t.Errorf("rebound %s = %v, want aborted", tc.event, err)
		}
		if _, err := tmux.Run(ctx, "set-hook", "-gu", tc.event); err != nil {
			t.Fatal(err)
		}
	}
	if buffers, err := tmux.Run(ctx, "list-buffers", "-F", "#{buffer_name}"); err != nil || buffers != "" {
		t.Fatalf("refused paste left buffers %q, %v", buffers, err)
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

func TestPullQueuedReboundDuringCapture(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t, pqLine(t, "enqueue", "alpha", ""))
	pane, file := pqPane(t, tmux, "queued", pqDim, transcript)
	client := hostPanesClient(t, tmux, "synthetic-host")
	if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, "original"); err != nil {
		t.Fatal(err)
	}
	hook := "set-option -p -t " + pane + " " + protocol.OptionID + " replacement"
	if _, err := tmux.Run(t.Context(), "set-hook", "-g", "after-capture-pane", hook); err != nil {
		t.Fatal(err)
	}
	if got := pqWait(t, pqCall(t, client, pane, "original")); connect.CodeOf(got.err) != connect.CodeAborted {
		t.Errorf("rebound pull = %v, want aborted", got.err)
	}
	pqAssertQuiet(t, tmux, pane, file)
}

func TestTypedReplyReboundBeforeEnter(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	pane, file := startTypingPane(t, tmux, "typed")
	client := hostPanesClient(t, tmux, "synthetic-host")
	ctx := t.Context()
	if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "original"); err != nil {
		t.Fatal(err)
	}
	hook := "set-option -p -t " + pane + " " + protocol.OptionID + " replacement"
	if _, err := tmux.Run(ctx, "set-hook", "-g", "after-send-keys", hook); err != nil {
		t.Fatal(err)
	}
	const literal = "it's #{pane_id} $HOME;"
	_, err := client.SendText(ctx, connect.NewRequest(&vadav1.SendTextRequest{
		Pane: pane, ExpectedSession: "original", Text: literal,
	}))
	if connect.CodeOf(err) != connect.CodeAborted {
		t.Errorf("rebound before Enter = %v, want aborted", err)
	}
	pqAssertInput(t, tmux, pane, file, literal)
}

func TestStoredSeenReboundBeforeReport(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	pane := startFixturePane(t, tmux, "seen", map[string]string{
		protocol.OptionID: "original", protocol.OptionSeen: "123",
	})
	reports := &hostReports{}
	client := hostPanesClientWith(t, server.HostPanesConfig{
		Tmux: tmux, Host: "synthetic-host", NewTimer: neverTimer, Seen: reports.reportSeen,
	})
	ctx := t.Context()
	hook := "set-option -p -t " + pane + " " + protocol.OptionID + " replacement"
	if _, err := tmux.Run(ctx, "set-hook", "-g", "after-show-options", hook); err != nil {
		t.Fatal(err)
	}
	read := int64(100)
	_, err := client.MarkSeen(ctx, connect.NewRequest(&vadav1.MarkSeenRequest{
		Pane: pane, ExpectedSession: "original", ReadUpTo: &read,
	}))
	if connect.CodeOf(err) != connect.CodeAborted || len(reports.seenCalls()) != 0 {
		t.Fatalf("rebound stored seen = %v, reports %v", err, reports.seenCalls())
	}
}

func TestPullQueuedReboundAfterUp(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t, pqLine(t, "enqueue", "alpha", ""))
	pane, file := pqPane(t, tmux, "queued", pqDim, transcript)
	client := hostPanesClient(t, tmux, "synthetic-host")
	ctx := t.Context()
	if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "original"); err != nil {
		t.Fatal(err)
	}
	ended, result := waittest.Closed(pqCall(t, client, pane, "original"))
	pqAwait(
		t,
		waittest.Any(ended, paneExited(t, tmux, pane)),
		file,
		func(s string) bool { return strings.Contains(s, pqUp) },
	)
	if err := tmux.SetPaneOption(ctx, pane, protocol.OptionID, "replacement"); err != nil {
		t.Fatal(err)
	}
	pqAppend(t, transcript, pqLine(t, "popAll", "alpha", ""))
	if got := pqWait(t, result); connect.CodeOf(got.err) != connect.CodeAborted {
		t.Errorf("rebound pull = %v, want aborted", got.err)
	}
	pqAssertInput(t, tmux, pane, file, pqUp)
}

func TestLivePaneSeen(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tmux := newTmuxServer(t)
	pane := startFixturePane(t, tmux, "live", map[string]string{
		protocol.OptionClaudeSession: "first", protocol.OptionChanged: "10",
		protocol.OptionState: "waiting",
	})
	reports := make(chan *vadav1.LivePaneRead, 2)
	rig := newPaneWorkRig(t)
	rig.liveSeen = func(read *vadav1.LivePaneRead) error { reports <- read; return nil }
	rig.startHost(t, tmux)
	rig.awaitHost(t)
	controller := newTmuxServer(t)
	local := startFixturePane(t, controller, "local", map[string]string{protocol.OptionSeen: "1"})
	client := routingClient(t, controller, server.Config{Hosts: []string{routingHost}, Fleet: rig.fleet})
	live := &vadav1.LivePaneRead{Pane: pane, ClaudeSession: "first", Changed: 10}
	mark := func() error {
		_, err := client.MarkSeen(ctx, connect.NewRequest(&vadav1.MarkSeenRequest{Host: routingHost, Live: live}))
		return err
	}
	for _, invalid := range []*vadav1.MarkSeenRequest{
		{Host: routingHost, Pane: pane, Live: live},
		{Host: routingHost, ExpectedSession: "other", Live: live},
		{Host: routingHost, Live: &vadav1.LivePaneRead{Pane: pane, Changed: 10}},
		{Host: routingHost, Live: &vadav1.LivePaneRead{Pane: pane, ClaudeSession: "first"}},
	} {
		if _, err := client.MarkSeen(
			ctx,
			connect.NewRequest(invalid),
		); connect.CodeOf(
			err,
		) != connect.CodeInvalidArgument {
			t.Fatalf("invalid request %v: %v", invalid, err)
		}
	}
	for _, change := range []struct{ option, value string }{
		{protocol.OptionClaudeSession, "replacement"}, {protocol.OptionID, "durable"}, {protocol.OptionChanged, "11"},
	} {
		hook := "set-option -p -t " + pane + " " + change.option + " " + change.value
		if _, err := tmux.Run(ctx, "set-hook", "-g", "after-list-panes", hook); err != nil {
			t.Fatal(err)
		}
		if err := mark(); connect.CodeOf(err) != connect.CodeAborted {
			t.Fatalf("rebound %s: %v", change.option, err)
		}
		if _, err := tmux.Run(ctx, "set-hook", "-gu", "after-list-panes"); err != nil {
			t.Fatal(err)
		}
		if got, _, err := tmux.PaneOption(ctx, pane, change.option); err != nil || got != change.value {
			t.Fatalf("hook failed: %q, %v", got, err)
		}
		if err := tmux.UnsetPaneOption(ctx, pane, protocol.OptionID); err != nil {
			t.Fatal(err)
		}
		setRoutedOptions(
			t,
			tmux,
			pane,
			map[string]string{protocol.OptionClaudeSession: "first", protocol.OptionChanged: "10"},
		)
	}
	if _, set, err := tmux.PaneOption(ctx, pane, protocol.OptionSeen); set || err != nil || len(reports) != 0 {
		t.Fatalf("replacement seen: %v, %v, %d reports", set, err, len(reports))
	}
	for _, want := range []int64{10, 20} {
		if want == 20 {
			setRoutedOptions(t, tmux, pane, map[string]string{protocol.OptionSeen: "20"})
		}
		if err := mark(); err != nil {
			t.Fatal(err)
		}
		// A fresh client has no workspace or reader state.
		if got := hostPanesList(t, tmux); len(got) != 1 || got[0].Seen != want {
			t.Fatalf("second installation: %v", got)
		}
		if len(reports) != 1 || !proto.Equal(<-reports, live) {
			t.Fatal("missing or uncapped live report")
		}
	}
	if got := routedOption(t, controller, local, protocol.OptionSeen); got != "1" {
		t.Fatalf("controller pane changed: %s", got)
	}
}

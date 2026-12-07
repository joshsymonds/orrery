package server_test

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// renameSpelled is a title with extra whitespace, which a rename collapses to renameStored.
const (
	renameSpelled = "  Fix   the\tlogin  flow "
	renameStored  = "Fix the login flow"
)

// renameOrreryID is the @orrery_id a pane of the rename tests carries, so the pane is an orrery pane.
const renameOrreryID = "synthetic-orrery-id"

func TestRenameConversationPane(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	startSession(t, tmux, panesFixtureSession, longCommand)
	pane := paneID(t, tmux, panesFixtureSession)
	if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, renameOrreryID); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionID, err)
	}
	handler := hostPanesHandler(tmux)

	_, err := panesClient(t, handler).Rename(t.Context(),
		connect.NewRequest(&orreryv1.PanesRenameRequest{Pane: pane, Title: renameSpelled}))
	if err != nil {
		t.Fatalf("Panes.Rename: %v", err)
	}
	got, ok, err := tmux.PaneOption(t.Context(), pane, protocol.OptionLabel)
	if err != nil || !ok || got != renameStored {
		t.Fatalf("%s = %q, set %t, %v; want %q", protocol.OptionLabel, got, ok, err, renameStored)
	}
	for _, listed := range listPanes(t, handler) {
		if listed.GetId() != pane {
			continue
		}
		if got := listed.GetLabel(); got != renameStored {
			t.Fatalf("Panes.List label of pane %s = %q, want %q", pane, got, renameStored)
		}
		return
	}
	t.Fatalf("pane %s is not in Panes.List", pane)
}

func TestRenameConversationPaneNoOrreryID(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	startSession(t, tmux, "plain", longCommand)
	pane := paneID(t, tmux, "plain")
	client := hostPanesClient(t, tmux, "synthetic-host")

	_, err := client.Rename(t.Context(),
		connect.NewRequest(&orreryv1.PanesRenameRequest{Pane: pane, Title: renameSpelled}))
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("Panes.Rename error = %v, want a *connect.Error", err)
	}
	if connectErr.Code() != connect.CodeFailedPrecondition {
		t.Fatalf("Panes.Rename code = %v, want %v", connectErr.Code(), connect.CodeFailedPrecondition)
	}
	if _, ok, err := tmux.PaneOption(t.Context(), pane, protocol.OptionLabel); err != nil || ok {
		t.Fatalf("%s set = %t, %v after a refused rename; want unset", protocol.OptionLabel, ok, err)
	}
}

func TestRenameConversationBlankTitle(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	startSession(t, tmux, panesFixtureSession, longCommand)
	pane := paneID(t, tmux, panesFixtureSession)
	if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, renameOrreryID); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionID, err)
	}
	client := hostPanesClient(t, tmux, "synthetic-host")

	for _, title := range []string{"", " \t\n "} {
		_, err := client.Rename(t.Context(), connect.NewRequest(&orreryv1.PanesRenameRequest{Pane: pane, Title: title}))
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) {
			t.Fatalf("Panes.Rename(%q) error = %v, want a *connect.Error", title, err)
		}
		if connectErr.Code() != connect.CodeInvalidArgument {
			t.Fatalf("Panes.Rename(%q) code = %v, want %v", title, connectErr.Code(), connect.CodeInvalidArgument)
		}
	}
	if _, ok, err := tmux.PaneOption(t.Context(), pane, protocol.OptionLabel); err != nil || ok {
		t.Fatalf("%s set = %t, %v after blank renames; want unset", protocol.OptionLabel, ok, err)
	}
}

func TestRenameConversationTitleBounds(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	startSession(t, tmux, panesFixtureSession, longCommand)
	pane := paneID(t, tmux, panesFixtureSession)
	if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, renameOrreryID); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionID, err)
	}
	client := hostPanesClient(t, tmux, "synthetic-host")

	// é is two bytes and one rune, so 120 of them are 240 bytes: the bound counts runes.
	longest := strings.Repeat("é", 120)
	if _, err := client.Rename(t.Context(),
		connect.NewRequest(&orreryv1.PanesRenameRequest{Pane: pane, Title: longest})); err != nil {
		t.Fatalf("Panes.Rename of 120 runes: %v", err)
	}
	if got, _, err := tmux.PaneOption(t.Context(), pane, protocol.OptionLabel); err != nil || got != longest {
		t.Fatalf("%s after 120 runes = %q, %v; want the 120 runes", protocol.OptionLabel, got, err)
	}

	_, err := client.Rename(t.Context(),
		connect.NewRequest(&orreryv1.PanesRenameRequest{Pane: pane, Title: longest + "é"}))
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument {
		t.Fatalf("Panes.Rename of 121 runes error = %v, want invalid_argument", err)
	}
	if got, _, err := tmux.PaneOption(t.Context(), pane, protocol.OptionLabel); err != nil || got != longest {
		t.Fatalf("%s after 121 runes = %q, %v; want the 120 runes kept", protocol.OptionLabel, got, err)
	}
}

func TestRenameConversationControlForwards(t *testing.T) {
	t.Parallel()

	fake := &fakeEngine{}
	control := controlClient(t, newHomedControlHandler(t, t.TempDir(), newFakeOrreryd(t, fake), 0))
	if _, err := control.Rename(t.Context(),
		connect.NewRequest(&orreryv1.RenameRequest{Id: synthSessionID, Title: renameSpelled})); err != nil {
		t.Fatalf("Control.Rename: %v", err)
	}

	want := &enginev1.RenameRequest{Id: synthSessionID, Title: renameSpelled}
	calls := fake.recorded()
	if len(calls) != 1 || !proto.Equal(calls[0], want) {
		t.Fatalf("Control.Rename forwarded %v, want one request %v", calls, want)
	}
}

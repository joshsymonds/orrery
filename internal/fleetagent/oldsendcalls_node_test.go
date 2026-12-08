package fleetagent_test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tmuxtest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// oldSendText is the text the node types for the send_text Work of TestOldSendCallsGoneNodeTypesWork.
const oldSendText = "routed text"

// oldSendNoTimer is the NewTimer of the node's Panes handler in TestOldSendCallsGoneNodeTypesWork. Its timer never fires,
// so no keepalive waits on the clock.
func oldSendNoTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

// newOldSendTmux returns a client for a private tmux server, which the test stops at cleanup.
func newOldSendTmux(t *testing.T) *tmuxctl.Client {
	t.Helper()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random server name: %v", err)
	}
	name := fmt.Sprintf("orrery-test-%d-%x", os.Getpid(), suffix)
	tmux, err := tmuxctl.New(tmuxctl.Server{Name: name})
	if err != nil {
		t.Fatalf("tmuxctl.New(%q): %v", name, err)
	}
	t.Cleanup(func() {
		if err := tmuxtest.Stop(t, tmuxctl.Server{Name: name}); err != nil {
			t.Errorf("stop tmux server %s: %v", name, err)
		}
	})
	return tmux
}

// startOldSendPane starts a session whose pane turns on bracketed paste, turns off the line discipline, and runs cat into
// file. It returns the pane's ID once cat is the pane's foreground, so the node's sends find a pane that is not a shell.
func startOldSendPane(t *testing.T, tmux *tmuxctl.Client, file string) string {
	t.Helper()
	ctx := t.Context()
	script := `printf "\033[?2004h"; stty -icanon -echo -icrnl; exec cat > ` + file
	if _, err := tmux.Run(ctx, "-f", "/dev/null", "new-session", "-d", "-s", "s1", "-c", t.TempDir(),
		"exec sh -c '"+script+"'"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	out, err := tmux.Run(ctx, "list-panes", "-t", "s1", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	pane := strings.TrimSpace(out)
	waittest.Until(t, nil, "cat is the foreground of "+pane, func() bool {
		command, err := tmux.Run(ctx, "display-message", "-p", "-t", pane, "#{pane_current_command}")
		if err != nil {
			t.Fatalf("display-message %s: %v", pane, err)
		}
		return strings.TrimSpace(command) == "cat"
	})
	return pane
}

// TestOldSendCallsGoneNodeTypesWork runs a send_text Work and a send_keys Work through a host's node: the Take loop
// answers each Work through the node's Panes handler, which server.HostPanesHandler serves over a tmux pane. The text and
// the key must reach the pane's input, so the node still types what a send Work carries, though serve forwards no send.
func TestOldSendCallsGoneNodeTypesWork(t *testing.T) {
	t.Parallel()
	tmux := newOldSendTmux(t)
	file := filepath.Join(t.TempDir(), "input")
	pane := startOldSendPane(t, tmux, file)
	_, handler := server.HostPanesHandler(server.HostPanesConfig{Tmux: tmux, Host: testHost, NewTimer: oldSendNoTimer})
	works := []*fleetv1.Work{
		{Id: "1", Kind: &fleetv1.Work_SendText{SendText: &orreryv1.SendTextRequest{Pane: pane, Text: oldSendText}}},
		{Id: "2", Kind: &fleetv1.Work_SendKeys{
			SendKeys: &orreryv1.SendKeysRequest{Pane: pane, Keys: []string{"Escape"}},
		}},
	}
	controller := newPaneController(nil, takeStream{works: works, hold: true})
	_, cancel, done := startPaneHost(
		t, &fakePanes{handler: handler, delivered: make(chan struct{})}, nil, t.TempDir(), controller,
	)
	for _, id := range []string{"1", "2"} {
		got := (<-controller.reports).GetResult()
		if got.GetId() != id || !got.GetOk() {
			t.Fatalf("result of Work %s = %v, want ok", id, got)
		}
	}
	endPaneHost(t, cancel, done)

	// The pane is not in a Claude input box, so the text is pasted and Enter pressed, then the Escape is sent.
	want := "\x1b[200~" + oldSendText + "\x1b[201~\r\x1b"
	var got []byte
	waittest.Until(t, nil, "the input of "+pane+" in "+file, func() bool {
		var err error
		got, err = os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("read input: %v", err)
		}
		return len(got) >= len(want)
	})
	if string(got) != want {
		t.Fatalf("pane received %q, want %q", got, want)
	}
}

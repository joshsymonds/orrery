package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// tmuxCallCounter puts a tmux shim first on PATH. Each tmux command run through it appends one line to the record it
// returns, and then fails, so the controller's tmux calls are counted and none of them reaches a server.
func tmuxCallCounter(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho call >> " + record + "\nexit 1\n"
	exectest.WriteFile(t, filepath.Join(dir, "tmux"), []byte(script), 0o700)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

// tmuxCalls returns how many tmux commands the shim that wrote record has run.
func tmuxCalls(t *testing.T, record string) int {
	t.Helper()
	data, err := os.ReadFile(record)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read tmux record: %v", err)
	}
	return strings.Count(string(data), "\n")
}

// remoteDoneDesk is the desk notice of the done pane %3 on host, as its snapshot builds it.
func remoteDoneDesk(host string) deskstream.Notice {
	return deskstream.Notice{
		State: string(protocol.StateDone),
		Title: deskstream.PaneTitle(noticeHostProject, "synthetic-session-"+host, 2),
		Body:  "synthetic summary of " + host,
	}
}

// TestPaneSummariesNotOnController checks that a remote pane's done transition, routed through the controller's remote
// path, starts nothing on the controller: it calls no tmux. Its transcript exists, so a summary the controller did start
// would read it. The done notice still routes, from the snapshot the host sent.
func TestPaneSummariesNotOnController(t *testing.T) {
	f := subscribedInbox(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")))
	sinks := f.clock
	hub := newInboxHostRelay(t, f)
	tmuxRecord := tmuxCallCounter(t)

	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte(`{"type":"user","message":{"role":"user","content":"x"}}`+"\n"),
		0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	event := remoteEvent(noticeHostA, protocol.StateWorking, protocol.StateDone)
	event.Transition.Transcript = transcript
	hub.observeRemote(t.Context(), noticeHostA, event)
	hub.router.Wait()

	wantDesk(t, sinks, remoteDoneDesk(noticeHostA))
	if got := f.openAlertIDs(store.NoticeHistoryKey{Host: noticeHostA, Pane: noticeHostPane}); len(got) != 1 {
		t.Errorf("open alerts of host a's done pane = %v, want the one it routed", got)
	}
	if calls := tmuxCalls(t, tmuxRecord); calls != 0 {
		t.Errorf("controller tmux calls for a remote pane = %d, want 0", calls)
	}
}

package integration_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// storeFixture is one private tmux server with a pane, a fake claude, and the socket and project a session needs.
// orreryd started from it keeps its store under stateHome, reads the session registry under home, and its notices are
// read from notices once it listens. session is the Claude session the pane runs.
type storeFixture struct {
	client     *tmuxctl.Client
	server     string
	pane       string
	socket     string
	project    string
	home       string
	host       string
	session    *claudeSession
	fakeClaude string
	stateHome  string
	dbPath     string
	notices    *noticeReader
}

// newStoreFixture starts the pane and writes the fake claude and project a daemon needs, then starts the session the
// pane runs in the project.
func newStoreFixture(t *testing.T) *storeFixture {
	t.Helper()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	dir := t.TempDir()
	stateHome := t.TempDir()
	f := &storeFixture{
		client:     client,
		server:     name,
		pane:       pane,
		socket:     filepath.Join(dir, "orreryd.sock"),
		project:    filepath.Join(dir, exampleProjectName),
		home:       dir,
		host:       "fixture-host",
		fakeClaude: filepath.Join(dir, "fake-claude.sh"),
		stateHome:  stateHome,
		dbPath:     filepath.Join(stateHome, "orrery", "orrery.db"),
	}
	pgtest.Seed(t, f.dbPath)
	exectest.WriteFile(t, f.fakeClaude, []byte(fakeClaudeScript), 0o700)
	if err := os.Mkdir(f.project, 0o700); err != nil {
		t.Fatalf("make project: %v", err)
	}
	f.session = startClaudeSession(t, client, dir, pane, f.project)
	return f
}

// startOrreryd starts orreryd against the fixture's tmux server with XDG_STATE_HOME set to its state home and HOME to
// the fixture's home, so the session registry it reads is the test's own. It waits for its socket to listen, and starts
// reading its notices. extra is passed as more flags.
func (f *storeFixture) startOrreryd(t *testing.T, extra ...string) *orreryProcess {
	t.Helper()
	args := append(sessionFlags(t), append([]string{
		"-L", f.server, "--socket", f.socket, "--host", f.host,
		"--claude", f.fakeClaude, "--summary-model", exampleContextName + "=" + exampleModel,
	}, extra...)...)
	daemon := startBinary(t, "orreryd", scrubbedEnv("XDG_STATE_HOME="+f.stateHome, "HOME="+f.home), args...)
	daemon.waitForListener(t, f.socket)
	f.notices = startNoticeReader(t, scrubbedEnv(), f.socket)
	return daemon
}

// paneRow returns the store row that pane's @orrery_id names, and the row the pane's mirrored options describe.
// ok is false while the pane has no id or the store has no row for it.
func (f *storeFixture) paneRow(t *testing.T, db *sql.DB, pane string) (got, want sqlcgen.Session, ok bool) {
	t.Helper()
	id := readOption(t, f.client, pane, protocol.OptionID)
	if id == "" {
		return sqlcgen.Session{}, sqlcgen.Session{}, false
	}
	got, err := sqlcgen.New(db).GetSession(t.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Session{}, sqlcgen.Session{}, false
	}
	if err != nil {
		t.Fatalf("read row %s: %v", id, err)
	}
	// Started is the daemon's clock, which the test cannot predict; the final replay check holds it to the events.
	want = sqlcgen.Session{
		Started:       got.Started,
		ID:            id,
		Host:          f.host,
		Server:        "-L " + f.server,
		Pane:          pane,
		State:         readOption(t, f.client, pane, protocol.OptionState),
		Changed:       readOption(t, f.client, pane, protocol.OptionChanged),
		Seen:          readOption(t, f.client, pane, protocol.OptionSeen),
		Question:      readOption(t, f.client, pane, protocol.OptionQuestion),
		Summary:       readOption(t, f.client, pane, protocol.OptionSummary),
		Label:         readOption(t, f.client, pane, protocol.OptionLabel),
		Context:       readOption(t, f.client, pane, protocol.OptionContext),
		Tool:          readOption(t, f.client, pane, protocol.OptionTool),
		ClaudeSession: readOption(t, f.client, pane, protocol.OptionClaudeSession),
		Transcript:    readOption(t, f.client, pane, protocol.OptionTranscript),
		Dir:           readOption(t, f.client, pane, protocol.OptionCwd),
		Carried:       "[]",
	}
	return got, want, true
}

// waitForRow polls until the store row for pane equals the pane's mirrored options. The daemon syncs a pane after its
// registry update is applied, and the test returns before that sync, so the row can trail the options; a sync that
// cannot take the mirror's lock in time is deferred and lands once the lock frees. The wait has no deadline of its own: the
// row converges at the machine's pace, and the test binary's timeout ends a wait that never does.
func (f *storeFixture) waitForRow(t *testing.T, db *sql.DB, pane string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		if got, want, ok := f.paneRow(t, db, pane); ok && got == want {
			return
		}
		stopIfFailed(t)
		<-ticker.C
	}
}

// openStoreForInspection opens the store file at path with its own connection, closed at cleanup.
func openStoreForInspection(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := pgtest.Admin(t, path)
	t.Cleanup(func() { db.Close() })
	return db
}

// storedEvents returns the whole event log in seq order.
func storedEvents(t *testing.T, q *sqlcgen.Queries) []sqlcgen.Event {
	t.Helper()
	events, err := q.EventPageAfter(t.Context(), sqlcgen.EventPageAfterParams{Seq: 0, Limit: math.MaxInt64})
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	return events
}

// sessionField returns the row field that store field name holds, or nil for an unknown name.
func sessionField(row *sqlcgen.Session, name string) *string {
	switch name {
	case "state":
		return &row.State
	case "changed":
		return &row.Changed
	case "seen":
		return &row.Seen
	case "question":
		return &row.Question
	case "summary":
		return &row.Summary
	case "label":
		return &row.Label
	case "context":
		return &row.Context
	case "tool":
		return &row.Tool
	case "claude_session":
		return &row.ClaudeSession
	case "transcript":
		return &row.Transcript
	}
	return nil
}

// replayEvents rebuilds the sessions table from events, applied in seq order. A session_changed event for a session
// that no session_added event created fails the test.
func replayEvents(t *testing.T, events []sqlcgen.Event) map[string]sqlcgen.Session {
	t.Helper()
	rebuilt := map[string]sqlcgen.Session{}
	for _, event := range events {
		switch event.Kind {
		case store.EventSessionAdded:
			var payload struct {
				Server string `json:"server"`
				Pane   string `json:"pane"`
			}
			if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
				t.Fatalf("decode %s payload %q: %v", event.Kind, event.Payload, err)
			}
			rebuilt[event.SessionID] = sqlcgen.Session{
				ID: event.SessionID, Server: payload.Server, Pane: payload.Pane, Started: event.At, Carried: "[]",
			}
		case store.EventSessionChanged:
			row, ok := rebuilt[event.SessionID]
			if !ok {
				t.Fatalf("%s for session %s before its %s", event.Kind, event.SessionID, store.EventSessionAdded)
			}
			var payload struct {
				Fields map[string]string `json:"fields"`
			}
			if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
				t.Fatalf("decode %s payload %q: %v", event.Kind, event.Payload, err)
			}
			// A new non-empty Claude session in a pane starts a new conversation at the change's time.
			if claude := payload.Fields["claude_session"]; claude != "" && claude != row.ClaudeSession {
				row.Started = event.At
			}
			for name, value := range payload.Fields {
				field := sessionField(&row, name)
				if field == nil {
					t.Fatalf("%s names unknown field %q", event.Kind, name)
				}
				*field = value
			}
			rebuilt[event.SessionID] = row
		case store.EventSessionRemoved:
			delete(rebuilt, event.SessionID)
		default:
			t.Fatalf("unknown event kind %q", event.Kind)
		}
	}
	return rebuilt
}

// fileMode returns the permission bits of the file at path.
func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

func TestStoreMirrorsHooksIntoRowsAndEvents(t *testing.T) {
	t.Parallel()
	f := newStoreFixture(t)
	daemon := f.startOrreryd(t)
	// The inspection connection reads the store's tables, so the session's updates follow the store-open line.
	daemon.waitForStoreOpen(t)

	f.session.submitPrompt(t)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateWorking))
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionSummary, exampleSummary)
	db := openStoreForInspection(t, f.dbPath)

	// The summary is written by the summarizer, not a registry update, so the row is checked after the next update syncs
	// the pane.
	f.session.requestPermission(t)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateWaiting))
	f.waitForRow(t, db, f.pane)

	f.session.finishTurn(t, exampleLastMessage)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateDone))
	f.waitForRow(t, db, f.pane)

	f.session.end(t)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, "")
	f.waitForRow(t, db, f.pane)

	wantExit(t, daemon.stop(t), 0)
	if got := fileMode(t, f.dbPath+".postgres"); got != 0o600 {
		t.Fatalf("store file mode = %o, want 600", got)
	}

	q := sqlcgen.New(db)
	ctx := t.Context()
	sessions, err := q.ListSessions(ctx)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(sessions) != 1 {
		t.Fatalf("store has %d sessions, want the one pane", len(sessions))
	}
	events := storedEvents(t, q)
	rebuilt := replayEvents(t, events)
	if len(rebuilt) != len(sessions) {
		t.Fatalf("replayed %d sessions, store has %d; events %+v", len(rebuilt), len(sessions), events)
	}
	for _, row := range sessions {
		if row.Host != f.host {
			t.Fatalf("store row %s has host %q, want %q", row.ID, row.Host, f.host)
		}
		// Events name no host, so a replayed row has none: the rest of the row must still replay exactly. Events name no
		// dir either (store.Fields keeps it out of a session_changed payload), so the dir is held to the session's
		// directory instead.
		if row.Dir != f.project {
			t.Fatalf("store row %s has dir %q, want the session's directory %q", row.ID, row.Dir, f.project)
		}
		row.Host = ""
		row.Dir = ""
		if got, ok := rebuilt[row.ID]; !ok || got != row {
			t.Fatalf("replayed session %+v (found %t), store row %+v", got, ok, row)
		}
	}
	if len(events) == 0 {
		t.Fatal("store recorded no events")
	}
}

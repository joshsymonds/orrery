package integration_test

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// writeReadFrame writes one read report of pane, read at the unix seconds read, to the daemon socket at path, as the
// phone's read report does. It fails the test when the socket cannot take the frame.
func writeReadFrame(t *testing.T, path, pane string, read int64) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("report read: dial the daemon socket: %v", err)
	}
	writeErr := protocol.WriteFrame(conn, protocol.HookFrame{TmuxPane: pane, Read: read})
	if closeErr := conn.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		t.Fatalf("report read: %v", writeErr)
	}
}

// loggedNotice is the state, route and reason one line of the notice log must carry.
type loggedNotice struct {
	state, routed, reason string
}

// noticeLogPath is the notice log orreryd writes beside the push store under stateHome.
func noticeLogPath(stateHome string) string {
	return filepath.Join(stateHome, "orrery", "notices.jsonl")
}

// readNoticeLog returns the lines of the notice log at path, decoded. orreryd creates the log when it starts, so a log that
// no notice wrote to is empty and holds no lines.
func readNoticeLog(t *testing.T, path string) []route.Line {
	t.Helper()
	raws := readLines(t, path)
	lines := make([]route.Line, 0, len(raws))
	for _, raw := range raws {
		if raw == "" {
			continue
		}
		var line route.Line
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("decode notice line %q: %v", raw, err)
		}
		lines = append(lines, line)
	}
	return lines
}

// assertNoticeLog fails unless the notice log at path holds exactly the lines want names, in order. Each line must name
// this host and pane, and carry a time from since to now.
func assertNoticeLog(t *testing.T, path string, since int64, pane string, want ...loggedNotice) {
	t.Helper()
	host := testHost
	got := readNoticeLog(t, path)
	if len(got) != len(want) {
		t.Fatalf("notice log %+v, want %d lines %+v", got, len(want), want)
	}
	now := time.Now().Unix()
	for i, line := range got {
		if line.Host != host || line.Pane != pane || line.Time < since || line.Time > now {
			t.Fatalf("notice line %d %+v, want host %q, pane %q, time from %d to %d", i, line, host, pane, since, now)
		}
		if line.State != want[i].state || line.Route != want[i].routed || line.Reason != want[i].reason {
			t.Fatalf("notice line %d state %q route %q reason %q, want state %q route %q reason %q",
				i, line.State, line.Route, line.Reason, want[i].state, want[i].routed, want[i].reason)
		}
	}
}

// assertNoticeLogHas fails unless the notice log at path holds the line want names, and every other line routes
// nothing. A raised notice still pending when orreryd stops writes a shutdown line, and a held notice's recheck may
// write a changed line, so those lines are allowed; a line that routes a notice anywhere else is not. Each line must
// name this host and pane, and carry a time from since to now, as assertNoticeLog checks them.
func assertNoticeLogHas(t *testing.T, path string, since int64, pane string, want loggedNotice) {
	t.Helper()
	host := testHost
	got := readNoticeLog(t, path)
	now := time.Now().Unix()
	found := false
	for i, line := range got {
		if line.Host != host || line.Pane != pane || line.Time < since || line.Time > now {
			t.Fatalf("notice line %d %+v, want host %q, pane %q, time from %d to %d", i, line, host, pane, since, now)
		}
		if line.State == want.state && line.Route == want.routed && line.Reason == want.reason {
			found = true
			continue
		}
		if line.Route != route.None {
			t.Fatalf("notice line %d %+v routes to %q, want %+v or a line that routes nothing",
				i, line, line.Route, want)
		}
	}
	if !found {
		t.Fatalf("notice log %+v holds no line %+v", got, want)
	}
}

// noticeLogHas reports whether the notice log at path holds a line with reason. A missing log holds none.
func noticeLogHas(path, reason string) bool {
	data, err := os.ReadFile(path)
	return err == nil && strings.Contains(string(data), `"reason":"`+reason+`"`)
}

// pendingRowStored reports whether the store at dbPath holds a pending notice row for pane. The file is read through a
// read-only handle that is closed at once, so orreryd keeps the file it writes; the handle's busy timeout is the largest
// SQLite takes, so a read waits out any lock orreryd holds. The caller awaits the store open line first, so the file
// exists and its schema is migrated.
func pendingRowStored(t *testing.T, dbPath, pane string) bool {
	t.Helper()
	query := url.Values{}
	query.Set("mode", "ro")
	query.Set("_busy_timeout", strconv.Itoa(math.MaxInt32))
	dsn := (&url.URL{Scheme: "file", Path: dbPath, RawQuery: query.Encode()}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open store read-only: %v", err)
	}
	rows, readErr := sqlcgen.New(db).ListPendingNotices(t.Context())
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if readErr != nil {
		t.Fatalf("list pending notices: %v", readErr)
	}
	for _, row := range rows {
		if row.Pane == pane {
			return true
		}
	}
	return false
}

// sendInput reports on the daemon socket that the web view had input at input, unix seconds.
func sendInput(t *testing.T, socket string, input int64) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial daemon socket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := protocol.WriteFrame(conn, protocol.HookFrame{Input: input}); err != nil {
		t.Fatalf("write input frame: %v", err)
	}
}

func TestOrrerydRouteAwayPushesAndLogs(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint)
	session := startClaudeSession(t, client, dir, pane, dir)
	since := time.Now().Unix()

	session.requestPermission(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	// The router decides the notice after the entry is applied, so the push is awaited before orreryd stops. Stopping
	// earlier would end the undecided notice with a shutdown line.
	assertPushed(t, endpoint, pane, protocol.StateWaiting)
	wantExit(t, daemon.stop(t), 0)

	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests beyond the waiting one", extra)
	}
	if judges := judgeRuns(t, dir); len(judges) != 0 {
		t.Fatalf("%d judge runs for a permission prompt, want none", len(judges))
	}
	assertNoticeLogHas(t, noticeLogPath(stateHome), since, pane, loggedNotice{"waiting", route.Inbox, "raised"})
}

func TestOrrerydRouteSendsNothingForHeldPane(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint)
	session := startClaudeSession(t, client, dir, pane, dir)
	since := time.Now().Unix()

	// The turn ends with its reply, but a subagent it started still runs, so Claude keeps the entry busy. The pane reads
	// working and held, and no done notice is made for it.
	session.submitPrompt(t)
	ended := time.Unix(1700000000, 0)
	session.holdTurn(t, exampleLastMessage, ended)
	waitForOption(t, daemon, client, pane, protocol.OptionHeld, strconv.FormatInt(ended.Unix(), 10))
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	wantExit(t, daemon.stop(t), 0)

	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests for a pane still busy with background work, want none", extra)
	}
	assertNoticeLog(t, noticeLogPath(stateHome), since, pane)
}

// TestOrrerydHeldPaneNotifiesAtTheTaskTurnsEnd holds a pane whose turn ended while a subagent runs, then plays the
// subagent's end: its notification starts a turn, which ends the hold, and that turn's end with nothing left running
// reads the pane done and pushes its one done notification.
func TestOrrerydHeldPaneNotifiesAtTheTaskTurnsEnd(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint)
	session := startClaudeSession(t, client, dir, pane, dir)

	session.submitPrompt(t)
	ended := time.Unix(1700000000, 0)
	session.holdTurn(t, "The agent runs.", ended)
	waitForOption(t, daemon, client, pane, protocol.OptionHeld, strconv.FormatInt(ended.Unix(), 10))

	session.appendTranscript(t, transcriptLine(t, map[string]any{
		"type":      "user",
		"timestamp": ended.Add(time.Minute).UTC().Format(time.RFC3339),
		"message": map[string]any{
			"role":    "user",
			"content": "<task-notification><task-id>a1</task-id><status>completed</status></task-notification>",
		},
	}))
	waitForOption(t, daemon, client, pane, protocol.OptionHeld, "")
	requireOption(t, client, pane, protocol.OptionState, string(protocol.StateWorking))

	session.finishTurn(t, exampleLastMessage)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateDone))
	assertPushed(t, endpoint, pane, protocol.StateDone)
	wantExit(t, daemon.stop(t), 0)
	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests beyond the one done, want none", extra)
	}
}

func TestOrrerydRouteHoldsWatchedPane(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	// orreryd's relay reads the second of the read report as now, so however long the machine takes, the pane stays
	// read and each recheck of the held notice finds it watched.
	read := time.Now().Unix()
	daemon, socket := startPushDaemon(t, name, dir, stateHome, endpoint, "--relay-at", strconv.FormatInt(read, 10))
	session := startClaudeSession(t, client, dir, pane, dir)
	logPath := noticeLogPath(stateHome)
	since := read

	// The read report is a connection of its own, sent before the permission prompt's entry is written, so orreryd
	// records the read before it decides the waiting notice.
	writeReadFrame(t, socket, pane, read)
	session.requestPermission(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	// The held notice logs its watching line from its own decision, so that line is awaited before orreryd stops. The
	// router has no store until orreryd attaches it, a step after its open line, and a notice decided before then has
	// no row, so stopping then ends it with a shutdown line. The test therefore awaits the held notice's row in the
	// store, which is written only once the store is attached, and stopping then keeps the held notice for the next
	// start, with no shutdown line.
	waitUntil(t, func() bool { return noticeLogHas(logPath, "watching") })
	daemon.waitForStoreOpen(t)
	dbPath := filepath.Join(stateHome, "orrery", "orrery.db")
	waitUntil(t, func() bool { return pendingRowStored(t, dbPath, pane) })
	wantExit(t, daemon.stop(t), 0)

	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests for a watched waiting pane, want none", extra)
	}
	assertNoticeLogHas(t, logPath, since, pane, loggedNotice{"waiting", route.None, "watching"})
}

func TestOrrerydRouteAtDeskReachesStreamOnly(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	daemon, socket := startPushDaemon(t, name, dir, stateHome, endpoint)
	project := filepath.Join(dir, exampleProjectName)
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatalf("make project: %v", err)
	}
	conn, err := net.Dial("unix", deskstream.SocketPath(socket))
	if err != nil {
		t.Fatalf("dial notices socket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	r := bufio.NewReader(conn)
	host := testHost
	if hello := nextDeskLine(t, r); hello.Kind != deskstream.KindHello || hello.Host != host {
		t.Fatalf("hello %+v, want kind %q host %q", hello, deskstream.KindHello, host)
	}
	since := time.Now().Unix()

	// The input report is applied on its own connection, before the permission prompt's entry is written, so orreryd has
	// the input when it decides the notice.
	sendInput(t, socket, time.Now().Unix())
	session := startClaudeSession(t, client, dir, pane, project)
	session.requestPermission(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	line := nextDeskLine(t, r)
	if line.Kind != deskstream.KindNotice || line.Host != host || line.State != string(protocol.StateWaiting) ||
		line.Title != exampleTitle {
		t.Fatalf("desk line %+v, want a waiting notice from host %q titled %q", line, host, exampleTitle)
	}

	// The notice is also an alert of the inbox, which pushes the phone once for it. The push is awaited before orreryd
	// stops, and no other push follows it.
	assertPushed(t, endpoint, pane, protocol.StateWaiting)
	wantExit(t, daemon.stop(t), 0)
	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests beyond the waiting alert's one, want none", extra)
	}
	assertNoticeLogHas(t, noticeLogPath(stateHome), since, pane, loggedNotice{"waiting", route.Inbox, "raised"})
}

func TestOrrerydRouteWithoutSubscriptionReachesDeskOnly(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint)
	session := startClaudeSession(t, client, dir, pane, dir)
	since := time.Now().Unix()

	session.requestPermission(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	// No push marks the decision, so the notice's own line is awaited before orreryd stops.
	logPath := noticeLogPath(stateHome)
	waitUntil(t, func() bool { return noticeLogHas(logPath, "raised") })
	wantExit(t, daemon.stop(t), 0)

	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests without a push subscription, want none", extra)
	}
	assertNoticeLogHas(t, logPath, since, pane, loggedNotice{"waiting", route.Inbox, "raised"})
}

func TestOrrerydRouteNoticeLogOpenFailureExitsOne(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	// A directory where the log file belongs makes the open fail, so orreryd exits before it listens.
	if err := os.MkdirAll(noticeLogPath(stateHome), 0o700); err != nil {
		t.Fatalf("make directory at the log path: %v", err)
	}
	socket := filepath.Join(dir, "orreryd.sock")
	daemon := startExitingOrreryd(t, scrubbedEnv("XDG_STATE_HOME="+stateHome), "--socket", socket)
	out := daemon.exitOutcome(t)
	wantExit(t, out, 1)
	if !strings.Contains(out.stderr, "notice log") {
		t.Fatalf("stderr %q, want a notice log error", out.stderr)
	}
}

// dialDesk dials the desk stream beside socket, reads its hello line, and returns the connection's reader.
func dialDesk(t *testing.T, socket string) *bufio.Reader {
	t.Helper()
	conn, err := net.Dial("unix", deskstream.SocketPath(socket))
	if err != nil {
		t.Fatalf("dial notices socket: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	r := bufio.NewReader(conn)
	if hello := nextDeskLine(t, r); hello.Kind != deskstream.KindHello {
		t.Fatalf("hello %+v, want kind %q", hello, deskstream.KindHello)
	}
	return r
}

// TestOrrerydRouteJudgedDoneRoutesByVerdict drives one plain done per case, judged after its judge delay. The verdict
// or the failure sets the desk line's quiet key, the push's silent key and the log reason. The judge runs once, through
// the pane's base URL and summary model.
func TestOrrerydRouteJudgedDoneRoutesByVerdict(t *testing.T) {
	t.Parallel()
	const failedReason = "raised; judge failed: done judge: haiku: result reported is_error"
	tests := []struct {
		name   string
		reply  string
		quiet  bool
		silent bool
		want   loggedNotice
	}{
		{
			name: "unneeded", reply: judgeUnneededReply, quiet: true, silent: true,
			want: loggedNotice{"done", route.Inbox, "unneeded: example finished work"},
		},
		{
			name: "needed", reply: judgeNeededReply,
			want: loggedNotice{"done", route.Inbox, "raised; needed: example question"},
		},
		{
			name: "failed", reply: judgeFailedReply,
			want: loggedNotice{"done", route.Inbox, failedReason},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Each case has its own tmux server, orreryd and directory.
			t.Parallel()
			client, name := newServer(t)
			pane := startPane(t, client, "sleep 300")
			dir := t.TempDir()
			stateHome := filepath.Join(dir, "state")
			endpoint := newPushEndpoint(t)
			registerPush(t, stateHome, endpoint)
			daemon, socket := startPushDaemon(t, name, dir, stateHome, endpoint)
			writeJudgeReply(t, dir, tc.reply)
			// Each run reads the fake afresh, so the summary runs from here on wait for summaryReleaseFile.
			writeFile(t, filepath.Join(dir, "fake-claude.sh"), gatedFakeClaudeScript, 0o700)
			r := dialDesk(t, socket)
			project := filepath.Join(dir, exampleProjectName)
			if err := os.Mkdir(project, 0o700); err != nil {
				t.Fatalf("make project: %v", err)
			}
			session := startClaudeSession(t, client, dir, pane, project)
			since := time.Now().Unix()

			// The prompt starts a summary run, which the gate holds until the test releases it. The node holds the done until
			// its Stop summary settles, so the judge cannot see the done before the release: the release follows the turn's
			// end, and the judge runs once the summary has been written. The notice waits out the daemon's --judge-delay
			// before the judge runs; route's own tests check that wait on fake timers, so this test checks only what the
			// judged notice carries: the summary the held done carried, as its body, rather than "done".
			session.submitPrompt(t)
			waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
			session.finishTurn(t, exampleLastMessage)
			writeFile(t, filepath.Join(dir, summaryReleaseFile), "", 0o600)
			line := nextDeskLine(t, r)
			if line.Kind != deskstream.KindNotice || line.State != string(protocol.StateDone) ||
				line.Title != exampleTitle || line.Body != exampleSummary || line.Quiet != tc.quiet {
				t.Fatalf("desk line %+v, want a done notice titled %q with body %q, quiet %t",
					line, exampleTitle, exampleSummary, tc.quiet)
			}
			note := assertPushed(t, endpoint, pane, protocol.StateDone)
			if _, silent := note["silent"]; silent != tc.silent {
				t.Fatalf("notification %v silent %t, want %t", note, silent, tc.silent)
			}

			wantExit(t, daemon.stop(t), 0)
			if extra := len(endpoint.requests); extra != 0 {
				t.Fatalf("%d push requests beyond the done one", extra)
			}
			judges := judgeRuns(t, dir)
			if len(judges) != 1 {
				t.Fatalf("judge runs %v, want exactly one", judges)
			}
			assertSummaryRun(t, judges[0], exampleModel)
			assertNoticeLogHas(t, noticeLogPath(stateHome), since, pane, tc.want)
		})
	}
}

// TestOrrerydRouteWorkAfterDoneIsChanged proves that work which starts before a done's judge delay ends the done as
// changed, and that no judge runs for it.
func TestOrrerydRouteWorkAfterDoneIsChanged(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	// The work has to start inside the done's judge delay, so this daemon's delay outlasts the test. The later
	// --judge-delay overrides the one startPushDaemon passes.
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint, "--judge-delay", time.Hour.String())
	session := startClaudeSession(t, client, dir, pane, dir)
	since := time.Now().Unix()

	session.submitPrompt(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	session.finishTurn(t, exampleLastMessage)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateDone))
	session.submitPrompt(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	// The work's change reaches orreryd through the controller's node, after the option reads working, so the change is
	// logged before the daemon stops.
	waitUntil(t, func() bool { return noticeLogHas(noticeLogPath(stateHome), "changed") })
	wantExit(t, daemon.stop(t), 0)

	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests for a done that work ended, want none", extra)
	}
	if judges := judgeRuns(t, dir); len(judges) != 0 {
		t.Fatalf("%d judge runs for a done that work ended, want none", len(judges))
	}
	assertNoticeLog(t, noticeLogPath(stateHome), since, pane, loggedNotice{"done", route.None, "changed"})
}

// TestOrrerydJudgesDoneWithSessions proves the judge runs when orreryd also serves the engine sessions.
func TestOrrerydJudgesDoneWithSessions(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	daemon, socket := startPushDaemon(t, name, dir, stateHome, endpoint, "--session-shell", shell)
	// sessions.sock listens only after the store open, which has no bound, so the listen's wait limit starts at the
	// store-open line.
	daemon.waitForStoreOpen(t)
	daemon.waitForListener(t, protocol.SessionSocketPath(socket))
	writeJudgeReply(t, dir, judgeUnneededReply)
	session := startClaudeSession(t, client, dir, pane, dir)
	since := time.Now().Unix()

	session.submitPrompt(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	session.finishTurn(t, exampleLastMessage)
	note := assertPushed(t, endpoint, pane, protocol.StateDone)
	if _, silent := note["silent"]; !silent {
		t.Fatalf("notification %v, want the unneeded done silent", note)
	}
	wantExit(t, daemon.stop(t), 0)

	judges := judgeRuns(t, dir)
	if len(judges) != 1 {
		t.Fatalf("judge runs %v, want exactly one", judges)
	}
	assertSummaryRun(t, judges[0], exampleModel)
	assertNoticeLogHas(t, noticeLogPath(stateHome), since, pane,
		loggedNotice{"done", route.Inbox, "unneeded: example finished work"})
}

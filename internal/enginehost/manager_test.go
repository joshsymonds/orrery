package enginehost

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// fixedClock is the clock the manager tests give the manager, so the seen timestamp is known.
func fixedClock() time.Time { return time.Unix(1_700_000_000, 0) }

// fakeClaudePath returns the path of the wrapper that runs the scripted fake claude with git on its PATH, and checks the
// fake claude is executable.
func fakeClaudePath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", "fakeclaude.sh"))
	if err != nil {
		t.Fatalf("absolute fake claude path: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fake claude: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatalf("fake claude %s is not executable: mode %v", path, info.Mode())
	}
	return os.Getenv(fakeClaudeEnv)
}

// newTestManager returns a manager that runs the claude at claude, backed by a store and a
// running writer. Close runs before the writer stops and the store closes.
func newTestManager(t *testing.T, claude string) (*Manager, string) {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:   sh,
		Claude:  claude,
		Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Writer:  writer,
		Now:     fixedClock,
		Store:   s,
	})
	t.Cleanup(m.Close)
	return m, path
}

// waitUntil polls ok until it returns true. It has no deadline of its own, and fails at once, naming what, when the
// work of eng has finished first.
func waitUntil(t *testing.T, eng engine, what string, ok func() bool) {
	t.Helper()
	eng.until(t, what, ok)
}

// historyOf reads the engine history of id from the store at path.
func historyOf(t *testing.T, path, id string) store.EngineHistory {
	t.Helper()
	history, err := store.NewReader(path).EngineHistory(t.Context(), id, 0, 10_000)
	if err != nil {
		t.Fatalf("EngineHistory %s: %v", id, err)
	}
	return history
}

// waitHistory waits until the engine history of id satisfies ok, and returns it. It fails at once when the work of eng
// has finished first.
func waitHistory(
	t *testing.T, eng engine, path, id, what string, ok func(store.EngineHistory) bool,
) store.EngineHistory {
	t.Helper()
	var history store.EngineHistory
	waitUntil(t, eng, what, func() bool {
		reader := store.NewReader(path)
		h, err := reader.EngineHistory(t.Context(), id, 0, 10_000)
		if err != nil {
			return false
		}
		history = h
		return ok(h)
	})
	return history
}

// hasBlock reports whether the history holds an engine_block whose text is text.
func hasBlock(t *testing.T, history store.EngineHistory, text string) bool {
	t.Helper()
	for _, event := range history.Events {
		if event.Kind != store.EventEngineBlock {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
			t.Fatalf("decode block payload %q: %v", event.Payload, err)
		}
		if payload.Text == text {
			return true
		}
	}
	return false
}

// changedFields returns the fields of every engine_changed event in the history, in seq order.
func changedFields(t *testing.T, history store.EngineHistory) []map[string]string {
	t.Helper()
	var all []map[string]string
	for _, event := range history.Events {
		if event.Kind != store.EventEngineChanged {
			continue
		}
		var payload struct {
			Fields map[string]string `json:"fields"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
			t.Fatalf("decode changed payload %q: %v", event.Payload, err)
		}
		all = append(all, payload.Fields)
	}
	return all
}

// fakePID waits for the fake claude in dir to write its pid file, and returns the pid.
func fakePID(t *testing.T, dir string) int {
	t.Helper()
	path := filepath.Join(dir, "fakeclaude.pid")
	var pid int
	waittest.Until(t, nil, "fake claude pid file "+path, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatalf("parse pid file %q: %v", data, err)
		}
		return true
	})
	return pid
}

// requireGone waits until no process has pid. It has no deadline of its own.
func requireGone(t *testing.T, pid int) {
	t.Helper()
	waittest.Until(t, nil, "fake claude process "+strconv.Itoa(pid)+" exit", func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	})
}

// requireSessionID checks id is 128 random bits in lowercase hex.
func requireSessionID(t *testing.T, id string) {
	t.Helper()
	raw, err := hex.DecodeString(id)
	if err != nil {
		t.Fatalf("session id %q is not hex: %v", id, err)
	}
	if len(raw) != 16 {
		t.Fatalf("session id %q has %d bytes, want 16", id, len(raw))
	}
}

// countRows returns the number of rows of table in the store at path, read on a separate connection.
func countRows(t *testing.T, path, table string) int {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store connection: %v", err)
		}
	}()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestStartRecordsRowThenRunsFirstPrompt(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()

	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	requireSessionID(t, id)

	history := waitHistory(t, engineOf(m), path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	if len(history.Events) == 0 || history.Events[0].Kind != store.EventEngineAdded {
		t.Fatalf("first event = %+v, want %s", history.Events, store.EventEngineAdded)
	}
	var added struct {
		Dir   string `json:"dir"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(history.Events[0].Payload), &added); err != nil {
		t.Fatalf("decode added payload: %v", err)
	}
	if added.State != string(protocol.StateWorking) || added.Dir != dir {
		t.Fatalf("added row = %+v, want state working in %s", added, dir)
	}
	pid := fakePID(t, dir)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("fake claude pid %d is not running: %v", pid, err)
	}
}

func TestStopRecordsStoppedAndEndsProcess(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(m), path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)

	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := historyOf(t, path, id).State; got != "stopped" {
		t.Fatalf("state after Stop = %q, want stopped", got)
	}
	requireGone(t, pid)
	if err := m.Stop(t.Context(), id); !errors.Is(err, ErrNoSession) {
		t.Fatalf("second Stop error = %v, want ErrNoSession", err)
	}
}

func TestStopRemovesUnfinishedText(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "STALL"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(
		t,
		engineOf(m),
		"the stalled block's unfinished text",
		func() bool { return countRows(t, path, "engine_text") == 1 },
	)

	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := countRows(t, path, "engine_text"); got != 0 {
		t.Fatalf("unfinished text rows after Stop = %d, want 0", got)
	}
}

func TestSeenMarksStartedSession(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := m.Seen(t.Context(), id); err != nil {
		t.Fatalf("Seen: %v", err)
	}

	want := strconv.FormatInt(fixedClock().Unix(), 10)
	history := historyOf(t, path, id)
	found := false
	for _, fields := range changedFields(t, history) {
		if fields["seen"] == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("no engine_changed sets seen to %s in %+v", want, changedFields(t, history))
	}
	if err := m.Seen(t.Context(), "0123456789abcdef0123456789abcdef"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("Seen of an unknown id error = %v, want ErrNoSession", err)
	}
}

// A missing directory is not refused here: no host's directory is stat'ed on this machine, so a start into one
// is handed to its host, which fails its launch (see TestControllerRunsNodeManagerDirNotStatted).
func TestStartRefusesBadInputAndStoresNothing(t *testing.T) {
	m, path := newTestManager(t, fakeClaudePath(t))
	cases := []struct {
		name   string
		dir    string
		prompt string
		want   error
	}{
		{name: "relative directory", dir: "relative/dir", prompt: "hi", want: ErrBadDir},
		{name: "empty prompt", dir: t.TempDir(), prompt: "", want: ErrEmptyPrompt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := m.Start(t.Context(), StartRequest{Dir: tc.dir, Prompt: tc.prompt})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Start error = %v, want %v", err, tc.want)
			}
			if id != "" {
				t.Fatalf("refused Start returned id %q, want none", id)
			}
		})
	}
	if n := countRows(t, path, "sessions"); n != 0 {
		t.Fatalf("sessions rows = %d, want 0", n)
	}
	if n := countRows(t, path, "events"); n != 0 {
		t.Fatalf("events rows = %d, want 0", n)
	}
}

func TestUnresolvableClaudeRecordsFailedWithReason(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "no-claude")
	m, path := newTestManager(t, missing)
	id, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	history := waitHistory(t, engineOf(m), path, id, "the failed state", func(h store.EngineHistory) bool {
		return h.State == "failed"
	})
	reason := ""
	for _, fields := range changedFields(t, history) {
		if fields["reason"] != "" {
			reason = fields["reason"]
		}
	}
	if reason == "" {
		t.Fatalf("failed session has no reason in %+v", changedFields(t, history))
	}
}

func TestCloseInterruptsRunningTurnAndKeepsEndedTurn(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	stalledDir := t.TempDir()
	stalled, err := m.Start(t.Context(), StartRequest{Dir: stalledDir, Prompt: "STALL"})
	if err != nil {
		t.Fatalf("Start stalled: %v", err)
	}
	endedDir := t.TempDir()
	ended, err := m.Start(t.Context(), StartRequest{Dir: endedDir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start ended: %v", err)
	}
	waitHistory(t, engineOf(m), path, ended, "the ended turn's done state", func(h store.EngineHistory) bool {
		return h.State == "done"
	})
	waitUntil(
		t,
		engineOf(m),
		"the stalled block's unfinished text",
		func() bool { return countRows(t, path, "engine_text") == 1 },
	)
	stalledPID := fakePID(t, stalledDir)
	endedPID := fakePID(t, endedDir)

	m.Close()

	requireGone(t, stalledPID)
	requireGone(t, endedPID)
	stalledHistory := historyOf(t, path, stalled)
	if stalledHistory.State != "interrupted" {
		t.Fatalf("running session state after Close = %q, want interrupted", stalledHistory.State)
	}
	reason := ""
	for _, fields := range changedFields(t, stalledHistory) {
		if fields["reason"] != "" {
			reason = fields["reason"]
		}
	}
	if want := "orreryd stopped during the turn"; reason != want {
		t.Fatalf("running session reason after Close = %q, want %q", reason, want)
	}
	if got := historyOf(t, path, ended).State; got != "done" {
		t.Fatalf("ended session state after Close = %q, want done", got)
	}
	if n := countRows(t, path, "engine_text"); n != 0 {
		t.Fatalf("unfinished text rows after Close = %d, want 0", n)
	}
}

func TestCloseEndsEverySessionAndRefusesStart(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	ids := make([]string, 0, 2)
	pids := make([]int, 0, 2)
	for i := range 2 {
		dir := t.TempDir()
		id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
		if err != nil {
			t.Fatalf("Start %d: %v", i, err)
		}
		ids = append(ids, id)
		// The turn's end, not only its reply, is stored before Close, so Close finds the turn ended.
		waitHistory(
			t,
			engineOf(m),
			path,
			id,
			"the first reply block and the turn's end",
			func(h store.EngineHistory) bool {
				return hasBlock(t, h, "fake reply 1") && h.State == "done"
			},
		)
		pids = append(pids, fakePID(t, dir))
	}

	m.Close()
	for i, pid := range pids {
		requireGone(t, pid)
		if got := historyOf(t, path, ids[i]).State; got != "done" {
			t.Fatalf("session %d state after Close = %q, want done", i, got)
		}
	}
	if _, err := m.Start(t.Context(), StartRequest{Dir: t.TempDir(), Prompt: "after close"}); err == nil {
		t.Fatalf("Start after Close succeeded, want an error")
	}
	m.Close()
}

func TestSeenServiceThread(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	id := protocol.ServiceID("scheduler")
	if err := m.Seen(t.Context(), id); err != nil {
		t.Fatal("empty service conversation", err)
	}
	if err := m.writer.Commit(
		t.Context(),
		id,
		store.EngineAdd{ID: id, Kind: store.KindService, State: "done"},
	); err != nil {
		t.Fatal(err)
	}
	if err := m.Seen(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for _, fields := range changedFields(t, historyOf(t, path, id)) {
		if fields["seen"] == strconv.FormatInt(fixedClock().Unix(), 10) {
			return
		}
	}
	t.Fatal("missing service read marker")
}

func TestPriorServicePrefix(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sink := new(fakeSink)
	m, _ := newNoticeManager(t, fakeClaudePath(t), sink)
	id := protocol.ServiceID("prior")
	req := StartRequest{ID: id}
	if _, err := m.Start(ctx, req); !errors.Is(err, ErrBadID) {
		t.Fatalf("fresh reserved ID: %v", err)
	}
	if err := m.writer.Commit(ctx, id, store.EngineAdd{ID: id, State: "done"}); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Start(ctx, req); err != nil || got != id {
		t.Errorf("replay returned %q, %v", got, err)
	}
	if err := m.Seen(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := sink.seenCalls(); len(got) != 1 || got[0] != (sinkSeen{session: id, seen: fixedClock()}) {
		t.Errorf("ordinary Seen notifications = %v", got)
	}
}

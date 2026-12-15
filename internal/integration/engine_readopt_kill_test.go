package integration_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/clock"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The tests in this file kill orreryd with SIGKILL while a turn's lines are not yet stored, or while a prompt is sent or
// still unread by claude, then restart it on the same store and state directory. Each line and each prompt must reach
// the store and the fake claude exactly once, and each turn must complete.

// TestEngineHolderScopeSigkillReplaysFloodOnce proves that a FLOOD turn whose lines the store has not all taken when
// orreryd is killed ends after the restart with each of its 50 blocks stored once, in order, and the turn done.
func TestEngineHolderScopeSigkillReplaysFloodOnce(t *testing.T) {
	t.Parallel()
	f, scope, _ := scopedFixture(t)
	daemon := f.startOrreryd(t, true, "--holder-scope", scope)
	stateDir := filepath.Dir(f.dbPath)
	dir := f.sessionDir(t, "readopt-flood")
	id := f.start(t, dir, "hello")
	holderDir := filepath.Join(stateDir, "holders", id)
	t.Cleanup(func() { clearHolder(t, holderDir) })
	f.waitForBlock(t, id, "fake reply 1")
	f.waitForHistory(t, id, turnDone)

	// The fake numbers its replies by prompt, and FLOOD is the second prompt of the session.
	driver := newClockDriver(t)
	say, release := startUnstoredTurn(t, f, driver, id, holderDir, "FLOOD", "fake flood 2.", "fake flood 2.50")
	killOrreryd(t, daemon)
	exitOnClock(t, driver, say)
	release()

	restarted := f.startOrreryd(t, true, "--holder-scope", scope)
	f.waitForHistory(t, id, turnDone)
	var want []string
	for k := 1; k <= 50; k++ {
		want = append(want, fmt.Sprintf("fake flood 2.%d", k))
	}
	if got := assistantTexts(t, f.historyOf(t, id), "fake flood 2."); !slices.Equal(got, want) {
		t.Fatalf("flood blocks of %s = %q, want each of the 50 once, in order", id, got)
	}
	if n := promptsWritten(t, dir, "FLOOD"); n != 1 {
		t.Fatalf("fake claude read the FLOOD prompt %d times, want 1", n)
	}
	f.stopScoped(t, id, dir)
	wantExit(t, restarted.stop(t), 0)
}

// TestEngineHolderScopeSigkillReplaysPairOnce proves that a PAIR turn killed while its two-block line is unstored ends
// after the restart with both blocks of that line stored once, and the turn done.
func TestEngineHolderScopeSigkillReplaysPairOnce(t *testing.T) {
	t.Parallel()
	f, scope, _ := scopedFixture(t)
	daemon := f.startOrreryd(t, true, "--holder-scope", scope)
	stateDir := filepath.Dir(f.dbPath)
	dir := f.sessionDir(t, "readopt-pair")
	id := f.start(t, dir, "hello")
	holderDir := filepath.Join(stateDir, "holders", id)
	t.Cleanup(func() { clearHolder(t, holderDir) })
	f.waitForBlock(t, id, "fake reply 1")
	f.waitForHistory(t, id, turnDone)

	driver := newClockDriver(t)
	say, release := startUnstoredTurn(t, f, driver, id, holderDir, "PAIR", "fake pair 2.", "fake pair 2.2")
	killOrreryd(t, daemon)
	exitOnClock(t, driver, say)
	release()

	restarted := f.startOrreryd(t, true, "--holder-scope", scope)
	f.waitForHistory(t, id, turnDone)
	want := []string{"fake pair 2.1", "fake pair 2.2"}
	if got := assistantTexts(t, f.historyOf(t, id), "fake pair 2."); !slices.Equal(got, want) {
		t.Fatalf("pair blocks of %s = %q, want %q each once", id, got, want)
	}
	if n := promptsWritten(t, dir, "PAIR"); n != 1 {
		t.Fatalf("fake claude read the PAIR prompt %d times, want 1", n)
	}
	f.stopScoped(t, id, dir)
	wantExit(t, restarted.stop(t), 0)
}

// TestEngineHolderScopeSigkillKeepsSentPromptOnce proves that a prompt sent with session say just before orreryd is
// killed, stored and written to the holder, reaches the fake claude once after the restart, and its turn completes once.
func TestEngineHolderScopeSigkillKeepsSentPromptOnce(t *testing.T) {
	t.Parallel()
	f, scope, _ := scopedFixture(t)
	daemon := f.startOrreryd(t, true, "--holder-scope", scope)
	stateDir := filepath.Dir(f.dbPath)
	dir := f.sessionDir(t, "readopt-say")
	id := f.start(t, dir, "hello")
	t.Cleanup(func() { clearHolder(t, filepath.Join(stateDir, "holders", id)) })
	f.waitForBlock(t, id, "fake reply 1")
	f.waitForHistory(t, id, turnDone)

	wantExit(t, f.orrery(t, "session", "say", id, "again"), 0)
	killOrreryd(t, daemon)
	restarted := f.startOrreryd(t, true, "--holder-scope", scope)

	f.waitForHistory(t, id, turnDone)
	want := []string{"fake reply 1", "fake reply 2"}
	if got := assistantTexts(t, f.historyOf(t, id), "fake reply "); !slices.Equal(got, want) {
		t.Fatalf("replies of %s = %q, want %q each once", id, got, want)
	}
	if n := promptsWritten(t, dir, "again"); n != 1 {
		t.Fatalf("fake claude read the prompt %d times, want 1", n)
	}
	f.stopScoped(t, id, dir)
	wantExit(t, restarted.stop(t), 0)
}

// TestEngineHolderScopeSigkillKeepsHeldPromptOnce proves that a prompt sent while a TRICKLEHELD turn runs, and killed with
// orreryd before the fake claude reads it, is stored once as an engine_prompt, reaches the fake claude once after the
// restart, and that each turn completes once. The fake holds the turn's last block until the test releases it after the
// restart, so the turn runs across the kill, and the prompt waits in the holder until that turn ends.
func TestEngineHolderScopeSigkillKeepsHeldPromptOnce(t *testing.T) {
	t.Parallel()
	f, scope, _ := scopedFixture(t)
	daemon := f.startOrreryd(t, true, "--holder-scope", scope)
	stateDir := filepath.Dir(f.dbPath)
	dir := f.sessionDir(t, "readopt-held")
	id := f.start(t, dir, "hello")
	t.Cleanup(func() { clearHolder(t, filepath.Join(stateDir, "holders", id)) })
	f.waitForBlock(t, id, "fake reply 1")
	f.waitForHistory(t, id, turnDone)

	// The fake numbers its replies by prompt, and TRICKLEHELD is the second prompt of the session. The prompt after it is
	// 96 KiB, under the 128 KiB a single exec argument may hold. A Say during the turn is written at once: it is stored as
	// an engine_prompt, and the holder queues it for the fake. The fake reads nothing of it until the turn ends, and 96 KiB
	// is more than the pipe to the fake holds, so the say command does not return until then. The test kills orreryd
	// while that say is pending, as startUnstoredTurn does.
	wantExit(t, f.orrery(t, "session", "say", id, "TRICKLEHELD"), 0)
	f.waitForBlock(t, id, "fake trickle 2.1")
	say := startBinary(t, "orrery", f.env, "session", "say", id, "BIG "+strings.Repeat("x", 96<<10))
	f.waitForEvent(t, id, store.EventEnginePrompt, `"text":"BIG `)
	if n := promptsStoredWith(t, f.historyOf(t, id), "BIG "); n != 1 {
		t.Fatalf("engine_prompt events of the BIG prompt in %s before the kill = %d, want 1", id, n)
	}
	if n := promptsWritten(t, dir, "BIG"); n != 0 {
		t.Fatalf("fake claude read the BIG prompt %d times before the kill, want none", n)
	}
	killOrreryd(t, daemon)

	restarted := f.startOrreryd(t, true, "--holder-scope", scope)
	// The say command retries on the restarted orreryd with the prompt id it sent first. The store holds that prompt, so the
	// retry sends nothing more and the command returns.
	wantExit(t, say.exitOutcome(t), 0)
	// The turn ran across the kill. Releasing its last block lets the turn end, and the holder, which already has the BIG
	// prompt, writes it as the turn after it. The restarted orreryd does not write it again.
	writeFile(t, filepath.Join(dir, "fakeclaude.release"), "", 0o600)
	// The BIG prompt is written as the turn after TRICKLEHELD, so that turn's end is followed and records no done state of
	// its own. Only the BIG turn's own end shows it finished.
	f.waitForHistory(t, id, func(h store.EngineHistory) bool { return turnEndsAfterBlock(h, "fake reply 3") })
	var wantTrickle []string
	for k := 1; k <= 60; k++ {
		wantTrickle = append(wantTrickle, fmt.Sprintf("fake trickle 2.%d", k))
	}
	history := f.historyOf(t, id)
	if got := assistantTexts(t, history, "fake trickle 2."); !slices.Equal(got, wantTrickle) {
		t.Fatalf("trickle blocks of %s = %q, want each of the 60 once, in order", id, got)
	}
	if got := assistantTexts(t, history, "fake reply "); !slices.Equal(got, []string{"fake reply 1", "fake reply 3"}) {
		t.Fatalf("replies of %s = %q, want fake reply 1 and fake reply 3 once each", id, got)
	}
	if n := completedTurns(history); n != 3 {
		t.Fatalf("completed turns of %s = %d, want 3", id, n)
	}
	for _, marker := range []string{"TRICKLE", "BIG"} {
		if n := promptsWritten(t, dir, marker); n != 1 {
			t.Fatalf("fake claude read the %s prompt %d times, want 1", marker, n)
		}
	}
	f.stopScoped(t, id, dir)
	wantExit(t, restarted.stop(t), 0)
}

// promptsStoredWith returns how many engine_prompt events of history have text that starts with prefix.
func promptsStoredWith(t *testing.T, history store.EngineHistory, prefix string) int {
	t.Helper()
	n := 0
	for _, event := range history.Events {
		if event.Kind != store.EventEnginePrompt {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &payload); err != nil {
			t.Fatalf("decode prompt payload %q: %v", event.Payload, err)
		}
		if strings.HasPrefix(payload.Text, prefix) {
			n++
		}
	}
	return n
}

// startUnstoredTurn sends prompt to session id with its holder paused and the store write-locked, so the lines the turn
// writes reach the holder's spool but not the store. On a fleet host the prompt reaches the holder through a Write that is
// stored as an item of the controller's inbox, so the lock is taken once the node has taken that Write: a lock taken before
// the Write is queued would keep it out of the inbox, and the prompt would never reach the holder. The holder resumes once
// the lock is held, and the call returns when the holder's spool holds marker. It fails unless the store holds no block
// whose text starts with prefix, the turn's blocks, at that point. It returns the say process and the function that releases
// the lock. The release is not registered at cleanup: the lock's release needs the test's context, which ends before cleanups
// run.
func startUnstoredTurn(
	t *testing.T, f *engineFixture, driver *clock.Driver, id, holderDir, prompt, prefix, marker string,
) (*orreryProcess, func()) {
	t.Helper()
	inbox, err := store.Open(t.Context(), f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store for the controller's inbox: %v", err)
	}
	t.Cleanup(func() { inbox.Close() })
	before := newestWriteID(t, inbox)
	resume := pauseHolder(t, holderPID(t, holderDir))
	// The say reads driver's clock, so the retry window it waits out after the kill passes once the test advances the clock.
	say := startBinary(t, "orrery", clockEnv(f.env, driver), "session", "say", id, prompt)
	f.waitForEvent(t, id, store.EventEnginePrompt, fmt.Sprintf(`"text":"%s"`, prompt))
	waitUntil(t, func() bool { return writeTakenAfter(t, inbox, before) })
	release := holdWriteLock(t, f.dbPath)
	resume()
	waitForOutput(t, holderDir, marker)
	if got := assistantTexts(t, f.historyOf(t, id), prefix); len(got) != 0 {
		t.Fatalf("store holds %q of the %s turn before the kill, want none", got, prompt)
	}
	return say, release
}

// newestWriteID returns the id of the newest Write item in the inbox of the controller's host, or 0 when there is none.
func newestWriteID(t *testing.T, st *store.Store) int64 {
	t.Helper()
	items, err := st.InboxItemsOfKind(t.Context(), testHost, fleetv1.WorkKind_WORK_KIND_WRITE)
	if err != nil {
		t.Fatalf("list Write items of %s: %v", testHost, err)
	}
	var newest int64
	for _, item := range items {
		newest = max(newest, item.ID)
	}
	return newest
}

// writeTakenAfter reports whether a Write item of the controller's host, newer than before, has been taken by its node.
func writeTakenAfter(t *testing.T, st *store.Store, before int64) bool {
	t.Helper()
	items, err := st.InboxItemsOfKind(t.Context(), testHost, fleetv1.WorkKind_WORK_KIND_WRITE)
	if err != nil {
		t.Fatalf("list Write items of %s: %v", testHost, err)
	}
	for _, item := range items {
		if item.ID > before && !item.Taken.IsZero() {
			return true
		}
	}
	return false
}

// holderPID returns the pid of the holder that runs a session, from the pids record in its holder directory.
func holderPID(t *testing.T, holderDir string) int {
	t.Helper()
	pids, err := holder.ReadPids(holderDir)
	if err != nil {
		t.Fatalf("read pids of holder %s: %v", holderDir, err)
	}
	return pids.Holder
}

// pauseHolder stops the process pid with SIGSTOP, waits until /proc shows it stopped, and returns the function that
// continues it. The function also runs at cleanup, so a test that fails first does not leave the holder stopped.
func pauseHolder(t *testing.T, pid int) func() {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop holder %d: %v", pid, err)
	}
	waitUntil(t, func() bool { return procState(t, pid) == "T" })
	var once sync.Once
	resume := func() {
		once.Do(func() {
			if err := syscall.Kill(pid, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
				t.Errorf("continue holder %d: %v", pid, err)
			}
		})
	}
	t.Cleanup(resume)
	return resume
}

// procState returns the state letter /proc gives pid, or "" when /proc holds no stat for it.
func procState(t *testing.T, pid int) string {
	t.Helper()
	state, err := procStateRead(os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)))
	if err != nil {
		t.Fatalf("read stat of pid %d: %v", pid, err)
	}
	return state
}

// procStateRead returns the state letter of a stat that /proc gives, from the read's raw bytes and error. A process that
// has disappeared, before the open (ENOENT) or between the open and the read (ESRCH), has no state and no error.
func procStateRead(raw []byte, err error) (string, error) {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, after, found := strings.Cut(string(raw), ") ")
	fields := strings.Fields(after)
	if !found || len(fields) == 0 || len(fields[0]) != 1 {
		return "", fmt.Errorf("stat has no valid state: %q", raw)
	}
	return fields[0], nil
}

// procExited reports whether a state letter of /proc is one of a process that has ended: a zombie (Z), or dead (X). No
// state is a process that has disappeared.
func procExited(state string) bool {
	return state == "" || state == "Z" || state == "X"
}

// waitProcessExited waits until /proc shows pid as ended.
func waitProcessExited(t *testing.T, pid int) {
	t.Helper()
	waitUntil(t, func() bool { return procExited(procState(t, pid)) })
}

func TestHolderProcExitErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		stat    string
		readErr error
		state   string
		exited  bool
		wantErr bool
	}{
		{name: "ENOENT", readErr: fmt.Errorf("open stat: %w", syscall.ENOENT), exited: true},
		{name: "ESRCH", readErr: fmt.Errorf("read stat: %w", syscall.ESRCH), exited: true},
		{name: "stopped", stat: "123 (holder) T 1", state: "T"},
		{name: "live", stat: "123 (holder) R 1", state: "R"},
		{name: "zombie", stat: "123 (holder) Z 1", state: "Z", exited: true},
		{name: "dead", stat: "123 (holder) X 1", state: "X", exited: true},
		{name: "permission", readErr: syscall.EACCES, wantErr: true},
		{name: "unrelated-error", readErr: syscall.EIO, wantErr: true},
		{name: "malformed", stat: "123 (holder) ", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, err := procStateRead([]byte(tc.stat), tc.readErr)
			if (err != nil) != tc.wantErr || (tc.wantErr && tc.readErr != nil && !errors.Is(err, tc.readErr)) {
				t.Fatalf("error = %v, wantErr = %t, read error = %v", err, tc.wantErr, tc.readErr)
			}
			if err == nil && (state != tc.state || procExited(state) != tc.exited) {
				t.Fatalf("state = %q, exited = %t, want %q, %t", state, procExited(state), tc.state, tc.exited)
			}
		})
	}
}

func TestProcStateRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		raw     string
		readErr error
		want    string
		wantErr bool
	}{
		{name: "wrapped_ESRCH", readErr: &os.PathError{Op: "read", Path: "/proc/42/stat", Err: syscall.ESRCH}},
		{name: "not_exist", readErr: fs.ErrNotExist},
		{name: "permission_error", readErr: fs.ErrPermission, wantErr: true},
		{name: "malformed_stat", raw: "42 (worker) ", wantErr: true},
		{name: "multicharacter_state", raw: "42 (worker) RS 1", wantErr: true},
		{name: "live_state", raw: "42 (worker thread) S 1 2", want: "S"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state, err := procStateRead([]byte(tc.raw), tc.readErr)
			if state != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("got state %q, error %v, want state %q, wantErr %t", state, err, tc.want, tc.wantErr)
			}
			switch {
			case err != nil:
				if tc.readErr != nil && !errors.Is(err, tc.readErr) {
					t.Fatalf("lost read error %v in %v", tc.readErr, err)
				}
				t.Logf("error: %v", err)
			case state == "":
				t.Logf("absent: %v returned state %q, error %v", tc.readErr, state, err)
			default:
				t.Logf("state %s", state)
			}
		})
	}
	for _, tc := range []struct {
		name, op string
		cause    error
		wantErr  error
	}{
		{"missing-file", "open", syscall.ENOENT, nil},
		{"permission-error", "open", syscall.EACCES, fs.ErrPermission},
	} {
		err := &fs.PathError{Op: tc.op, Path: "/proc/42/stat", Err: tc.cause}
		state, gotErr := procStateRead(nil, err)
		t.Logf("%s: %v returned state %q, error %v", tc.name, err, state, gotErr)
		if state != "" || !errors.Is(gotErr, tc.wantErr) {
			t.Errorf("%s: want empty state and error %v", tc.name, tc.wantErr)
		}
	}
	for _, want := range []string{"R", "S", "T", "Z", "X"} {
		state, err := procStateRead([]byte("42 (holder) "+want+" 1"), nil)
		t.Logf("live-state (R/S), stopped (T), exited (Z/X) control %s returned %q", want, state)
		if err != nil || state != want {
			t.Errorf("state %s: got %q, %v", want, state, err)
		}
	}
	if _, err := procStateRead([]byte("42 (holder) "), nil); err == nil {
		t.Error("accepted stat without a state")
	}
}

// holderOutput returns the stdout that the holder in holderDir spools, in order. A segment the holder deletes while it is
// read is skipped: the holder deletes only segments below a replay-from the store has passed.
func holderOutput(t *testing.T, holderDir string) string {
	t.Helper()
	entries, err := os.ReadDir(holderDir)
	if err != nil {
		t.Fatalf("read holder dir %s: %v", holderDir, err)
	}
	var segments []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "stdout-") {
			segments = append(segments, entry.Name())
		}
	}
	// Segment names carry a fixed-width offset, so their lexical order is their stream order.
	slices.Sort(segments)
	var out strings.Builder
	for _, name := range segments {
		raw, err := os.ReadFile(filepath.Join(holderDir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("read spool segment %s: %v", name, err)
		}
		out.Write(raw)
	}
	return out.String()
}

// waitForOutput waits until the holder in holderDir has spooled marker from the fake claude's stdout.
func waitForOutput(t *testing.T, holderDir, marker string) {
	t.Helper()
	waitUntil(t, func() bool {
		return strings.Contains(holderOutput(t, holderDir), marker)
	})
}

// promptsWritten counts the lines of the fake claude's stdin log in dir that hold marker: one for each prompt it read.
func promptsWritten(t *testing.T, dir, marker string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("read fake claude stdin log: %v", err)
	}
	n := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		if strings.Contains(line, marker) {
			n++
		}
	}
	return n
}

// assistantTexts returns the text of each finished assistant text block in history whose text starts with prefix, in
// stored order.
func assistantTexts(t *testing.T, history store.EngineHistory, prefix string) []string {
	t.Helper()
	var texts []string
	for _, ev := range history.Events {
		if ev.Kind != store.EventEngineBlock {
			continue
		}
		var block engineBlock
		if err := json.Unmarshal([]byte(ev.Payload), &block); err != nil {
			t.Fatalf("decode block %s: %v", ev.Payload, err)
		}
		if block.Role == "assistant" && block.Kind == "text" && strings.HasPrefix(block.Text, prefix) {
			texts = append(texts, block.Text)
		}
	}
	return texts
}

// completedTurns counts the turns history records as completed: one engine_turn_ended event for each turn whose result
// reported the completed terminal reason.
func completedTurns(history store.EngineHistory) int {
	n := 0
	for _, ev := range history.Events {
		if ev.Kind == store.EventEngineTurnEnded && strings.Contains(ev.Payload, `"terminalReason":"completed"`) {
			n++
		}
	}
	return n
}

// turnEndsAfterBlock reports whether history holds the assistant block text and, after it, an engine_turn_ended event:
// the end of the turn the block is in. A session's state cannot show that: a turn started by a prompt sent while
// another turn ran records no working state, so the state reads done while it runs.
func turnEndsAfterBlock(history store.EngineHistory, text string) bool {
	seen := false
	for _, ev := range history.Events {
		switch {
		case seen && ev.Kind == store.EventEngineTurnEnded:
			return true
		case !seen && ev.Kind == store.EventEngineBlock:
			var block engineBlock
			seen = json.Unmarshal([]byte(ev.Payload), &block) == nil && block.Role == "assistant" && block.Text == text
		}
	}
	return false
}

// unfinishedIs reports whether history holds exactly one unfinished text, and that text is want.
func unfinishedIs(history store.EngineHistory, want string) bool {
	return len(history.Unfinished) == 1 && history.Unfinished[0].Text == want
}

// turnDone reports whether the stored state of a session is done, the state a finished turn leaves it in.
func turnDone(history store.EngineHistory) bool {
	return history.State == "done"
}

// waitForUnfinished waits until the stored unfinished text of session id is exactly want.
func (f *engineFixture) waitForUnfinished(t *testing.T, id, want string) {
	t.Helper()
	f.waitForHistory(t, id, func(h store.EngineHistory) bool { return unfinishedIs(h, want) })
}

// historyOf reads the stored history of session id once, failing the test when the read fails.
func (f *engineFixture) historyOf(t *testing.T, id string) store.EngineHistory {
	t.Helper()
	history, err := f.reader.EngineHistory(t.Context(), id, 0, engineHistoryLimit)
	if err != nil {
		t.Fatalf("read history of %s: %v", id, err)
	}
	return history
}

// stopScoped asks session id to stop, waits for the store to record it stopped, and waits until /proc shows the fake
// claude it started in dir has ended.
func (f *engineFixture) stopScoped(t *testing.T, id, dir string) {
	t.Helper()
	wantExit(t, f.orrery(t, "session", "stop", id), 0)
	f.waitForHistory(t, id, func(h store.EngineHistory) bool { return h.State == "stopped" })
	waitProcessExited(t, fakeClaudePID(t, dir))
}

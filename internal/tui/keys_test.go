package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/archive"
	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/closer"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/shell"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// keyPanes is synthetic panes in two directories. Display order is %1, %2, %4, %3: alpha's
// waiting pane first, then its unseen done pane, then beta's unseen done pane, then beta's
// working pane. %2 and %4 are unseen.
func keyPanes() []protocol.Pane {
	return []protocol.Pane{
		{ID: "%1", Session: "s1", Cwd: "/home/user/src/alpha", State: protocol.StateWaiting,
			Label: "alpha-review", Summary: "needs approval", Changed: 1699999880, Seen: 1699999880},
		{ID: "%2", Session: "s2", Cwd: "/home/user/src/alpha", State: protocol.StateDone,
			Label: "alpha-tests", Summary: "ran 14 tests", Changed: 1699999970, Seen: 1699999700},
		{ID: "%3", Session: "s3", Cwd: "/home/user/src/beta", State: protocol.StateWorking,
			Label: "beta-build", Summary: "compiling", Changed: 1699996400, Seen: 1699999000},
		{ID: "%4", Session: "s4", Cwd: "/home/user/src/beta", State: protocol.StateDone,
			Label: "beta-notes", Summary: "wrote notes", Changed: 1699999900, Seen: 1699999000},
	}
}

// keyMsg returns the key press named by name: a single character, or one of the special
// names down, up, esc, backspace, and enter.
func keyMsg(name string) tea.KeyPressMsg {
	special := map[string]rune{
		"down":      tea.KeyDown,
		"up":        tea.KeyUp,
		"esc":       tea.KeyEscape,
		"backspace": tea.KeyBackspace,
		"enter":     tea.KeyEnter,
	}
	if code, ok := special[name]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	code := []rune(name)[0]
	return tea.KeyPressMsg{Code: code, Text: name}
}

// loadedModel returns a model at the golden size with panes loaded from source and every
// command settled.
func loadedModel(t *testing.T, source func() ([]protocol.Pane, error)) model {
	t.Helper()
	m := newModel(source,
		func(id string) (string, error) { return "preview " + id, nil },
		func() time.Time { return time.Unix(testNowUnix, 0) },
	)
	next, _ := m.Update(tea.WindowSizeMsg{Width: treeWidth, Height: treeHeight})
	return modelOf(t, settle(t, next, m.loadPanes()))
}

// modelOf asserts that m is a model and returns it.
func modelOf(t *testing.T, m tea.Model) model {
	t.Helper()
	got, ok := m.(model)
	if !ok {
		t.Fatalf("model type = %T, want tui.model", m)
	}
	return got
}

// press sends the named key to m and settles the commands it returns.
func press(t *testing.T, m model, name string) model {
	t.Helper()
	next, cmd := m.Update(keyMsg(name))
	return modelOf(t, settle(t, next, cmd))
}

// pressAll sends each named key to m in order.
func pressAll(t *testing.T, m model, names ...string) model {
	t.Helper()
	for _, name := range names {
		m = press(t, m, name)
	}
	return m
}

// typeText sends each character of text to m as a key press.
func typeText(t *testing.T, m model, text string) model {
	t.Helper()
	for _, r := range text {
		m = press(t, m, string(r))
	}
	return m
}

// ids returns the pane IDs in order.
func ids(panes []protocol.Pane) []string {
	out := make([]string, 0, len(panes))
	for _, p := range panes {
		out = append(out, p.ID)
	}
	return out
}

// sameIDs reports whether got lists want in order.
func sameIDs(got []protocol.Pane, want []string) bool {
	return strings.Join(ids(got), ",") == strings.Join(want, ",")
}

// staticSource returns keyPanes on every load.
func staticSource() ([]protocol.Pane, error) {
	return keyPanes(), nil
}

// assertCursor fails unless the cursor is on paneID and the preview captured paneID.
func assertCursor(t *testing.T, m model, paneID string) {
	t.Helper()
	cur, ok := m.current()
	if !ok || cur.ID != paneID {
		t.Fatalf("cursor on %q (ok=%v), want %q", cur.ID, ok, paneID)
	}
	if m.previewID != paneID || m.preview != "preview "+paneID {
		t.Fatalf("preview = %q for %q, want %q for %q", m.preview, m.previewID, "preview "+paneID, paneID)
	}
}

// quits reports whether cmd produces a quit message.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// assertQuit fails unless cmd is a quit command.
func assertQuit(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if !quits(cmd) {
		t.Fatal("key did not quit, want quit")
	}
}

func TestKeyJMovesCursorAndRecapturesPreview(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "j")
	assertCursor(t, m, "%2")
}

func TestKeyJClampsAtLastRow(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "j", "j", "j", "j", "j")
	assertCursor(t, m, "%3")
}

func TestKeyKMovesCursorUpAndClampsAtFirstRow(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "j", "j", "k")
	assertCursor(t, m, "%2")
	m = pressAll(t, m, "k", "k", "k")
	assertCursor(t, m, "%1")
}

func TestKeyDownMovesCursorLikeJ(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "down")
	assertCursor(t, m, "%2")
	m = pressAll(t, m, "down", "down", "down", "down")
	assertCursor(t, m, "%3")
}

func TestKeyUpMovesCursorLikeK(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "down", "down", "up")
	assertCursor(t, m, "%2")
	m = pressAll(t, m, "up", "up", "up")
	assertCursor(t, m, "%1")
}

func TestKeyNJumpsToNextUnseenAndWraps(t *testing.T) {
	m := loadedModel(t, staticSource)
	m = press(t, m, "n")
	assertCursor(t, m, "%2")
	m = press(t, m, "n")
	assertCursor(t, m, "%4")
	m = press(t, m, "n")
	assertCursor(t, m, "%2")
}

func TestKeyNStaysWhenNoUnseenRow(t *testing.T) {
	seenPanes := func() ([]protocol.Pane, error) {
		panes := keyPanes()
		for i := range panes {
			panes[i].Seen = panes[i].Changed
		}
		return panes, nil
	}
	m := pressAll(t, loadedModel(t, seenPanes), "j", "n")
	assertCursor(t, m, "%2")
}

func TestKeySlashTypingFiltersRows(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "/")
	m = typeText(t, m, "ALPHA")
	if !sameIDs(m.rows(), []string{"%1", "%2"}) {
		t.Fatalf("visible rows = %v, want [%%1 %%2]", ids(m.rows()))
	}
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/ALPHA" {
		t.Fatalf("filter line = %q, want %q", first, "/ALPHA")
	}
}

func TestFilterMatchesLabelSummarySessionAndDir(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"dir case-insensitive", "SRC/BETA", []string{"%4", "%3"}},
		{"label case-insensitive", "BETA-B", []string{"%3"}},
		{"summary", "compiling", []string{"%3"}},
		{"session", "s4", []string{"%4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := typeText(t, pressAll(t, loadedModel(t, staticSource), "/"), tc.query)
			if !sameIDs(m.rows(), tc.want) {
				t.Fatalf("visible rows = %v, want %v", ids(m.rows()), tc.want)
			}
		})
	}
}

func TestFilterHidesEmptyGroups(t *testing.T) {
	m := typeText(t, pressAll(t, loadedModel(t, staticSource), "/"), "alpha")
	frame := m.View().Content
	if strings.Contains(frame, "/home/user/src/beta") {
		t.Fatalf("empty beta group shown:\n%s", frame)
	}
	if !strings.Contains(frame, "/home/user/src/alpha") {
		t.Fatalf("alpha group hidden:\n%s", frame)
	}
}

func TestKeyBackspaceDeletesLastCharacter(t *testing.T) {
	m := typeText(t, pressAll(t, loadedModel(t, staticSource), "/"), "beta")
	m = press(t, m, "backspace")
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/bet" {
		t.Fatalf("filter line = %q, want %q", first, "/bet")
	}
	if !sameIDs(m.rows(), []string{"%4", "%3"}) {
		t.Fatalf("visible rows = %v, want [%%4 %%3]", ids(m.rows()))
	}
}

func TestKeyEnterKeepsFilterAndLeavesInput(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "/")
	m = typeText(t, m, "beta")
	m = press(t, m, "enter")
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/beta" {
		t.Fatalf("filter line = %q, want %q", first, "/beta")
	}
	m = press(t, m, "j")
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/beta" {
		t.Fatalf("filter line after j = %q, want %q; j must move, not type", first, "/beta")
	}
	assertCursor(t, m, "%3")
}

func TestKeyEscClearsFilter(t *testing.T) {
	m := typeText(t, pressAll(t, loadedModel(t, staticSource), "/"), "beta")
	next, cmd := m.Update(keyMsg("esc"))
	if quits(cmd) {
		t.Fatal("esc in filter input quit, want it to clear the filter only")
	}
	m = modelOf(t, settle(t, next, cmd))
	if !sameIDs(m.rows(), []string{"%1", "%2", "%4", "%3"}) {
		t.Fatalf("visible rows = %v after esc, want all rows", ids(m.rows()))
	}
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/home/user/src/alpha" {
		t.Fatalf("first line = %q after esc, want the alpha group header", first)
	}
}

func TestFilterTypesQAsText(t *testing.T) {
	m := pressAll(t, loadedModel(t, staticSource), "/")
	next, cmd := m.Update(keyMsg("q"))
	if quits(cmd) {
		t.Fatal("q in filter input quit, want it typed into the filter")
	}
	m = modelOf(t, settle(t, next, cmd))
	if first := strings.Split(m.View().Content, "\n")[0]; first != "/q" {
		t.Fatalf("filter line = %q, want %q", first, "/q")
	}
}

func TestKeyEscCloses(t *testing.T) {
	_, cmd := loadedModel(t, staticSource).Update(keyMsg("esc"))
	assertQuit(t, cmd)
}

func TestKeyQCloses(t *testing.T) {
	_, cmd := loadedModel(t, staticSource).Update(keyMsg("q"))
	assertQuit(t, cmd)
}

func TestRunQCloses(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan runOutcome, 1)
	go func() {
		res, err := Run(ctx, Options{
			Panes:  func(context.Context) ([]protocol.Pane, error) { return nil, nil },
			Input:  strings.NewReader("q"),
			Output: io.Discard,
		})
		done <- runOutcome{result: res, err: err}
	}()
	got := <-done
	if got.err != nil {
		t.Fatalf("Run: %v", got.err)
	}
	if got.result.Action != ActionClose {
		t.Fatalf("Run action = %q, want %q", got.result.Action, ActionClose)
	}
}

func TestReloadKeepsCursorOnSamePane(t *testing.T) {
	panes := keyPanes()
	m := pressAll(t, loadedModel(t, func() ([]protocol.Pane, error) { return panes, nil }), "j")
	assertCursor(t, m, "%2")

	reordered := keyPanes()
	reordered[0].State = protocol.StateDone
	panes = reordered
	m = modelOf(t, settle(t, m, m.loadPanes()))
	if !sameIDs(m.rows(), []string{"%2", "%1", "%4", "%3"}) {
		t.Fatalf("visible rows = %v after reorder", ids(m.rows()))
	}
	assertCursor(t, m, "%2")
}

func TestReloadClampsWhenCursorPaneIsGone(t *testing.T) {
	panes := keyPanes()
	m := pressAll(t, loadedModel(t, func() ([]protocol.Pane, error) { return panes, nil }), "j", "j", "j")
	assertCursor(t, m, "%3")

	var kept []protocol.Pane
	for _, p := range keyPanes() {
		if p.ID != "%3" {
			kept = append(kept, p)
		}
	}
	panes = kept
	m = modelOf(t, settle(t, m, m.loadPanes()))
	assertCursor(t, m, "%4")
}

// actionPane is one pane of a synthetic tmux layout. dir is a directory name under the
// test's temp dir, and changed is the @orrery_changed value.
type actionPane struct {
	session string
	dir     string
	state   protocol.State
	label   string
	changed string
	// claude and transcript are the @orrery_claude_session and @orrery_transcript values of a
	// Claude pane. A pane with an empty claude has neither option set.
	claude     string
	transcript string
}

// seenBefore is the @orrery_seen value every layout pane starts with. An action that marks a
// pane seen replaces it with the current time.
const seenBefore = "100"

// actionLayout is the layout the action tests run against. The invoking client is on s1 and a
// second client on s4. The tree shows s1 (waiting), then s2 (unseen) in alpha, then s3 and s4
// (working) in beta, so the rows are %A, %B, %C, %D in that order.
func actionLayout() []actionPane {
	return []actionPane{
		{session: "s1", dir: "alpha", state: protocol.StateWaiting, label: "alpha-review", changed: "100"},
		{session: "s2", dir: "alpha", state: protocol.StateDone, label: "alpha-tests", changed: "200"},
		{session: "s3", dir: "beta", state: protocol.StateWorking, label: "beta-build", changed: "100"},
		{session: "s4", dir: "beta", state: protocol.StateWorking, label: "beta-notes", changed: "100"},
	}
}

// actionTree is a private tmux server holding one pane per layout entry, with the invoking
// client attached to s1 and a second client to s4. panes maps each session to its pane ID.
type actionTree struct {
	t        *testing.T
	client   *tmuxctl.Client
	base     string
	archive  string
	labels   []string
	panes    map[string]string
	invoking string
	other    string
	// src is the wait source of the test's waits, and the directory the tree's hooks and panes write into.
	src *waitSource
	// reports records the seen reports the tree sends. A nil log passes the tree no reporter.
	reports *seenLog
}

// seenLog is a fake SeenReporter that records each report in order. changed, when set, gets a
// signal after each report.
type seenLog struct {
	mu      sync.Mutex
	reports []seenReport
	changed chan struct{}
}

// seenReport is one call to a seenLog.
type seenReport struct {
	pane string
	seen int64
}

// report records one seen report.
func (l *seenLog) report(pane string, seen int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reports = append(l.reports, seenReport{pane: pane, seen: seen})
	signal(l.changed)
	return nil
}

// got returns a copy of the reports so far.
func (l *seenLog) got() []seenReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.reports)
}

// reporter returns the log's report method, or nil for a nil log.
func (l *seenLog) reporter() cli.SeenReporter {
	if l == nil {
		return nil
	}
	return l.report
}

// reportedOnce returns nil when the log holds exactly one report, for pane, carrying the value of
// the pane's @orrery_seen option.
func (a *actionTree) reportedOnce(log *seenLog, pane string) error {
	reports := log.got()
	if len(reports) != 1 {
		return fmt.Errorf("%d seen reports, want 1", len(reports))
	}
	if reports[0].pane != pane {
		return fmt.Errorf("reported pane %s, want %s", reports[0].pane, pane)
	}
	stored, _, err := a.client.PaneOption(a.t.Context(), pane, protocol.OptionSeen)
	if err != nil {
		return fmt.Errorf("seen of %s: %w", pane, err)
	}
	if got := strconv.FormatInt(reports[0].seen, 10); got != stored {
		return fmt.Errorf("reported seen %s, stored @orrery_seen %s", got, stored)
	}
	return nil
}

// newActionTree builds layout on a fresh private server and attaches the two clients. src is the test's wait source,
// made by the test before the server, so that its cleanup runs after the server is killed.
func newActionTree(t *testing.T, src *waitSource, layout []actionPane) *actionTree {
	t.Helper()
	a := newLayoutTree(t, src, layout)
	a.invoking = a.attach("s1", 80, 24)
	a.other = a.attach("s4", 200, 60)
	return a
}

// newLayoutTree builds layout on a fresh private server without attaching any client. The
// archive file is under the test's temp dir.
func newLayoutTree(t *testing.T, src *waitSource, layout []actionPane) *actionTree {
	t.Helper()
	a := &actionTree{
		t:       t,
		client:  tuiServer(t),
		base:    t.TempDir(),
		archive: filepath.Join(t.TempDir(), "archive.jsonl"),
		panes:   map[string]string{},
		src:     src,
		reports: &seenLog{changed: src.changed},
	}
	for _, p := range layout {
		a.addPane(p)
	}
	a.setChangeHooks(src.dir)
	return a
}

// setChangeHooks sets each hook that names a change to append to the changes file in dir, after the change the hook
// names: a session or window created or removed, a pane option set, and a client attached, detached, moved or resized.
// A client is attached before its size is known, so its resize is a change of its own that a wait must see. A '#' is
// doubled, since run-shell expands formats in its command.
func (a *actionTree) setChangeHooks(dir string) {
	a.t.Helper()
	command := fmt.Sprintf("run-shell -b 'printf . >> %s'",
		strings.ReplaceAll(filepath.Join(dir, "changes"), "#", "##"))
	hooks := []string{
		"after-new-session", "after-new-window", "after-split-window", "after-kill-pane", "after-set-option",
		"client-attached", "client-detached", "client-resized", "client-session-changed", "session-closed",
		"window-unlinked",
	}
	for _, hook := range hooks {
		if _, err := a.client.Run(a.t.Context(), "set-hook", "-g", hook, command); err != nil {
			a.t.Fatalf("set-hook %s: %v", hook, err)
		}
	}
}

// dir returns the path of the layout directory name.
func (a *actionTree) dir(name string) string {
	return filepath.Join(a.base, name)
}

// addPane creates the session for p, running a long-lived command in p's directory, and sets
// the @orrery options the tree reads.
func (a *actionTree) addPane(p actionPane) {
	a.t.Helper()
	out, err := a.client.Run(a.t.Context(), "-f", tuiNoConfig, "new-session", "-d", "-P", "-F", "#{pane_id}",
		"-s", p.session, "-c", a.base, a.paneCommand(p))
	if err != nil {
		a.t.Fatalf("new-session %s: %v", p.session, err)
	}
	id := strings.TrimSpace(out)
	a.panes[p.session] = id
	a.setOptions(id, p)
	a.awaitPaneDir(id, p)
}

// splitPane adds a pane to the session p.session, running the command addPane runs there, and
// sets the @orrery options the tree reads.
func (a *actionTree) splitPane(p actionPane) {
	a.t.Helper()
	out, err := a.client.Run(a.t.Context(), "split-window", "-d", "-P", "-F", "#{pane_id}",
		"-t", "="+p.session+":", "-c", a.base, a.paneCommand(p))
	if err != nil {
		a.t.Fatalf("split-window %s: %v", p.session, err)
	}
	id := strings.TrimSpace(out)
	a.setOptions(id, p)
	a.awaitPaneDir(id, p)
}

// awaitPaneDir waits until pane id is in the directory of p. The pane starts in the base directory and cds into its
// own (paneCommand), and the tree reads a pane's directory from tmux's pane_current_path, so a tree started before the
// cd would take the base directory as the pane's group. The pane appends to the changes file after its cd, which wakes
// the wait.
func (a *actionTree) awaitPaneDir(id string, p actionPane) {
	a.t.Helper()
	want := a.dir(p.dir)
	waitFor(a.t, a.src, "pane "+id+" in "+want, func() error {
		got, err := a.client.Run(a.t.Context(), "display-message", "-p", "-t", id, "#{pane_current_path}")
		if err != nil {
			return fmt.Errorf("pane path of %s: %w", id, err)
		}
		if got = strings.TrimSuffix(got, "\n"); got != want {
			return fmt.Errorf("pane %s path = %q, want %q", id, got, want)
		}
		return nil
	})
}

// paneCommand creates the directory of p and returns the long-lived command its pane runs there.
func (a *actionTree) paneCommand(p actionPane) string {
	a.t.Helper()
	dir := a.dir(p.dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.t.Fatalf("mkdir %s: %v", dir, err)
	}
	// The pane starts in the base directory and cds into dir: new-session -c expands formats in
	// its directory, so a directory whose name holds a format cannot be its start directory. The
	// pane appends to the changes file after the cd, so a wait on its directory sees the cd.
	changes := filepath.Join(a.src.dir, "changes")
	return "cd " + shellQuote(dir) + " && printf . >> " + shellQuote(changes) + " && exec sleep infinity"
}

// setOptions sets the @orrery options of pane id from p and records p's label.
func (a *actionTree) setOptions(id string, p actionPane) {
	a.t.Helper()
	a.labels = append(a.labels, p.label)
	options := map[string]string{
		protocol.OptionState:   string(p.state),
		protocol.OptionLabel:   p.label,
		protocol.OptionChanged: p.changed,
		protocol.OptionSeen:    seenBefore,
	}
	if p.claude != "" {
		options[protocol.OptionClaudeSession] = p.claude
		options[protocol.OptionTranscript] = p.transcript
	}
	for name, value := range options {
		if err := a.client.SetPaneOption(a.t.Context(), id, name, value); err != nil {
			a.t.Fatalf("set %s on %s: %v", name, id, err)
		}
	}
}

// shellQuote returns value as one single-quoted word of a POSIX shell command.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// attach starts a client of cols by rows on session through script, with its stdin held open
// until cleanup, and returns its tty once tmux lists it. A client that exits before tmux lists it
// fails the test: no hook would fire for it, so the wait would never end.
func (a *actionTree) attach(session string, cols, rows int) string {
	a.t.Helper()
	socket, err := a.client.Run(a.t.Context(), "display-message", "-p", "#{socket_path}")
	if err != nil {
		a.t.Fatalf("socket path: %v", err)
	}
	command := fmt.Sprintf("stty cols %d rows %d; tmux -S %s attach -t %s",
		cols, rows, strings.TrimSpace(socket), session)
	cmd := exec.CommandContext(a.t.Context(), "script", "-qfc", command, "/dev/null")
	cmd.Env = append(withoutEnv(os.Environ(), "TMUX"), "TERM=xterm-256color")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		a.t.Fatalf("stdin pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		a.t.Fatalf("start client on %s: %v", session, err)
	}
	// exited closes once the client has exited, with its Wait error in waitErr, and the exit wakes the wait below.
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(exited)
		signal(a.src.changed)
	}()
	a.t.Cleanup(func() {
		_ = stdin.Close()
		<-exited
	})

	var tty string
	waitFor(a.t, a.src, "client on "+session, func() error {
		select {
		case <-exited:
			a.t.Fatalf("client on %s exited before tmux listed it: %v", session, waitErr)
		default:
		}
		clients, err := a.clients()
		if err != nil {
			return err
		}
		for clientTTY, clientSession := range clients {
			if clientSession == session {
				tty = clientTTY
				return nil
			}
		}
		return fmt.Errorf("no client on %s in %v", session, clients)
	})
	return tty
}

// withoutEnv returns env without the entries for name, so that a client started from a
// process inside tmux does not refuse to attach.
func withoutEnv(env []string, name string) []string {
	var kept []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			kept = append(kept, kv)
		}
	}
	return kept
}

// clientInfo is one attached client as list-clients reports it.
type clientInfo struct {
	tty     string
	session string
	width   int
	height  int
}

// listClients returns each attached client with the session it shows and its size.
func (a *actionTree) listClients() ([]clientInfo, error) {
	out, err := a.client.Run(a.t.Context(), "list-clients", "-F",
		"#{client_tty} #{client_session} #{client_width} #{client_height}")
	if err != nil {
		return nil, fmt.Errorf("list-clients: %w", err)
	}
	var got []clientInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 4 {
			return nil, fmt.Errorf("list-clients line %q: want 4 fields", line)
		}
		width, errWidth := strconv.Atoi(fields[2])
		height, errHeight := strconv.Atoi(fields[3])
		if err := errors.Join(errWidth, errHeight); err != nil {
			return nil, fmt.Errorf("list-clients size in %q: %w", line, err)
		}
		got = append(got, clientInfo{tty: fields[0], session: fields[1], width: width, height: height})
	}
	return got, nil
}

// checkClients returns nil when the invoking client shows invokingSession and the second client
// still shows s4.
func (a *actionTree) checkClients(invokingSession string) error {
	clients, err := a.clients()
	if err != nil {
		return err
	}
	if got := clients[a.invoking]; got != invokingSession {
		return fmt.Errorf("invoking client shows %s, want %s", got, invokingSession)
	}
	if got := clients[a.other]; got != "s4" {
		return fmt.Errorf("second client shows %s, want s4", got)
	}
	return nil
}

// hasSession reports whether session exists on the server.
func (a *actionTree) hasSession(session string) (bool, error) {
	out, err := a.client.Run(a.t.Context(), "list-sessions", "-F", "#{session_name}")
	if err != nil {
		return false, fmt.Errorf("list-sessions: %w", err)
	}
	return slices.Contains(strings.Fields(out), session), nil
}

// clients returns the session each attached client shows, keyed by tty.
func (a *actionTree) clients() (map[string]string, error) {
	infos, err := a.listClients()
	if err != nil {
		return nil, err
	}
	got := map[string]string{}
	for _, c := range infos {
		got[c.tty] = c.session
	}
	return got, nil
}

// windowCount returns how many windows session has.
func (a *actionTree) windowCount(session string) (int, error) {
	out, err := a.client.Run(a.t.Context(), "list-windows", "-t", "="+session, "-F", "#{window_index}")
	if err != nil {
		return 0, fmt.Errorf("list-windows %s: %w", session, err)
	}
	return len(strings.Fields(out)), nil
}

// check returns nil when the invoking client shows session invokingSession, the second client
// still shows s4, and exactly the panes of the sessions in marked have had @orrery_seen replaced.
// Every layout session holds one pane, so a client shows the pane of its session.
func (a *actionTree) check(invokingSession string, marked ...string) error {
	clients, err := a.clients()
	if err != nil {
		return err
	}
	if got := clients[a.invoking]; got != invokingSession {
		return fmt.Errorf("invoking client shows %s, want %s", got, invokingSession)
	}
	if got := clients[a.other]; got != "s4" {
		return fmt.Errorf("second client shows %s, want s4", got)
	}
	for session, pane := range a.panes {
		seen, _, err := a.client.PaneOption(a.t.Context(), pane, protocol.OptionSeen)
		if err != nil {
			return fmt.Errorf("seen of %s: %w", pane, err)
		}
		isMarked := slices.Contains(marked, session)
		if isMarked != (seen != seenBefore) {
			return fmt.Errorf("session %s @orrery_seen = %q, marked = %v", session, seen, isMarked)
		}
	}
	return nil
}

// shellPopupErr returns an error unless the popup shell for dir is attached by a client other
// than the invoking one, that popup client is smaller than the invoking client, and the shell
// session holds @orrery_dir as dir. A popup is sized from the client it is drawn on, so a popup
// drawn on the wider second client is larger than one drawn on the invoking client.
func (a *actionTree) shellPopupErr(dir string) error {
	infos, err := a.listClients()
	if err != nil {
		return err
	}
	want := shell.Name(dir)
	var invoking, popup *clientInfo
	for i := range infos {
		switch {
		case infos[i].tty == a.invoking:
			invoking = &infos[i]
		case infos[i].session == want:
			popup = &infos[i]
		}
	}
	if invoking == nil {
		return fmt.Errorf("invoking client %s not listed in %v", a.invoking, infos)
	}
	if popup == nil {
		return fmt.Errorf("no client attached to %s in %v", want, infos)
	}
	gotDir, err := a.client.Run(a.t.Context(), "show-options", "-q", "-v", "-t", "="+want+":", protocol.OptionDir)
	if err != nil {
		return fmt.Errorf("%s of %s: %w", protocol.OptionDir, want, err)
	}
	if got := strings.TrimSuffix(gotDir, "\n"); got != dir {
		return fmt.Errorf("%s of %s = %q, want %q", protocol.OptionDir, want, got, dir)
	}
	if popup.width >= invoking.width || popup.height >= invoking.height {
		return fmt.Errorf(
			"popup client %s is %dx%d, not smaller than invoking client %dx%d: popup drawn on another client",
			popup.tty,
			popup.width,
			popup.height,
			invoking.width,
			invoking.height,
		)
	}
	return nil
}

// treeRun is one Run of the tree, driven through its Input. ended closes once Run has returned, with what it returned in
// outcome, and Run's return signals src, so a wait sees it.
type treeRun struct {
	t       *testing.T
	src     *waitSource
	out     *syncBuffer
	input   *io.PipeWriter
	ended   chan struct{}
	outcome runOutcome
}

// returned reports whether Run has returned.
func (r *treeRun) returned() bool {
	select {
	case <-r.ended:
		return true
	default:
		return false
	}
}

// failIfReturned fails the test when Run has returned, naming what the test was waiting for: a wait on the tree's
// output can then never end.
func (r *treeRun) failIfReturned(what string) {
	r.t.Helper()
	if r.returned() {
		r.t.Fatalf("tree returned (action %q, err %v) while waiting for %s",
			r.outcome.result.Action, r.outcome.err, what)
	}
}

// lastErrorLine returns the last error status line the tree rendered, or the empty string when it rendered none.
func (r *treeRun) lastErrorLine() string {
	out := r.out.String()
	i := strings.LastIndex(out, "error: ")
	if i < 0 {
		return ""
	}
	line, _, _ := strings.Cut(out[i:], "\n")
	return strings.TrimRight(line, "\r")
}

// start runs the tree for the client on tty and returns once every pane label is rendered.
func (a *actionTree) start(tty string) *treeRun {
	a.t.Helper()
	// The tree picks its output path from this process's TERM, so every run pins the value the script clients get.
	a.t.Setenv("TERM", "xterm-256color")
	pr, pw := io.Pipe()
	run := &treeRun{
		t:     a.t,
		src:   a.src,
		out:   &syncBuffer{wrote: a.src.changed},
		input: pw,
		ended: make(chan struct{}),
	}
	a.t.Cleanup(func() { _ = pw.Close() })
	go func() {
		res, err := Run(a.t.Context(), Options{
			Client:      a.client,
			ClientTTY:   tty,
			ArchivePath: a.archive,
			ReportSeen:  a.reports.reporter(),
			Panes:       a.client.ListPanes,
			Input:       pr,
			Output:      run.out,
		})
		run.outcome = runOutcome{result: res, err: err}
		close(run.ended)
		signal(a.src.changed)
	}()
	waitFor(a.t, a.src, "pane labels rendered", func() error {
		run.failIfReturned("its pane labels")
		for _, label := range a.labels {
			if !strings.Contains(run.out.String(), label) {
				return fmt.Errorf("label %s not rendered", label)
			}
		}
		return nil
	})
	return run
}

// keyBytes returns the terminal bytes for a key name: a special key or one literal character. esc is CSI 27 u, not a
// lone ESC: the reader holds a lone ESC for its escape timeout and merges it with the next key, while CSI 27 u decodes
// as esc at once.
func keyBytes(name string) string {
	switch name {
	case "down":
		return "\x1b[B"
	case "up":
		return "\x1b[A"
	case "esc":
		return "\x1b[27u"
	case "enter":
		return "\r"
	}
	return name
}

// send writes each key to the tree's input in order.
func (r *treeRun) send(keys ...string) {
	r.t.Helper()
	for _, key := range keys {
		if _, err := r.input.Write([]byte(keyBytes(key))); err != nil {
			r.t.Fatalf("send %q: %v", key, err)
		}
	}
}

// sendRendered sends key and waits until the tree has written output after it. A key the tree reads redraws the
// frame, but so does the reload tick, so the new output does not show the key was read on its own, and a key sent
// next is not read together with it. Only a key that changes the frame can be sent this way.
func (r *treeRun) sendRendered(key string) {
	r.t.Helper()
	mark := r.out.Len()
	r.send(key)
	waitFor(r.t, r.src, "tree renders after "+strconv.Quote(key), func() error {
		r.failIfReturned("output after " + strconv.Quote(key))
		if r.out.Len() <= mark {
			return errors.New("no output since the key")
		}
		return nil
	})
}

// waitForOutput waits until the tree has rendered text.
func (r *treeRun) waitForOutput(text string) {
	r.t.Helper()
	waitFor(r.t, r.src, "tree renders "+strconv.Quote(text), func() error {
		r.failIfReturned(strconv.Quote(text))
		if !strings.Contains(r.out.String(), text) {
			return fmt.Errorf("%q not rendered", text)
		}
		return nil
	})
}

// assertOpen fails if Run has returned.
func (r *treeRun) assertOpen() {
	r.t.Helper()
	if r.returned() {
		r.t.Fatalf("tree closed (action %q, err %v), want it open", r.outcome.result.Action, r.outcome.err)
	}
}

// closed waits for Run to return and returns its result. While the tree stays open, the wait's reason names the last
// error line it rendered, so an action that failed and left the tree open names its error.
func (r *treeRun) closed() Result {
	r.t.Helper()
	waitFor(r.t, r.src, "tree closed", func() error {
		if r.returned() {
			return nil
		}
		if line := r.lastErrorLine(); line != "" {
			return fmt.Errorf("tree still open; it last rendered %q", line)
		}
		return errors.New("tree still open")
	})
	if r.outcome.err != nil {
		r.t.Fatalf("Run: %v", r.outcome.err)
	}
	return r.outcome.result
}

// waitSource is what a test's waits read. changed is a buffered-1 channel that gets a non-blocking send for each
// change: a batch of events in dir, which the server hooks and the fake processes append to, and each write of the
// tree's output and each seen report. dir is the test's changes directory.
type waitSource struct {
	dir     string
	changed chan struct{}
}

// signal sends a change on changed without blocking. A change already pending covers this one.
func signal(changed chan struct{}) {
	select {
	case changed <- struct{}{}:
	default:
	}
}

// newWaitSource returns a wait source for t: a changes directory watched with inotify, and a goroutine that signals
// each batch of events. The watch is closed at t's cleanup, so a source made before a server is cleaned up after it.
func newWaitSource(t *testing.T) *waitSource {
	t.Helper()
	dir := t.TempDir()
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Fatalf("inotify: %v", err)
	}
	// The descriptor is non-blocking, so the runtime poller serves each read and Close ends a read that is waiting.
	watch := os.NewFile(uintptr(fd), "wait watch")
	const mask = unix.IN_CREATE | unix.IN_MODIFY | unix.IN_CLOSE_WRITE | unix.IN_MOVED_TO
	if _, err := unix.InotifyAddWatch(fd, dir, mask); err != nil {
		t.Fatalf("watch %s: %v", dir, errors.Join(err, watch.Close()))
	}
	src := &waitSource{dir: dir, changed: make(chan struct{}, 1)}
	stopped := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := watch.Read(buf); err != nil {
				stopped <- err
				return
			}
			signal(src.changed)
		}
	}()
	t.Cleanup(func() {
		closeErr := watch.Close()
		if err := <-stopped; !errors.Is(err, os.ErrClosed) {
			t.Errorf("read watch of %s: %v", dir, err)
		}
		if closeErr != nil {
			t.Errorf("close watch of %s: %v", dir, closeErr)
		}
	})
	return src
}

// waitFor checks cond, then blocks until a change on src and checks again after each one; what names the condition. A
// change made after a check leaves a signal pending, so the next wait returns at once. It has no deadline of its own:
// the test binary's timeout ends a wait that never ends. Each time the reason cond gives changes, it is written to
// stderr with the test and what: go test shows a package's output only when the package fails, so a passing run shows
// nothing, and a wait ended by the timeout's panic leaves its last line naming the condition that never came true.
func waitFor(t *testing.T, src *waitSource, what string, cond func() error) {
	t.Helper()
	last := ""
	for {
		err := cond()
		if err == nil {
			return
		}
		if reason := err.Error(); reason != last {
			last = reason
			fmt.Fprintf(os.Stderr, "%s: waiting for %s: %s\n", t.Name(), what, reason)
		}
		<-src.changed
	}
}

func TestEnterSwitchesOnlyInvokingClientAndMarksSeen(t *testing.T) {
	cases := []struct {
		name    string
		keys    []string
		session string
	}{
		{"j", []string{"j", "enter"}, "s2"},
		{"k", []string{"j", "j", "k", "enter"}, "s2"},
		{"down", []string{"down", "enter"}, "s2"},
		{"up", []string{"down", "down", "up", "enter"}, "s2"},
		{"n", []string{"n", "enter"}, "s2"},
		{"filter", []string{"/", "b", "e", "t", "a", "enter", "enter"}, "s3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newActionTree(t, newWaitSource(t), actionLayout())
			run := a.start(a.invoking)
			run.send(tc.keys...)
			if got := run.closed(); got.Action != ActionClose {
				t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
			}
			waitFor(t, a.src, "enter switches and marks seen", func() error { return a.check(tc.session, tc.session) })
			waitFor(t, a.src, "enter reports the switched pane once", func() error {
				return a.reportedOnce(a.reports, a.panes[tc.session])
			})
		})
	}
}

func TestXMarksCursorPaneSeenAndStaysOpen(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start(a.invoking)
	run.send("j", "x")
	waitFor(t, a.src, "x marks the cursor pane seen", func() error { return a.check("s1", "s2") })
	waitFor(t, a.src, "x reports the cursor pane once", func() error {
		return a.reportedOnce(a.reports, a.panes["s2"])
	})
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestXWithNilReporterStillMarksSeen(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	a.reports = nil
	run := a.start(a.invoking)
	run.send("j", "x")
	waitFor(t, a.src, "x marks the cursor pane seen without a reporter", func() error { return a.check("s1", "s2") })
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestClaudeAddsWindowInCursorSessionAndDirectory(t *testing.T) {
	// The source is made before the fake claude goes on PATH and the server starts, since the tmux
	// server takes its PATH from the test process when it starts.
	src := newWaitSource(t)
	bin := t.TempDir()
	// The marker is in the wait directory, so the wait sees the fake claude write it.
	marker := filepath.Join(src.dir, "ran")
	script := "#!/bin/sh\npwd > '" + marker + "'\nexec sleep infinity\n"
	exectest.WriteFile(t, filepath.Join(bin, "claude"), []byte(script), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	a := newActionTree(t, src, actionLayout())
	run := a.start(a.invoking)
	run.send("j", "c")
	waitFor(t, a.src, "claude window in s2 in the group directory", func() error {
		count, err := a.windowCount("s2")
		if err != nil {
			return err
		}
		if count != 2 {
			return fmt.Errorf("s2 has %d windows, want 2", count)
		}
		ran, err := os.ReadFile(marker)
		if err != nil {
			return fmt.Errorf("read marker: %w", err)
		}
		if got := strings.TrimSpace(string(ran)); got != a.dir("alpha") {
			return fmt.Errorf("claude ran in %q, want %q", got, a.dir("alpha"))
		}
		return nil
	})
	for _, session := range []string{"s1", "s3", "s4"} {
		count, err := a.windowCount(session)
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("%s has %d windows, want 1", session, count)
		}
	}
	waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestClaudeWindowStartsInDirectoryWithFormatsAndSemicolon(t *testing.T) {
	// Each name is the directory of the cursor pane in s2. The new window's -c must carry the
	// literal name: tmux format-expands -c, and a trailing ";" ends a tmux command.
	for _, name := range []string{"x#{session_name}y", "x##y", "trail;"} {
		t.Run(name, func(t *testing.T) {
			src := newWaitSource(t)
			bin := t.TempDir()
			// The fake claude appends to the wait directory's changes file once it runs, which is after the
			// window's directory is set, so the wait reads the directory of a running claude.
			changes := filepath.Join(src.dir, "changes")
			script := "#!/bin/sh\nprintf . >> '" + changes + "'\nexec sleep infinity\n"
			exectest.WriteFile(t, filepath.Join(bin, "claude"), []byte(script), 0o755)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

			layout := actionLayout()
			layout[1].dir = name
			a := newActionTree(t, src, layout)
			run := a.start(a.invoking)
			run.send("j", "c")
			want := a.dir(name)
			waitFor(t, a.src, "claude window in s2 starts in the literal directory", func() error {
				count, err := a.windowCount("s2")
				if err != nil {
					return err
				}
				if count != 2 {
					return fmt.Errorf("s2 has %d windows, want 2", count)
				}
				got, err := a.client.Run(a.t.Context(), "display-message", "-p", "-t", "=s2:1", "#{pane_current_path}")
				if err != nil {
					return fmt.Errorf("pane path of window 1: %w", err)
				}
				if got = strings.TrimSpace(got); got != want {
					return fmt.Errorf("window 1 path = %q, want %q", got, want)
				}
				return nil
			})
			waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
			run.assertOpen()
			run.send("q")
			run.closed()
		})
	}
}

func TestShellOpensPopupShellForGroupAndAttachesIt(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start(a.invoking)
	run.send("j", "s")
	if got := run.closed(); got.Action != ActionClose {
		t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
	}
	waitFor(t, a.src, "popup shell attached on invoking client", func() error {
		return a.shellPopupErr(a.dir("alpha"))
	})
	waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
}

func TestShellPopupAttachesWithQuotedDirectory(t *testing.T) {
	quoted := `it's a "dir"`
	a := newActionTree(t, newWaitSource(t), []actionPane{
		{session: "s1", dir: quoted, state: protocol.StateWaiting, label: "quoted-dir", changed: "100"},
		{session: "s4", dir: "beta", state: protocol.StateWorking, label: "beta-notes", changed: "100"},
	})
	run := a.start(a.invoking)
	run.send("s")
	if got := run.closed(); got.Action != ActionClose {
		t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
	}
	waitFor(t, a.src, "popup shell attached for quoted directory", func() error {
		return a.shellPopupErr(a.dir(quoted))
	})
}

func TestShellOpensSessionForDirectoryWithBraceFormat(t *testing.T) {
	name := "x#{session_name}y"
	a := newActionTree(t, newWaitSource(t), []actionPane{
		{session: "s1", dir: name, state: protocol.StateWaiting, label: "brace-dir", changed: "100"},
		{session: "s4", dir: "beta", state: protocol.StateWorking, label: "beta-notes", changed: "100"},
	})
	run := a.start(a.invoking)
	run.send("s")
	if got := run.closed(); got.Action != ActionClose {
		t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
	}
	waitFor(t, a.src, "popup shell attached for directory with brace format", func() error {
		return a.shellPopupErr(a.dir(name))
	})
	waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
}

func TestShellDoesNotExpandFormatsInGroupDirectory(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	// The name is a tmux format job, "#(...)", written with its '#' doubled. A directory name
	// holds no slash, so the marker path is spelled with @ and tr rebuilds it inside the job.
	// The job runs only if a format expansion turns "##" into a single "#".
	name := `pwn##(touch "$(echo ` + strings.ReplaceAll(marker, "/", "@") + ` | tr @ /)")`
	a := newActionTree(t, newWaitSource(t), []actionPane{
		{session: "s1", dir: name, state: protocol.StateWaiting, label: "injected-dir", changed: "100"},
		{session: "s4", dir: "beta", state: protocol.StateWorking, label: "beta-notes", changed: "100"},
	})
	run := a.start(a.invoking)
	run.send("s")
	if got := run.closed(); got.Action != ActionClose {
		t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
	}
	// The popup's directory is the name as written: an expansion would turn its "##" into "#", and only an expansion
	// runs the job. So the exact directory is the proof, and the marker is checked as it stands.
	waitFor(t, a.src, "popup shell attached for directory with formats", func() error {
		return a.shellPopupErr(a.dir(name))
	})
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command in group directory ran: stat %s = %v, want not exist", marker, err)
	}
	waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
}

func TestNHandsOffIntentWithGroupDirectory(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start(a.invoking)
	run.send("j", "N")
	got := run.closed()
	if got.Action != ActionIntent {
		t.Fatalf("Run action = %q, want %q", got.Action, ActionIntent)
	}
	if got.Dir != a.dir("alpha") {
		t.Fatalf("Run dir = %q, want %q", got.Dir, a.dir("alpha"))
	}
	waitFor(t, a.src, "invoking client unchanged", func() error { return a.check("s1") })
}

func TestEscAndQCloseWithoutMovingClientsOrMarkingSeen(t *testing.T) {
	for _, key := range []string{"esc", "q"} {
		t.Run(key, func(t *testing.T) {
			a := newActionTree(t, newWaitSource(t), actionLayout())
			run := a.start(a.invoking)
			run.send("j", key)
			if got := run.closed(); got.Action != ActionClose {
				t.Fatalf("Run action = %q, want %q", got.Action, ActionClose)
			}
			waitFor(t, a.src, "clients and seen unchanged", func() error { return a.check("s1") })
			if reports := a.reports.got(); len(reports) != 0 {
				t.Fatalf("seen reports = %v, want none", reports)
			}
		})
	}
}

func TestFailedActionShowsErrorAndStaysOpen(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start("/dev/does-not-exist")
	run.send("enter")
	waitFor(t, a.src, "error on status line", func() error {
		if !strings.Contains(run.out.String(), "error: ") {
			return errors.New("no error line rendered")
		}
		return nil
	})
	run.assertOpen()
	run.send("q")
	run.closed()
}

// assertNothingClosed fails unless every layout session of a is still open, the clients are
// where they started, and no archive was written.
func assertNothingClosed(t *testing.T, a *actionTree) {
	t.Helper()
	for _, session := range []string{"s1", "s2", "s3", "s4"} {
		open, err := a.hasSession(session)
		if err != nil {
			t.Fatal(err)
		}
		if !open {
			t.Fatalf("session %s was closed, want it open", session)
		}
	}
	if err := a.checkClients("s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive %s: stat = %v, want not exist", a.archive, err)
	}
}

func TestXConfirmClosesPaneArchivesItAndStaysOpen(t *testing.T) {
	const transcript = "/home/user/.claude/projects/alpha/s.jsonl"
	layout := actionLayout()
	layout[1].claude = "claude-alpha-tests"
	layout[1].transcript = transcript
	a := newActionTree(t, newWaitSource(t), layout)
	run := a.start(a.invoking)
	run.send("j", "X")
	run.waitForOutput("Close alpha-tests? y/N")
	run.send("y")
	waitFor(t, a.src, "s2 closed", func() error {
		open, err := a.hasSession("s2")
		if err != nil {
			return err
		}
		if open {
			return errors.New("s2 still open")
		}
		return nil
	})

	records, err := archive.ForDir(a.archive, a.dir("alpha"))
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("archive has %d records for alpha, want 1", len(records))
	}
	got := records[0]
	if got.Dir != a.dir("alpha") || got.Session != "s2" || got.ClaudeSession != "claude-alpha-tests" ||
		got.Transcript != transcript || got.Label != "alpha-tests" {
		t.Fatalf("archived record = %+v", got)
	}
	waitFor(t, a.src, "clients unchanged", func() error { return a.checkClients("s1") })
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestXCancelKeysCloseNothing(t *testing.T) {
	for _, key := range []string{"n", "esc"} {
		t.Run(key, func(t *testing.T) {
			layout := actionLayout()
			layout[1].claude = "claude-alpha-tests"
			layout[1].transcript = "/home/user/.claude/projects/alpha/s.jsonl"
			a := newActionTree(t, newWaitSource(t), layout)
			run := a.start(a.invoking)
			run.send("j", "X")
			run.waitForOutput("Close alpha-tests? y/N")
			run.sendRendered(key)
			run.send("q")
			run.closed()
			assertNothingClosed(t, a)
		})
	}
}

func TestXWorkingPaneAsksAgainAndClosesOnSecondY(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start(a.invoking)
	run.send("j", "j", "X")
	run.waitForOutput("Close beta-build? y/N")
	run.send("y")
	run.waitForOutput("beta-build is working")
	open, err := a.hasSession("s3")
	if err != nil {
		t.Fatal(err)
	}
	if !open {
		t.Fatal("working pane s3 closed after one y, want it open until a second y")
	}
	run.assertOpen()

	run.send("y")
	waitFor(t, a.src, "s3 closed after second y", func() error {
		open, err := a.hasSession("s3")
		if err != nil {
			return err
		}
		if open {
			return errors.New("s3 still open")
		}
		return nil
	})
	waitFor(t, a.src, "clients unchanged", func() error { return a.checkClients("s1") })
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestXWorkingPaneSecondPromptNCancels(t *testing.T) {
	a := newActionTree(t, newWaitSource(t), actionLayout())
	run := a.start(a.invoking)
	run.send("j", "j", "X")
	run.waitForOutput("Close beta-build? y/N")
	run.send("y")
	run.waitForOutput("beta-build is working")
	run.sendRendered("n")
	run.send("q")
	run.closed()
	assertNothingClosed(t, a)
}

func TestXAttachedClientMovesToNamedSessionBeforeClose(t *testing.T) {
	// The close moves the invoking client to the most recently active other session. s2 is
	// created after both clients attach, so that attaching s4 cannot make s4 more recent than s2.
	// The second client stays on s4.
	a := newLayoutTree(t, newWaitSource(t), []actionPane{
		{session: "s1", dir: "alpha", state: protocol.StateWaiting, label: "alpha-review", changed: "100"},
		{session: "s4", dir: "beta", state: protocol.StateWorking, label: "beta-notes", changed: "100"},
	})
	a.invoking = a.attach("s1", 80, 24)
	a.other = a.attach("s4", 200, 60)
	a.addPane(actionPane{session: "s2", dir: "beta", state: protocol.StateDone, label: "beta-tests", changed: "200"})
	run := a.start(a.invoking)
	run.send("X")
	run.waitForOutput("Close alpha-review? The client moves to s2. y/N")
	run.send("y")
	waitFor(t, a.src, "invoking client moved to s2 and s1 closed", func() error {
		open, err := a.hasSession("s1")
		if err != nil {
			return err
		}
		if open {
			return errors.New("s1 still open")
		}
		return a.checkClients("s2")
	})
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestXPromptSaysClientDetachesWhenNoSessionRemains(t *testing.T) {
	a := newLayoutTree(t, newWaitSource(t), []actionPane{
		{session: "s1", dir: "alpha", state: protocol.StateWaiting, label: "alpha-review", changed: "100"},
	})
	a.invoking = a.attach("s1", 80, 24)
	run := a.start(a.invoking)
	run.send("X")
	run.waitForOutput("Close alpha-review? The client detaches. y/N")
	run.sendRendered("n")
	run.send("q")
	run.closed()
}

func TestClosePromptStaysOnScreenWhenFrameIsClipped(t *testing.T) {
	m := loadedModel(t, staticSource)
	m.height = 1
	m.closing = &closePrompt{plan: closer.Plan{Panes: []protocol.Pane{{Label: "alpha-review"}}}}
	if frame := m.frame(); !strings.Contains(frame, "Close alpha-review? y/N") {
		t.Fatalf("frame = %q, want the close prompt", frame)
	}
}

func TestClosePlanErrorShowsStatusAndNoPrompt(t *testing.T) {
	m := loadedModel(t, staticSource)
	m.invoke = func(func(context.Context, *tmuxctl.Client) error) error {
		return errors.New("plan failed")
	}
	m = pressAll(t, m, "X")
	frame := m.frame()
	if !strings.Contains(frame, "error: plan failed") {
		t.Fatalf("frame = %q, want the planning error", frame)
	}
	if strings.Contains(frame, "y/N") {
		t.Fatalf("frame = %q, want no close prompt after a planning error", frame)
	}
}

// projectTranscript is the transcript of the Claude pane that the project tests close.
const projectTranscript = "/home/user/.claude/projects/alpha/s.jsonl"

// projectTree builds the project that D closes. Session s1 holds three panes in alpha, with
// @orrery_dir set to alpha, and alpha's shell session exists. Session s2 holds a pane in alpha
// without @orrery_dir, so that pane stays open. The invoking client is attached to s1. The
// second pane, alpha-tests, is in state tests.
func projectTree(t *testing.T, src *waitSource, tests protocol.State) *actionTree {
	t.Helper()
	a := newLayoutTree(t, src, []actionPane{
		{session: "s1", dir: "alpha", state: protocol.StateWaiting, label: "alpha-review", changed: "100",
			claude: "claude-alpha-review", transcript: projectTranscript},
		{session: "s2", dir: "alpha", state: protocol.StateDone, label: "alpha-foreign", changed: "200"},
	})
	a.splitPane(actionPane{session: "s1", dir: "alpha", state: tests, label: "alpha-tests", changed: "100"})
	a.splitPane(actionPane{session: "s1", dir: "alpha", state: protocol.StateDone, label: "alpha-notes",
		changed: "100"})
	a.setSessionDir("s1", a.dir("alpha"))
	a.addShellSession(a.dir("alpha"))
	a.waitCwd(a.dir("alpha"), "s1", "s2")
	a.invoking = a.attach("s1", 80, 24)
	return a
}

// setSessionDir sets @orrery_dir on session to dir.
func (a *actionTree) setSessionDir(session, dir string) {
	a.t.Helper()
	if _, err := a.client.Run(a.t.Context(), "set-option", "-t", "="+session+":", protocol.OptionDir, dir); err != nil {
		a.t.Fatalf("set %s on %s: %v", protocol.OptionDir, session, err)
	}
}

// addShellSession creates the detached shell session of dir as shell.Open does, with @orrery_dir
// set to dir.
func (a *actionTree) addShellSession(dir string) {
	a.t.Helper()
	if _, err := a.client.Run(a.t.Context(), "new-session", "-d", "-s", shell.Name(dir),
		"-c", shell.TmuxDirArg(dir), "exec sleep infinity"); err != nil {
		a.t.Fatalf("new-session for %s: %v", dir, err)
	}
	a.setSessionDir(shell.Name(dir), dir)
}

// waitCwd waits until every pane of the named sessions runs in dir, so that a plan of dir finds
// those panes.
func (a *actionTree) waitCwd(dir string, sessions ...string) {
	a.t.Helper()
	waitFor(a.t, a.src, "panes of "+strings.Join(sessions, ", ")+" in "+dir, func() error {
		panes, err := a.client.ListPanes(a.t.Context())
		if err != nil {
			return err
		}
		for _, p := range panes {
			if slices.Contains(sessions, p.Session) && p.Cwd != dir {
				return fmt.Errorf("pane %s of %s has cwd %q", p.ID, p.Session, p.Cwd)
			}
		}
		return nil
	})
}

// assertProjectOpen fails unless s1, s2, and shellSession are open, the invoking client shows s1,
// and no archive was written.
func assertProjectOpen(t *testing.T, a *actionTree, shellSession string) {
	t.Helper()
	for _, session := range []string{"s1", "s2", shellSession} {
		open, err := a.hasSession(session)
		if err != nil {
			t.Fatal(err)
		}
		if !open {
			t.Fatalf("session %s was closed, want it open", session)
		}
	}
	clients, err := a.clients()
	if err != nil {
		t.Fatal(err)
	}
	if got := clients[a.invoking]; got != "s1" {
		t.Fatalf("invoking client shows %s, want s1", got)
	}
	if _, err := os.Stat(a.archive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive %s: stat = %v, want not exist", a.archive, err)
	}
}

func TestDClosesProjectAfterPromptAndKeepsForeignPane(t *testing.T) {
	a := projectTree(t, newWaitSource(t), protocol.StateDone)
	shellSession := shell.Name(a.dir("alpha"))
	run := a.start(a.invoking)
	run.send("D")
	run.waitForOutput("Close these panes? y/N")
	out := run.out.String()
	// A line is cut at the tree's width, so the directory is checked as far as that width shows it.
	shown := fit("  "+a.dir("alpha"), fallbackWidth)
	for _, want := range []string{
		"Close the project at:",
		shown,
		"  close s1 (alpha-review)",
		"  close s1 (alpha-tests)",
		"  close s1 (alpha-notes)",
		"  close " + shellSession,
		"  stays open: s2 (alpha-foreign)",
		"The client moves to s2.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, out)
		}
	}
	assertProjectOpen(t, a, shellSession)

	run.send("y")
	waitFor(t, a.src, "project sessions closed and client moved to s2", func() error {
		for _, session := range []string{"s1", shellSession} {
			open, err := a.hasSession(session)
			if err != nil {
				return err
			}
			if open {
				return fmt.Errorf("%s still open", session)
			}
		}
		clients, err := a.clients()
		if err != nil {
			return err
		}
		if got := clients[a.invoking]; got != "s2" {
			return fmt.Errorf("invoking client shows %s, want s2", got)
		}
		return nil
	})
	open, err := a.hasSession("s2")
	if err != nil {
		t.Fatal(err)
	}
	if !open {
		t.Fatal("foreign session s2 closed, want it open")
	}

	records, err := archive.ForDir(a.archive, a.dir("alpha"))
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("archive has %d records for alpha, want 1", len(records))
	}
	got := records[0]
	if got.Session != "s1" || got.Label != "alpha-review" || got.ClaudeSession != "claude-alpha-review" ||
		got.Transcript != projectTranscript {
		t.Fatalf("archived record = %+v", got)
	}
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestDCancelKeysCloseNothing(t *testing.T) {
	for _, key := range []string{"n", "esc"} {
		t.Run(key, func(t *testing.T) {
			a := projectTree(t, newWaitSource(t), protocol.StateDone)
			run := a.start(a.invoking)
			run.send("D")
			run.waitForOutput("Close these panes? y/N")
			run.sendRendered(key)
			run.send("q")
			run.closed()
			assertProjectOpen(t, a, shell.Name(a.dir("alpha")))
		})
	}
}

func TestDWorkingPaneAsksAgainAndClosesOnSecondY(t *testing.T) {
	a := projectTree(t, newWaitSource(t), protocol.StateWorking)
	shellSession := shell.Name(a.dir("alpha"))
	run := a.start(a.invoking)
	run.send("D")
	run.waitForOutput("Close these panes? y/N")
	run.send("y")
	run.waitForOutput("Working: s1 (alpha-tests).")
	run.waitForOutput("Close the project anyway? y/N")
	assertProjectOpen(t, a, shellSession)

	run.send("y")
	waitFor(t, a.src, "project sessions closed after second y", func() error {
		for _, session := range []string{"s1", shellSession} {
			open, err := a.hasSession(session)
			if err != nil {
				return err
			}
			if open {
				return fmt.Errorf("%s still open", session)
			}
		}
		return nil
	})
	run.assertOpen()
	run.send("q")
	run.closed()
}

func TestDDoesNothingOnQuietRowOrWithoutRow(t *testing.T) {
	quiet := pressAll(t, loadedModel(t, quietSource), "j", "j")
	if _, cmd := quiet.Update(keyMsg("D")); cmd != nil {
		t.Fatal("D on the Quiet row returned a command, want none")
	}
	empty := loadedModel(t, func() ([]protocol.Pane, error) { return nil, nil })
	if _, cmd := empty.Update(keyMsg("D")); cmd != nil {
		t.Fatal("D with no row returned a command, want none")
	}
}

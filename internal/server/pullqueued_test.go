package server_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect"

	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/tmuxctl"
	"github.com/joshsymonds/vada/internal/waittest"
)

const (
	// pqUp is the byte sequence tmux sends for the Up key to a pane that has not enabled application cursor keys.
	pqUp = "\x1b[A"
	// pqDel is the Backspace byte the pane receives for each rune the pull takes out of the input box.
	pqDel = "\x7f"
	// pqDim is the dim placeholder Claude Code shows in an empty input box while messages are queued.
	pqDim = "\x1b[2mPress up to edit queued messages\x1b[0m"
	// pqMarker is the key pqAssertQuiet sends after a call, so its arrival shows every key before it has arrived.
	pqMarker = "M"
)

// pqRecord is one line of a transcript that the queue rules read: a queue record or a user line.
type pqRecord struct {
	Type      string `json:"type"`
	Operation string `json:"operation"`
	Content   string `json:"content"`
	Reason    string `json:"reason,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// pqLine returns the transcript line of one queue record with operation and content, and reason when it is set.
func pqLine(t *testing.T, operation, content, reason string) string {
	t.Helper()
	raw, err := json.Marshal(pqRecord{
		Type:      "queue-operation",
		Operation: operation,
		Content:   content,
		Reason:    reason,
		Timestamp: "2026-11-11T09:00:00Z",
	})
	if err != nil {
		t.Fatalf("marshal queue record: %v", err)
	}
	return string(raw)
}

// pqAppend appends lines, each newline-terminated, to transcript.
func pqAppend(t *testing.T, transcript string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
}

// pqPane starts an input pane whose box shows box, marks it working, and points its transcript option at transcript.
// It returns the pane ID and the file the pane records its input in.
func pqPane(t *testing.T, tmux *tmuxctl.Client, session, box, transcript string) (string, string) {
	t.Helper()
	rule := strings.Repeat("─", typingWidth)
	pane, file := startInputPane(t, tmux, session, rule+"\n❯ "+box+"\n"+rule)
	for name, value := range liveOptions(transcript) {
		if err := tmux.SetPaneOption(t.Context(), pane, name, value); err != nil {
			t.Fatalf("SetPaneOption(%s, %s): %v", pane, name, err)
		}
	}
	return pane, file
}

// pqAwait polls file until ok reports true for its content, and returns that content. It has no deadline of its own:
// tmux and the pane run at the machine's pace, and the test binary's timeout ends a wait that never ends. It fails at
// once if ended, the end of what sends the awaited keys or of the pane that records them, closes first.
func pqAwait(t *testing.T, ended <-chan struct{}, file string, ok func(string) bool) string {
	t.Helper()
	var data []byte
	waittest.Until(t, ended, "the awaited input in "+file, func() bool {
		var err error
		data, err = os.ReadFile(file)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("read input: %v", err)
		}
		return ok(string(data))
	})
	return string(data)
}

func pqAssertQuiet(t *testing.T, tmux *tmuxctl.Client, pane, file string) {
	t.Helper()
	pqAssertInput(t, tmux, pane, file, "")
}

// The pane reads its input in order. Once the marker arrives, so has
// every key sent before it, including any unwanted Enter or Backspace.
func pqAssertInput(t *testing.T, tmux *tmuxctl.Client, pane, file, want string) {
	t.Helper()
	if _, err := tmux.Run(t.Context(), "send-keys", "-t", pane, "-l", "--", pqMarker); err != nil {
		t.Fatalf("send the marker key: %v", err)
	}
	marked := func(got string) bool { return strings.HasSuffix(got, pqMarker) }
	if data := pqAwait(t, paneExited(t, tmux, pane), file, marked); data != want+pqMarker {
		t.Fatalf("pane received %q before the marker, want %q", strings.TrimSuffix(data, pqMarker), want)
	}
}

// pqCall runs Panes.PullQueued for pane in a goroutine, and returns the channel its result arrives on.
func pqCall(t *testing.T, client vadav1connect.PanesClient, pane, expected string) <-chan pqResult {
	t.Helper()
	ch := make(chan pqResult, 1)
	go func() {
		resp, err := client.PullQueued(
			t.Context(),
			connect.NewRequest(&vadav1.PullQueuedRequest{Pane: pane, ExpectedSession: expected}),
		)
		if err != nil {
			ch <- pqResult{err: err}
			return
		}
		ch <- pqResult{text: resp.Msg.GetText()}
	}()
	return ch
}

// pqResult is what a Panes.PullQueued call answered.
type pqResult struct {
	text string
	err  error
}

// pqWait returns the result of the call on ch. It has no deadline of its own.
func pqWait(t *testing.T, ch <-chan pqResult) pqResult {
	t.Helper()
	r := <-ch
	return r
}

func TestPanesPullQueuedTakesQueuedMessages(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t,
		pqLine(t, "enqueue", "alpha line", ""),
		pqLine(t, "enqueue", "beta line", ""),
	)
	pane, file := pqPane(t, tmux, "s1", pqDim, transcript)
	client := hostPanesClient(t, tmux, "synthetic-host")

	if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, "current"); err != nil {
		t.Fatal(err)
	}
	pullEnded, ch := waittest.Closed(pqCall(t, client, pane, "current"))
	// The pull answers only after the test appends its popAll, so a pull that ends first has failed.
	pqAwait(
		t,
		waittest.Any(pullEnded, paneExited(t, tmux, pane)),
		file,
		func(s string) bool { return strings.Contains(s, pqUp) },
	)
	pqAppend(t, transcript, pqLine(t, "popAll", "alpha line", ""), pqLine(t, "popAll", "beta line", ""))
	got := pqWait(t, ch)
	if got.err != nil {
		t.Fatalf("Panes.PullQueued: %v", got.err)
	}
	const want = "alpha line\nbeta line"
	if got.text != want {
		t.Fatalf("Panes.PullQueued text = %q, want %q", got.text, want)
	}
	awaitInput(t, paneExited(t, tmux, pane), file, pqUp+strings.Repeat(pqDel, len(want)))
}

func TestPanesPullQueuedHoldsTextLock(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t, pqLine(t, "enqueue", "alpha", ""))
	pane, file := pqPane(t, tmux, "s1", pqDim, transcript)
	client := hostPanesClient(t, tmux, "synthetic-host")

	pullEnded, pulled := waittest.Closed(pqCall(t, client, pane, ""))
	// The pull answers only after the test appends its popAll, so a pull that ends first has failed.
	pqAwait(
		t,
		waittest.Any(pullEnded, paneExited(t, tmux, pane)),
		file,
		func(s string) bool { return strings.Contains(s, pqUp) },
	)

	// The send starts while the pull holds the pane's text lock, so it must wait until the pull has cleared the box.
	sent := make(chan error, 1)
	go func() {
		_, err := client.SendText(t.Context(),
			connect.NewRequest(&vadav1.SendTextRequest{Pane: pane, Text: "zq"}))
		sent <- err
	}()
	pqAppend(t, transcript, pqLine(t, "popAll", "alpha", ""))

	if got := pqWait(t, pulled); got.err != nil {
		t.Fatalf("Panes.PullQueued: %v", got.err)
	}
	err := <-sent
	if err != nil {
		t.Fatalf("Panes.SendText: %v", err)
	}
	got := pqAwait(t, paneExited(t, tmux, pane), file, func(s string) bool {
		return strings.Contains(s, "zq") && strings.Count(s, pqDel) == len("alpha")
	})
	if strings.Index(got, "zq") < strings.LastIndex(got, pqDel) {
		t.Fatalf("pane received %q: the send's text arrived before the pull's Backspaces", got)
	}
}

func TestPanesPullQueuedFailedClearAnswersAborted(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t, pqLine(t, "enqueue", "alpha line", ""))
	// A second session keeps the tmux server up after the pane under test is killed.
	startSession(t, tmux, "keep", longCommand)
	pane, file := pqPane(t, tmux, "s1", pqDim, transcript)
	client := hostPanesClient(t, tmux, "synthetic-host")

	pullEnded, ch := waittest.Closed(pqCall(t, client, pane, ""))
	// The pull answers only after the test appends its popAll, so a pull that ends first has failed.
	pqAwait(
		t,
		waittest.Any(pullEnded, paneExited(t, tmux, pane)),
		file,
		func(s string) bool { return strings.Contains(s, pqUp) },
	)
	pqAppend(t, transcript, pqLine(t, "popAll", "alpha line", ""))
	// The queue has given up the message and the pane is gone, so the Backspaces that empty the box fail after the
	// text was taken. The call must answer aborted, because the box holds that text, and never internal.
	if _, err := tmux.Run(t.Context(), "kill-pane", "-t", pane); err != nil {
		t.Fatalf("kill-pane %s: %v", pane, err)
	}
	got := pqWait(t, ch)
	var connectErr *connect.Error
	if !errors.As(got.err, &connectErr) {
		t.Fatalf("Panes.PullQueued error = %v, want a *connect.Error", got.err)
	}
	if connectErr.Code() != connect.CodeAborted {
		t.Fatalf("Panes.PullQueued code = %v, want %v", connectErr.Code(), connect.CodeAborted)
	}
	if connectErr.Message() != "input not empty" {
		t.Fatalf("Panes.PullQueued message = %q, want %q", connectErr.Message(), "input not empty")
	}
}

func TestPanesPullQueuedRefusesWithoutTouchingPane(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	noneQueued := writeNewestTranscript(t)
	canceledOnly := writeNewestTranscript(t,
		pqLine(t, "enqueue", "dropped", ""),
		pqLine(t, "remove", "dropped", "cleared_on_cancel"),
	)
	queued := writeNewestTranscript(t, pqLine(t, "enqueue", "waiting", ""))
	nothingPane, nothingFile := pqPane(t, tmux, "nothing", pqDim, noneQueued)
	canceledPane, canceledFile := pqPane(t, tmux, "canceled", pqDim, canceledOnly)
	busyPane, busyFile := pqPane(t, tmux, "busy", "typed words", queued)
	client := hostPanesClient(t, tmux, "synthetic-host")

	cases := []struct {
		name    string
		pane    string
		file    string
		code    connect.Code
		message string
	}{
		{"nothing queued", nothingPane, nothingFile, connect.CodeFailedPrecondition, "nothing queued"},
		{"only canceled messages", canceledPane, canceledFile, connect.CodeFailedPrecondition, "nothing queued"},
		{"input not empty", busyPane, busyFile, connect.CodeAborted, "input not empty"},
	}
	for _, c := range cases {
		_, err := client.PullQueued(t.Context(), connect.NewRequest(&vadav1.PullQueuedRequest{Pane: c.pane}))
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) {
			t.Fatalf("%s: Panes.PullQueued error = %v, want a *connect.Error", c.name, err)
		}
		if connectErr.Code() != c.code {
			t.Fatalf("%s: Panes.PullQueued code = %v, want %v", c.name, connectErr.Code(), c.code)
		}
		if connectErr.Message() != c.message {
			t.Fatalf("%s: Panes.PullQueued message = %q, want %q", c.name, connectErr.Message(), c.message)
		}
		pqAssertQuiet(t, tmux, c.pane, c.file)
	}
}

func TestPanesPullQueuedErrorParity(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	transcript := writeNewestTranscript(t, pqLine(t, "enqueue", "waiting", ""))
	startSession(t, tmux, "unlive", longCommand)
	unlive := paneID(t, tmux, "unlive")
	if err := tmux.SetPaneOption(t.Context(), unlive, protocol.OptionTranscript, transcript); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", unlive, err)
	}
	startSession(t, tmux, "untranscribed", longCommand)
	untranscribed := paneID(t, tmux, "untranscribed")
	if err := tmux.SetPaneOption(t.Context(), untranscribed, protocol.OptionState,
		string(protocol.StateWorking)); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", untranscribed, err)
	}
	client := hostPanesClient(t, tmux, "synthetic-host")

	cases := []struct {
		name    string
		pane    string
		code    connect.Code
		message string
	}{
		{"malformed pane id", "abc", connect.CodeInvalidArgument, "malformed pane id"},
		{"absent pane", "%999999", connect.CodeNotFound, "pane not found"},
		{"no live session", unlive, connect.CodeNotFound, "no live session"},
		{"no transcript", untranscribed, connect.CodeNotFound, "no transcript"},
	}
	for _, c := range cases {
		_, err := client.PullQueued(t.Context(), connect.NewRequest(&vadav1.PullQueuedRequest{Pane: c.pane}))
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) {
			t.Fatalf("%s: Panes.PullQueued error = %v, want a *connect.Error", c.name, err)
		}
		if connectErr.Code() != c.code {
			t.Fatalf("%s: Panes.PullQueued code = %v, want %v", c.name, connectErr.Code(), c.code)
		}
		if connectErr.Message() != c.message {
			t.Fatalf("%s: Panes.PullQueued message = %q, want %q", c.name, connectErr.Message(), c.message)
		}
	}
}

package server

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/conversation"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	// rowContextAt is the fake clock's time in unix seconds. Every event the tests write and every transcript's
	// modification time is stamped at it, so no test reads the wall clock.
	rowContextAt = 1_700_000_000
	// rowContextWindow is the token window a figure is measured against.
	rowContextWindow = 1_000_000
	rowContextPaneID = "orrery-ctx"
	// rowContextHeadless is the id of the headless session of rowContextStore, in rowContextDir under rowContextClaude.
	rowContextHeadless = "5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a5a"
	rowContextDir      = "/work/ctx"
	rowContextClaude   = "ctx-claude"
)

// rowContextHeadlessPath is the transcript of the headless session of rowContextStore under home: Claude keeps it at
// <home>/.claude/projects/<dir with each non-alphanumeric rune as '-'>/<claude session>.jsonl.
func rowContextHeadlessPath(home string) string {
	return filepath.Join(home, ".claude", "projects", "-work-ctx", rowContextClaude+".jsonl")
}

// rowContextLine returns a main-chain assistant line whose usage counts input tokens.
func rowContextLine(input int) string {
	return fmt.Sprintf(
		`{"type":"assistant","timestamp":"2026-11-29T00:00:00Z",`+
			`"message":{"content":[{"type":"text","text":"synthetic reply"}],"usage":{"input_tokens":%d}}}`,
		input,
	)
}

// rowContextFigure is the figure of a row whose newest assistant line counts tokens.
func rowContextFigure(tokens int64) *orreryv1.ConversationContext {
	return &orreryv1.ConversationContext{Tokens: tokens, Window: rowContextWindow}
}

// countReads returns a read seam that counts its calls in count and reads through read.
func countReads(
	count *atomic.Int64,
	read func(string) (conversation.Context, error),
) func(string) (conversation.Context, error) {
	return func(path string) (conversation.Context, error) {
		count.Add(1)
		return read(path)
	}
}

// rowContextClient serves the Sessions handler over reader, with home, the fake clock and a context cache that reads
// through read. It returns a client for the handler.
func rowContextClient(
	t *testing.T,
	reader *store.Reader,
	home string,
	read func(string) (conversation.Context, error),
) orreryv1connect.SessionsClient {
	t.Helper()
	now := func() time.Time { return time.Unix(rowContextAt, 0) }
	path, handler := orreryv1connect.NewSessionsHandler(sessionsServer{
		reader: reader, home: home, now: now, contexts: newContextCache(read),
	})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return orreryv1connect.NewSessionsClient(srv.Client(), srv.URL)
}

// rowContextStore writes the store at path with a pane row whose transcript is panePath, and a headless session
// rowContextHeadless in rowContextDir whose Claude session is rowContextClaude, all stamped at rowContextAt. It closes
// its writer before it returns.
func rowContextStore(t *testing.T, path, panePath string) {
	t.Helper()
	ctx := t.Context()
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	at := time.Unix(rowContextAt, 0)
	if err = s.SyncServer(ctx, "", "-L ctx", []store.Pane{
		{ID: rowContextPaneID, Pane: "%1", Fields: store.Fields{State: "idle", Transcript: panePath}},
	}, at); err != nil {
		t.Fatalf("SyncServer: %v", err)
	}
	applyHeadless(t, s, at,
		store.EngineAdd{ID: rowContextHeadless, Dir: rowContextDir, State: "idle"},
		store.EngineSet{ID: rowContextHeadless, Changes: store.EngineChanges{
			ClaudeSession: optionalString(rowContextClaude),
		}},
	)
	if err = s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}
}

// writeRowContextTranscript writes the transcript at path as lines, with its modification time stamped at rowContextAt
// so that only the test's own changes move it.
func writeRowContextTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make transcript dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	stampRowContextTranscript(t, path, rowContextAt)
}

// stampRowContextTranscript sets the access and modification times of the transcript at path to at.
func stampRowContextTranscript(t *testing.T, path string, at int64) {
	t.Helper()
	when := time.Unix(at, 0)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("stamp transcript: %v", err)
	}
}

// appendRowContextLine appends line to the transcript at path, so its size grows.
func appendRowContextLine(t *testing.T, path, line string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open transcript to append: %v", err)
	}
	if _, err = file.WriteString(line + "\n"); err != nil {
		t.Fatalf("append transcript line: %v", err)
	}
	if err = file.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}
}

// listRowContexts calls List and ListHeadless and returns the pane row and the headless row of rowContextStore. It
// fails the test when either call fails or either row is missing.
func listRowContexts(
	t *testing.T,
	client orreryv1connect.SessionsClient,
) (*orreryv1.Session, *orreryv1.HeadlessSession) {
	t.Helper()
	list, err := client.List(t.Context(), connect.NewRequest(&orreryv1.ListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	headless, err := client.ListHeadless(t.Context(), connect.NewRequest(&orreryv1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	var pane *orreryv1.Session
	for _, row := range list.Msg.GetSessions() {
		if row.GetId() == rowContextPaneID {
			pane = row
		}
	}
	var session *orreryv1.HeadlessSession
	for _, row := range headless.Msg.GetSessions() {
		if row.GetId() == rowContextHeadless {
			session = row
		}
	}
	if pane == nil || session == nil {
		t.Fatalf("List answered pane %v and ListHeadless answered headless %v, want both rows", pane, session)
	}
	return pane, session
}

func TestRowContextBothListsServeTheFigure(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	panePath := filepath.Join(t.TempDir(), "pane.jsonl")
	writeRowContextTranscript(t, panePath, rowContextLine(1234))
	writeRowContextTranscript(t, rowContextHeadlessPath(home), rowContextLine(2468))
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	client := rowContextClient(t, store.NewReader(path), home, countReads(&reads, readTranscriptContext))
	pane, session := listRowContexts(t, client)

	if !proto.Equal(pane.GetContextFigure(), rowContextFigure(1234)) {
		t.Fatalf("pane context figure: got %v, want %v", pane.GetContextFigure(), rowContextFigure(1234))
	}
	if !proto.Equal(session.GetContextFigure(), rowContextFigure(2468)) {
		t.Fatalf("headless context figure: got %v, want %v", session.GetContextFigure(), rowContextFigure(2468))
	}
}

func TestRowContextUnchangedTranscriptIsNotReadAgain(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	panePath := filepath.Join(t.TempDir(), "pane.jsonl")
	writeRowContextTranscript(t, panePath, rowContextLine(1234))
	writeRowContextTranscript(t, rowContextHeadlessPath(home), rowContextLine(2468))
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	client := rowContextClient(t, store.NewReader(path), home, countReads(&reads, readTranscriptContext))
	listRowContexts(t, client)
	first := reads.Load()
	if first != 2 {
		t.Fatalf("first pair of lists read %d transcripts, want one per transcript (2)", first)
	}

	pane, session := listRowContexts(t, client)
	if got := reads.Load() - first; got != 0 {
		t.Fatalf("second pair of lists read %d more times with the transcripts unchanged, want 0", got)
	}
	if !proto.Equal(pane.GetContextFigure(), rowContextFigure(1234)) {
		t.Fatalf(
			"pane context figure on the second list: got %v, want %v",
			pane.GetContextFigure(),
			rowContextFigure(1234),
		)
	}
	if !proto.Equal(session.GetContextFigure(), rowContextFigure(2468)) {
		t.Fatalf(
			"headless context figure on the second list: got %v, want %v",
			session.GetContextFigure(),
			rowContextFigure(2468),
		)
	}
}

func TestRowContextAppendedTranscriptIsReadOnce(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	panePath := filepath.Join(t.TempDir(), "pane.jsonl")
	writeRowContextTranscript(t, panePath, rowContextLine(1234))
	writeRowContextTranscript(t, rowContextHeadlessPath(home), rowContextLine(2468))
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	client := rowContextClient(t, store.NewReader(path), home, countReads(&reads, readTranscriptContext))
	listRowContexts(t, client)
	before := reads.Load()

	appendRowContextLine(t, panePath, rowContextLine(5000))
	pane, _ := listRowContexts(t, client)
	if got := reads.Load() - before; got != 1 {
		t.Fatalf("list after an append read %d transcripts, want exactly the one changed transcript (1)", got)
	}
	if !proto.Equal(pane.GetContextFigure(), rowContextFigure(5000)) {
		t.Fatalf(
			"pane context figure after the append: got %v, want %v",
			pane.GetContextFigure(),
			rowContextFigure(5000),
		)
	}

	listRowContexts(t, client)
	if got := reads.Load() - before; got != 1 {
		t.Fatalf("list after the read of the append read %d transcripts in all, want 1", got)
	}
}

func TestRowContextRewrittenSameSizeTranscriptIsReadAgain(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	panePath := filepath.Join(t.TempDir(), "pane.jsonl")
	writeRowContextTranscript(t, panePath, rowContextLine(1111))
	writeRowContextTranscript(t, rowContextHeadlessPath(home), rowContextLine(2468))
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	client := rowContextClient(t, store.NewReader(path), home, countReads(&reads, readTranscriptContext))
	listRowContexts(t, client)
	before := reads.Load()

	// The rewrite keeps the size of the line it replaces, so only the modification time shows the change.
	writeRowContextTranscript(t, panePath, rowContextLine(2222))
	stampRowContextTranscript(t, panePath, rowContextAt+1)
	pane, _ := listRowContexts(t, client)
	if got := reads.Load() - before; got != 1 {
		t.Fatalf("list after a same-size rewrite read %d transcripts, want 1", got)
	}
	if !proto.Equal(pane.GetContextFigure(), rowContextFigure(2222)) {
		t.Fatalf(
			"pane context figure after the rewrite: got %v, want %v",
			pane.GetContextFigure(),
			rowContextFigure(2222),
		)
	}
}

func TestRowContextMissingTranscriptCarriesNoFigure(t *testing.T) {
	t.Parallel()
	// The pane's transcript is absent on this host, and the headless session's transcript was never written.
	panePath := filepath.Join(t.TempDir(), "absent", "pane.jsonl")
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	client := rowContextClient(t, store.NewReader(path), t.TempDir(), countReads(&reads, readTranscriptContext))
	pane, session := listRowContexts(t, client)

	if pane.GetContextFigure() != nil {
		t.Fatalf("pane with a missing transcript carries figure %v, want none", pane.GetContextFigure())
	}
	if session.GetContextFigure() != nil {
		t.Fatalf("headless session with no transcript carries figure %v, want none", session.GetContextFigure())
	}
	if got := reads.Load(); got != 0 {
		t.Fatalf("lists read %d transcripts that are absent, want 0", got)
	}
}

func TestRowContextFailedReadIsNotReportedOrRepeated(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	panePath := filepath.Join(t.TempDir(), "pane.jsonl")
	writeRowContextTranscript(t, panePath, rowContextLine(1234))
	writeRowContextTranscript(t, rowContextHeadlessPath(home), rowContextLine(2468))
	path := filepath.Join(t.TempDir(), "orrery.db")
	rowContextStore(t, path, panePath)

	var reads atomic.Int64
	unreadable := func(string) (conversation.Context, error) {
		return conversation.Context{}, errors.New("synthetic unreadable transcript")
	}
	client := rowContextClient(t, store.NewReader(path), home, countReads(&reads, unreadable))
	pane, session := listRowContexts(t, client)
	if pane.GetContextFigure() != nil || session.GetContextFigure() != nil {
		t.Fatalf(
			"unreadable transcripts carry figures %v and %v, want none",
			pane.GetContextFigure(),
			session.GetContextFigure(),
		)
	}
	first := reads.Load()
	if first != 2 {
		t.Fatalf("first pair of lists read %d transcripts, want 2", first)
	}

	listRowContexts(t, client)
	if got := reads.Load() - first; got != 0 {
		t.Fatalf("second pair of lists read %d more times with the transcripts unchanged, want 0", got)
	}
}

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
)

// The directories and sessions the directory tests name. They are invented, under /home/ada.
const (
	dirAPI   = "/home/ada/work/api"
	dirNotes = "/home/ada/work/notes"
	dirAcme  = "/home/ada/work/acme"
	dirWeb   = "/home/ada/work/web"
	// dirScratch is a directory no session carries, which a system prompt names.
	dirScratch = "/home/ada/work/scratch"
	// worktreeStep is the worktree of the step whose workspace is dirAcme.
	worktreeStep = "/home/ada/.local/state/orrery/worktrees/step-7"

	sessionPane     = "claude-pane"
	sessionHeadless = "claude-headless"
	sessionStep     = "claude-step"
	sessionSubagent = "claude-subagent"
	// sessionLate is stored after the snapshot is read, so only a store read finds it.
	sessionLate = "claude-late"
	// sessionNew is unknown on one request and stored before the next.
	sessionNew = "claude-new"
	// sessionUnknown is carried by no stored session.
	sessionUnknown = "claude-unknown"
)

// directoryStore is the RoutesReader the directory tests read. RoutesSnapshot answers with snapshot, whose
// SessionDirectory reads rows, and it counts each store read by Claude session.
type directoryStore struct {
	mu       sync.Mutex
	snapshot store.RoutesSnapshot
	rows     map[string]string
	reads    map[string]int
	readErr  error
}

// newDirectoryStore returns a directoryStore that answers with snapshot, and whose store reads find rows.
func newDirectoryStore(snapshot store.RoutesSnapshot, rows map[string]string) *directoryStore {
	if rows == nil {
		rows = map[string]string{}
	}

	return &directoryStore{snapshot: snapshot, rows: rows, reads: map[string]int{}}
}

// RoutesSnapshot answers with the store's snapshot, whose session reads go to readSession.
func (s *directoryStore) RoutesSnapshot(context.Context) (store.RoutesSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snapshot := s.snapshot
	snapshot.SessionDirectory = s.readSession

	return snapshot, nil
}

// readSession answers a store read of the session claude from rows, and counts the read.
func (s *directoryStore) readSession(_ context.Context, claude string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reads[claude]++
	if s.readErr != nil {
		return "", false, s.readErr
	}
	dir, found := s.rows[claude]

	return dir, found, nil
}

// readCount returns how many store reads the session claude has had.
func (s *directoryStore) readCount(claude string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.reads[claude]
}

// storeRow records that the session claude is stored with the directory dir, for the store reads that follow.
func (s *directoryStore) storeRow(claude, dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.rows[claude] = dir
}

// setDirectories makes the next snapshot read map directories.
func (s *directoryStore) setDirectories(directories map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.snapshot.Directories = directories
}

// setReadErr makes the store reads fail with err.
func (s *directoryStore) setReadErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.readErr = err
}

// directoryRecorder is the Recorder of the directory tests. It keeps no records.
type directoryRecorder struct{}

// Start returns a zero id and no error.
func (directoryRecorder) Start(context.Context, ledger.Start) (int64, error) {
	return 0, nil
}

// Finish records nothing and returns no error.
func (directoryRecorder) Finish(context.Context, int64, ledger.Finish) error {
	return nil
}

// RecordSeatKey records nothing and returns no error.
func (directoryRecorder) RecordSeatKey(context.Context, string, string, int64) error {
	return nil
}

// syntheticClock is the Clock of the directory tests. Its time is fixed, and its waits never end, so no test waits on
// the wall clock.
type syntheticClock struct{}

// Now returns a fixed time.
func (syntheticClock) Now() time.Time {
	return time.Unix(1_800_000_000, 0)
}

// After returns a channel that never receives.
func (syntheticClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// newDirectoryGateway returns a Gateway that reads routes, with its snapshot loaded.
func newDirectoryGateway(t *testing.T, routes *directoryStore) *Gateway {
	t.Helper()

	gw, err := New(Config{
		Routes: routes,
		Ledger: directoryRecorder{},
		Clock:  syntheticClock{},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	return gw
}

// directoryRequest returns a request to the Messages endpoint. It names session in X-Claude-Code-Session-Id, or names
// none when session is empty.
func directoryRequest(t *testing.T, session string) *http.Request {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	if session != "" {
		r.Header.Set(sessionHeader, session)
	}

	return r
}

// directoryBody returns a request body whose system prompt is system. Its metadata.user_id names session, and the body
// has no metadata when session is empty.
func directoryBody(t *testing.T, session, system string) []byte {
	t.Helper()

	body := map[string]any{"model": "example-model", "system": system}
	if session != "" {
		identity, err := json.Marshal(map[string]string{
			"device_id":    "device-ada",
			"account_uuid": "account-ada",
			"session_id":   session,
		})
		if err != nil {
			t.Fatalf("marshal the identity: %v", err)
		}
		body["metadata"] = map[string]string{"user_id": string(identity)}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal the body: %v", err)
	}

	return raw
}

// resolveDirectory returns the directory of the request r with body, as gw's snapshot stands. It fails the test when
// the resolution fails.
func resolveDirectory(t *testing.T, gw *Gateway, r *http.Request, body []byte) string {
	t.Helper()

	dir, err := gw.requestDirectory(r, gw.snapshot.Load(), body)
	if err != nil {
		t.Fatalf("requestDirectory() = %v", err)
	}

	return dir
}

// wantDirectory fails the test unless got is want.
func wantDirectory(t *testing.T, got, want string) {
	t.Helper()

	if got != want {
		t.Errorf("directory = %q; want %q", got, want)
	}
}

func TestGatewayDirectoryResolvePaneSessionByHeader(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		Directories: map[string]string{sessionPane: dirAPI},
	}, nil)
	gw := newDirectoryGateway(t, routes)

	got := resolveDirectory(t, gw, directoryRequest(t, sessionPane), directoryBody(t, "", ""))
	wantDirectory(t, got, dirAPI)
}

func TestGatewayDirectoryResolveHeadlessSessionByMetadata(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		Directories: map[string]string{sessionHeadless: dirNotes},
	}, nil)
	gw := newDirectoryGateway(t, routes)

	got := resolveDirectory(t, gw, directoryRequest(t, ""), directoryBody(t, sessionHeadless, ""))
	wantDirectory(t, got, dirNotes)
}

func TestGatewayDirectoryResolveHeaderBeatsMetadata(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		Directories: map[string]string{sessionPane: dirAPI, sessionHeadless: dirNotes},
	}, nil)
	gw := newDirectoryGateway(t, routes)

	got := resolveDirectory(t, gw, directoryRequest(t, sessionPane), directoryBody(t, sessionHeadless, ""))
	wantDirectory(t, got, dirAPI)
}

func TestGatewayDirectoryResolveStepSessionIsWorkspaceNotWorktree(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		Directories:    map[string]string{sessionStep: dirAcme},
		StepWorkspaces: map[string]string{worktreeStep: dirAcme},
	}, nil)
	gw := newDirectoryGateway(t, routes)

	got := resolveDirectory(t, gw, directoryRequest(t, sessionStep), directoryBody(t, "", ""))
	wantDirectory(t, got, dirAcme)
	if got == worktreeStep {
		t.Errorf("directory is the step's worktree %q; want its workspace", got)
	}
}

func TestGatewayDirectoryResolveSubagentBySession(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		Directories: map[string]string{sessionPane: dirAPI, sessionSubagent: dirWeb},
	}, nil)
	gw := newDirectoryGateway(t, routes)

	got := resolveDirectory(t, gw, directoryRequest(t, sessionSubagent), directoryBody(t, "", ""))
	wantDirectory(t, got, dirWeb)
}

func TestGatewayDirectoryResolveStoreReadOnceThenFromMap(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{}, map[string]string{sessionLate: dirWeb})
	gw := newDirectoryGateway(t, routes)

	for range 3 {
		got := resolveDirectory(t, gw, directoryRequest(t, sessionLate), directoryBody(t, "", ""))
		wantDirectory(t, got, dirWeb)
	}
	if reads := routes.readCount(sessionLate); reads != 1 {
		t.Errorf("store reads of the session = %d; want 1", reads)
	}
}

func TestGatewayDirectoryResolveStoreReadAgainAfterReload(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{}, map[string]string{sessionLate: dirWeb})
	gw := newDirectoryGateway(t, routes)

	wantDirectory(t, resolveDirectory(t, gw, directoryRequest(t, sessionLate), directoryBody(t, "", "")), dirWeb)
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}
	wantDirectory(t, resolveDirectory(t, gw, directoryRequest(t, sessionLate), directoryBody(t, "", "")), dirWeb)

	if reads := routes.readCount(sessionLate); reads != 2 {
		t.Errorf("store reads of the session = %d; want 2, one per snapshot", reads)
	}
}

func TestGatewayDirectoryResolveReloadMapServesSession(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{}, map[string]string{sessionLate: dirWeb})
	gw := newDirectoryGateway(t, routes)
	routes.setDirectories(map[string]string{sessionLate: dirWeb})
	if err := gw.Load(t.Context()); err != nil {
		t.Fatalf("Load() = %v", err)
	}

	wantDirectory(t, resolveDirectory(t, gw, directoryRequest(t, sessionLate), directoryBody(t, "", "")), dirWeb)
	if reads := routes.readCount(sessionLate); reads != 0 {
		t.Errorf("store reads of the session = %d; want 0, the reloaded map holds it", reads)
	}
}

func TestGatewayDirectoryResolveUnknownSessionStoredBeforeNextRequest(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{}, nil)
	gw := newDirectoryGateway(t, routes)
	body := directoryBody(t, "", "Primary working directory: "+dirScratch)

	wantDirectory(t, resolveDirectory(t, gw, directoryRequest(t, sessionNew), body), dirScratch)
	routes.storeRow(sessionNew, dirWeb)
	wantDirectory(t, resolveDirectory(t, gw, directoryRequest(t, sessionNew), body), dirWeb)

	if reads := routes.readCount(sessionNew); reads != 2 {
		t.Errorf("store reads of the session = %d; want 2, an unknown session is read again", reads)
	}
}

func TestGatewayDirectoryResolveSystemPromptDirectory(t *testing.T) {
	t.Parallel()

	gw := newDirectoryGateway(t, newDirectoryStore(store.RoutesSnapshot{}, nil))
	system := "You are Claude Code.\nPrimary working directory: " + dirScratch + "/\nGit repository: no"

	got := resolveDirectory(t, gw, directoryRequest(t, sessionUnknown), directoryBody(t, "", system))
	wantDirectory(t, got, dirScratch)
}

func TestGatewayDirectoryResolveSystemBlocksDirectory(t *testing.T) {
	t.Parallel()

	gw := newDirectoryGateway(t, newDirectoryStore(store.RoutesSnapshot{}, nil))
	body := []byte(`{"system":[{"type":"text","text":"Be brief."},` +
		`{"type":"text","text":"Primary working directory: ` + dirScratch + `"}]}`)

	got := resolveDirectory(t, gw, directoryRequest(t, sessionUnknown), body)
	wantDirectory(t, got, dirScratch)
}

func TestGatewayDirectoryResolveSystemWorktreeIsStepWorkspace(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{
		StepWorkspaces: map[string]string{worktreeStep: dirAcme},
	}, nil)
	gw := newDirectoryGateway(t, routes)
	system := "Primary working directory: " + worktreeStep

	got := resolveDirectory(t, gw, directoryRequest(t, sessionUnknown), directoryBody(t, "", system))
	wantDirectory(t, got, dirAcme)
}

func TestGatewayDirectoryResolveNoDirectory(t *testing.T) {
	t.Parallel()

	gw := newDirectoryGateway(t, newDirectoryStore(store.RoutesSnapshot{}, nil))

	got := resolveDirectory(t, gw, directoryRequest(t, sessionUnknown), directoryBody(t, "", "Be brief."))
	wantDirectory(t, got, "")

	got = resolveDirectory(t, gw, directoryRequest(t, ""), directoryBody(t, "", ""))
	wantDirectory(t, got, "")
}

func TestGatewayDirectoryResolveStoreReadErrorIsReturned(t *testing.T) {
	t.Parallel()

	routes := newDirectoryStore(store.RoutesSnapshot{}, nil)
	gw := newDirectoryGateway(t, routes)
	routes.setReadErr(errors.New("store busy"))

	body := directoryBody(t, "", "Primary working directory: "+dirScratch)
	dir, err := gw.requestDirectory(directoryRequest(t, sessionUnknown), gw.snapshot.Load(), body)
	if err == nil {
		t.Fatalf("requestDirectory() = %q, nil; want the store read error", dir)
	}
	wantDirectory(t, dir, "")
}

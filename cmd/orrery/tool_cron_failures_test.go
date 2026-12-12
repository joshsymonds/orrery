package main

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// toolCronEnv is the environment of a session orrery started, the session the cron jobs of these tests belong to.
func toolCronEnv() func(string) string {
	return envFrom(map[string]string{protocol.EnvSession: cronStoreSession})
}

// TestToolCronListListsTheSessionsJobs stores two jobs of the session and one of session-9, runs
// `orrery tool cron_list`, and checks that it exits 0 and names the session's two ids and not session-9's.
func TestToolCronListListsTheSessionsJobs(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	first := cronMCPToolsJob("cron-00000001", cronStoreSession)
	second := cronMCPToolsJob("cron-00000002", cronStoreSession)
	other := cronMCPToolsJob("cron-00000003", "session-9")
	for _, job := range []store.CronJob{first, second, other} {
		cronMCPToolsStore(t, st, job)
	}

	got := runToolCommand(t, toolCronEnv(), socket, "", "cron_list")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool cron_list = exit %d stderr %q, want exit %d and no stderr", got.code, got.stderr, exitOK)
	}
	for _, job := range []store.CronJob{first, second} {
		if !strings.Contains(got.stdout, job.ID) {
			t.Errorf("stdout %q does not list job %s", got.stdout, job.ID)
		}
	}
	if strings.Contains(got.stdout, other.ID) {
		t.Errorf("stdout %q lists job %s of another session", got.stdout, other.ID)
	}
}

// TestToolCronDeleteCancelsTheSessionsJob stores two jobs of the session, runs `orrery tool cron_delete` on one of
// them, and checks that it exits 0 and says the job was canceled, and that the next cron_list lacks that id and still
// lists the other.
func TestToolCronDeleteCancelsTheSessionsJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	canceled := cronMCPToolsJob("cron-00000001", cronStoreSession)
	kept := cronMCPToolsJob("cron-00000002", cronStoreSession)
	cronMCPToolsStore(t, st, canceled)
	cronMCPToolsStore(t, st, kept)

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+canceled.ID+`"}`, "cron_delete")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stderr %q, want exit %d and no stderr",
			got.code, got.stderr, exitOK)
	}
	if want := "orrery canceled job " + canceled.ID; !strings.Contains(got.stdout, want) {
		t.Fatalf("stdout = %q, want it to say %q", got.stdout, want)
	}

	relisted := runToolCommand(t, toolCronEnv(), socket, "", "cron_list")
	if relisted.code != exitOK {
		t.Fatalf("orrery tool cron_list exit = %d, want %d; stderr %q", relisted.code, exitOK, relisted.stderr)
	}
	if strings.Contains(relisted.stdout, canceled.ID) {
		t.Errorf("cron_list %q still lists canceled job %s", relisted.stdout, canceled.ID)
	}
	if !strings.Contains(relisted.stdout, kept.ID) {
		t.Errorf("cron_list %q does not list job %s", relisted.stdout, kept.ID)
	}
}

// TestToolCronDeleteRefusesAnotherSessionsJob makes `orrery tool cron_delete` delete a job that session-9 stores. It
// checks that the command exits 1 with a refusal on stderr that names the id, and that the job is still stored.
func TestToolCronDeleteRefusesAnotherSessionsJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	other := cronMCPToolsJob("cron-00000001", "session-9")
	cronMCPToolsStore(t, st, other)

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+other.ID+`"}`, "cron_delete")
	if got.code != exitFailure || got.stdout != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stdout %q, want exit %d and no stdout",
			got.code, got.stdout, exitFailure)
	}
	if !strings.HasPrefix(got.stderr, "orrery refused this call") || !strings.Contains(got.stderr, other.ID) {
		t.Fatalf("stderr = %q, want a refusal that names job %s", got.stderr, other.ID)
	}
	if jobs := cronStoreJobs(t, st, "session-9"); len(jobs) != 1 || jobs[0].ID != other.ID {
		t.Fatalf("session-9 has %d jobs after the refused delete, want job %s", len(jobs), other.ID)
	}
}

// TestToolCronDeleteRefusesAnUnknownJob makes `orrery tool cron_delete` delete an id that no session stores. It checks
// that the command exits 1 with a refusal on stderr that names the id.
func TestToolCronDeleteRefusesAnUnknownJob(t *testing.T) {
	t.Parallel()
	st := openCronStore(t)
	socket := serveCronAnswers(t, st)
	const id = "cron-00000000"

	got := runToolCommand(t, toolCronEnv(), socket, `{"id":"`+id+`"}`, "cron_delete")
	if got.code != exitFailure || got.stdout != "" {
		t.Fatalf("orrery tool cron_delete = exit %d stdout %q, want exit %d and no stdout",
			got.code, got.stdout, exitFailure)
	}
	if !strings.HasPrefix(got.stderr, "orrery refused this call") || !strings.Contains(got.stderr, id) {
		t.Fatalf("stderr = %q, want a refusal that names job %s", got.stderr, id)
	}
}

// TestToolFailureSetSendsAConversationWithItsReasonAlone runs `orrery tool failure_set` for a conversation maker that
// gives only its reason, with no design or delegation, and checks that SetFailure receives the item, the state, the
// words and that maker.
func TestToolFailureSetSendsAConversationWithItsReasonAlone(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)

	got := runToolCommand(t, envFrom(nil), daemon,
		`{"item":4,"state":"closed","words":"Closed.","maker":"conversation","reason":"The gate is flaky."}`,
		"failure_set")
	if got.code != exitOK {
		t.Fatalf("orrery tool failure_set = exit %d stderr %q, want exit %d", got.code, got.stderr, exitOK)
	}
	rpcs := fake.take()
	if len(rpcs) != 1 || rpcs[0].path != enginev1connect.FailuresSetFailureProcedure {
		t.Fatalf("orrery tool failure_set made RPCs %q, want one SetFailure", rpcKeys(rpcs))
	}
	var set v1.SetFailureRequest
	if err := proto.Unmarshal(rpcs[0].body, &set); err != nil {
		t.Fatalf("decode SetFailure request: %v", err)
	}
	want := &v1.SetFailureRequest{
		Item: 4, State: "closed", Words: "Closed.",
		Maker: &v1.FailureMaker{Kind: "conversation", Reason: "The gate is flaky."},
	}
	if !proto.Equal(&set, want) {
		t.Fatalf("SetFailure request = %v, want %v", &set, want)
	}
}

// TestToolFailureSetSendsTheSessionHeader runs `orrery tool failure_set` in a session that orrery started and checks
// that SetFailure receives the session as Orrery-Session.
func TestToolFailureSetSendsTheSessionHeader(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "session-9"})

	got := runToolCommand(t, getenv, daemon,
		`{"item":4,"state":"closed","words":"Closed.","maker":"owner_serve"}`, "failure_set")
	if got.code != exitOK {
		t.Fatalf("orrery tool failure_set = exit %d stderr %q, want exit %d", got.code, got.stderr, exitOK)
	}
	rpcs := fake.take()
	if len(rpcs) != 1 {
		t.Fatalf("orrery tool failure_set made RPCs %q, want one", rpcKeys(rpcs))
	}
	if header := rpcs[0].header.Get(protocol.HeaderSession); header != "session-9" {
		t.Fatalf("%s = %q, want %q", protocol.HeaderSession, header, "session-9")
	}
}

// TestToolFailureSetSendsNoCallerHeaderWithoutASession runs `orrery tool failure_set` with no session in its
// environment and checks that SetFailure receives none of the headers that name a caller.
func TestToolFailureSetSendsNoCallerHeaderWithoutASession(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)

	got := runToolCommand(t, envFrom(nil), daemon,
		`{"item":4,"state":"closed","words":"Closed.","maker":"owner_serve"}`, "failure_set")
	if got.code != exitOK {
		t.Fatalf("orrery tool failure_set = exit %d stderr %q, want exit %d", got.code, got.stderr, exitOK)
	}
	rpcs := fake.take()
	if len(rpcs) != 1 {
		t.Fatalf("orrery tool failure_set made RPCs %q, want one", rpcKeys(rpcs))
	}
	assertNoCallerHeader(t, rpcs[0].header)
}

// callerFailures is the Failures service behind the caller tests of orrery mcp. SetFailure records the request headers
// of each call and answers with the item the request names, in the state and with the maker it gives. The other
// methods are not reached by these tests.
type callerFailures struct {
	enginev1connect.UnimplementedFailuresHandler
	mu     sync.Mutex
	header http.Header
}

// SetFailure implements enginev1connect.FailuresHandler.
func (f *callerFailures) SetFailure(
	_ context.Context,
	req *connect.Request[v1.SetFailureRequest],
) (*connect.Response[v1.SetFailureResponse], error) {
	f.mu.Lock()
	f.header = req.Header().Clone()
	f.mu.Unlock()
	item := &v1.FailureItem{Id: req.Msg.GetItem(), State: req.Msg.GetState(), Maker: req.Msg.GetMaker()}
	return connect.NewResponse(&v1.SetFailureResponse{Item: item}), nil
}

// lastHeader returns the request headers of the most recent SetFailure call, or nil when there was none.
func (f *callerFailures) lastHeader() http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.header
}

// assertNoCallerHeader checks that header carries none of the headers that name the caller's session.
func assertNoCallerHeader(t *testing.T, header http.Header) {
	t.Helper()
	for _, name := range []string{protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane} {
		if got := header.Get(name); got != "" {
			t.Errorf("%s = %q, want no caller header", name, got)
		}
	}
}

// serveFailures serves fake as Failures on the session socket beside a daemon socket in a temporary directory. It
// returns the daemon socket path that `--socket` names. The server is closed at cleanup.
func serveFailures(t *testing.T, fake enginev1connect.FailuresHandler) string {
	t.Helper()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	ln, err := net.Listen("unix", protocol.SessionSocketPath(daemon))
	if err != nil {
		t.Fatalf("listen on the session socket: %v", err)
	}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewFailuresHandler(fake)
	mux.Handle(path, handler)
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close failures server: %v", err)
		}
	})
	return daemon
}

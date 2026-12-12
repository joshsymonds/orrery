package stepmcp

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// retryEvidence is the Evidence service of the evidence retry tests. It counts the calls each method receives and
// answers the first unavailable calls of each method with Unavailable, then answers every later call.
type retryEvidence struct {
	enginev1connect.UnimplementedEvidenceHandler

	mu          sync.Mutex
	unavailable int
	calls       map[string]int
}

// reach records a call of method and returns the Unavailable error that its turn gets, if any.
func (s *retryEvidence) reach(method string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[method]++
	if s.calls[method] <= s.unavailable {
		return connect.NewError(connect.CodeUnavailable, errors.New("evidence unavailable"))
	}
	return nil
}

// count returns how many calls of method the service received.
func (s *retryEvidence) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

func (s *retryEvidence) RunEvidence(
	_ context.Context,
	_ *connect.Request[v1.RunEvidenceRequest],
) (*connect.Response[v1.RunEvidenceResponse], error) {
	if err := s.reach("RunEvidence"); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.RunEvidenceResponse{Run: &v1.EvidenceRun{Id: "run-1", State: "capturing"}}), nil
}

func (s *retryEvidence) ListEvidence(
	_ context.Context,
	_ *connect.Request[v1.ListEvidenceRequest],
) (*connect.Response[v1.ListEvidenceResponse], error) {
	if err := s.reach("ListEvidence"); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ListEvidenceResponse{}), nil
}

func (s *retryEvidence) GetEvidenceArtifact(
	_ context.Context,
	_ *connect.Request[v1.GetEvidenceArtifactRequest],
) (*connect.Response[v1.GetEvidenceArtifactResponse], error) {
	if err := s.reach("GetEvidenceArtifact"); err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.GetEvidenceArtifactResponse{Data: []byte("log\n")}), nil
}

// evidenceHandler returns the handler that serves service as Evidence.
func evidenceHandler(service enginev1connect.EvidenceHandler) http.Handler {
	_, handler := enginev1connect.NewEvidenceHandler(service)
	return handler
}

// evidenceRetryPeer returns an MCP peer whose evidence tools call the Evidence service on the socket at path, and time
// their retries on clock. It completes the handshake.
func evidenceRetryPeer(t *testing.T, path string, clock *testClock) *peer {
	t.Helper()
	evidence := enginev1connect.NewEvidenceClient(cli.SessionHTTPClient(path), cli.SessionBaseURL)
	server, err := newServer(nil, nil, nil, evidence, nil, nil, nil, clock)
	if err != nil {
		t.Fatalf("newServer: %v", err)
	}
	p, _ := servePipes(t, server)
	initialize(p)
	return p
}

// TestEvidenceRunRetriesAfterAnAttemptThatNeverConnected checks that evidence_run, whose first attempt finds no socket
// listening, is sent again once the socket appears, and that the run is started once.
func TestEvidenceRunRetriesAfterAnAttemptThatNeverConnected(t *testing.T) {
	t.Parallel()
	path := refusedSocket(t)
	service := &retryEvidence{}
	clock := newTestClock()
	clock.onWait = func(waits int) {
		if waits == 1 {
			serveSteps(t, path, evidenceHandler(service))
		}
	}
	p := evidenceRetryPeer(t, path, clock)

	outcome := p.tool("evidence_run", `{"epic":"epic-1","item":"R1","revision":"abc","phase":"red"}`)
	if outcome.isError {
		t.Fatalf("evidence_run returned an error after the socket appeared: %s", outcome.text)
	}
	if got := service.count("RunEvidence"); got != 1 {
		t.Errorf("RunEvidence calls answered = %d, want 1: only the retry reached the service", got)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

// TestEvidenceRunIsNotRepeatedWhenAnsweredUnavailable checks that evidence_run, answered Unavailable, is not sent
// again: orreryd may have started the run before it answered, so the call fails with its error and no wait.
func TestEvidenceRunIsNotRepeatedWhenAnsweredUnavailable(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "sessions.sock")
	service := &retryEvidence{unavailable: 1}
	serveSteps(t, path, evidenceHandler(service))
	clock := newTestClock()
	p := evidenceRetryPeer(t, path, clock)

	outcome := p.tool("evidence_run", `{"epic":"epic-1","item":"R1","revision":"abc","phase":"red"}`)
	if !outcome.isError {
		t.Fatalf("evidence_run = %q, want the Unavailable answer as a tool error", outcome.text)
	}
	if got := service.count("RunEvidence"); got != 1 {
		t.Errorf("RunEvidence calls answered = %d, want 1: an answered run is never sent again", got)
	}
	if got := clock.waitCount(); got != 0 {
		t.Errorf("retry waits = %d, want none", got)
	}
}

// TestEvidenceRunGivesUpAtTheWindowWhenNothingListens checks that evidence_run, when no socket ever appears, is tried
// until rpcretry.Window has passed on the clock, then is a tool error.
func TestEvidenceRunGivesUpAtTheWindowWhenNothingListens(t *testing.T) {
	t.Parallel()
	path := refusedSocket(t)
	clock := newTestClock()
	start := clock.Now()
	p := evidenceRetryPeer(t, path, clock)

	outcome := p.tool("evidence_run", `{"epic":"epic-1","item":"R1","revision":"abc","phase":"red"}`)
	if !outcome.isError {
		t.Fatalf("evidence_run = %q, want a tool error once the window has passed", outcome.text)
	}
	if elapsed := clock.Now().Sub(start); elapsed != rpcretry.Window {
		t.Errorf("evidence_run gave up after %v on the clock, want exactly Window %v", elapsed, rpcretry.Window)
	}
}

// TestEvidenceReadsRetryAfterAnUnavailableAnswer checks that evidence_list and evidence_get, answered Unavailable once,
// are sent again and answer with the second call's result.
func TestEvidenceReadsRetryAfterAnUnavailableAnswer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		tool, arguments, method string
	}{
		{tool: "evidence_list", arguments: `{"epic":"epic-1"}`, method: "ListEvidence"},
		{tool: "evidence_get", arguments: `{"run":"run-1"}`, method: "GetEvidenceArtifact"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "sessions.sock")
			service := &retryEvidence{unavailable: 1}
			serveSteps(t, path, evidenceHandler(service))
			clock := newTestClock()
			p := evidenceRetryPeer(t, path, clock)

			outcome := p.tool(tc.tool, tc.arguments)
			if outcome.isError {
				t.Fatalf("%s returned an error after a retry: %s", tc.tool, outcome.text)
			}
			if got := service.count(tc.method); got != 2 {
				t.Errorf("%s calls answered = %d, want 2: the Unavailable one and its retry", tc.tool, got)
			}
			if got := clock.waitCount(); got != 1 {
				t.Errorf("%s retry waits = %d, want 1", tc.tool, got)
			}
		})
	}
}

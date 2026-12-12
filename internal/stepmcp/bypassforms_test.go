package stepmcp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

const bypassCommit = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"

// capturesAndLeaves is the Evidence service of the evidence_captures and evidence_leave tests. Its ListCaptures and
// LeaveEvidence answer with the configured replies and record each request; its other RPCs are fakeEvidence's.
type capturesAndLeaves struct {
	*fakeEvidence
	mu         sync.Mutex
	lists      []*v1.ListCapturesRequest
	leaves     []*v1.LeaveEvidenceRequest
	listReply  *v1.ListCapturesResponse
	leaveReply *v1.LeaveEvidenceResponse
}

func (f *capturesAndLeaves) ListCaptures(
	_ context.Context,
	req *connect.Request[v1.ListCapturesRequest],
) (*connect.Response[v1.ListCapturesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, req.Msg)
	return connect.NewResponse(f.listReply), nil
}

func (f *capturesAndLeaves) LeaveEvidence(
	_ context.Context,
	req *connect.Request[v1.LeaveEvidenceRequest],
) (*connect.Response[v1.LeaveEvidenceResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leaves = append(f.leaves, req.Msg)
	return connect.NewResponse(f.leaveReply), nil
}

// received returns the list and leave requests the fake received.
func (f *capturesAndLeaves) received() ([]*v1.ListCapturesRequest, []*v1.LeaveEvidenceRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists, f.leaves
}

// notLimitedSteps is the Steps service of the step_resume tests. Each ResumeStep is refused as a step no usage limit
// holds, and each one is counted.
type notLimitedSteps struct {
	enginev1connect.UnimplementedStepsHandler

	mu    sync.Mutex
	calls int
}

func (s *notLimitedSteps) ResumeStep(
	context.Context,
	*connect.Request[v1.ResumeStepRequest],
) (*connect.Response[v1.ResumeStepResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("step is not limited"))
}

// count returns how many ResumeStep calls reached the service.
func (s *notLimitedSteps) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// TestBypassFormsGoneEvidenceCapturesListsTheCommitsCaptures checks that evidence_captures calls ListCaptures with its
// commit and answers with each line orreryd returns, one per line.
func TestBypassFormsGoneEvidenceCapturesListsTheCommitsCaptures(t *testing.T) {
	t.Parallel()
	fake := &capturesAndLeaves{
		fakeEvidence: &fakeEvidence{},
		listReply: &v1.ListCapturesResponse{Captures: []string{
			"capture-41 run-3 exit 0",
			"capture-42 run-4 exit 1",
		}},
	}
	p := newPeerWithEvidence(t, nil, nil, fake)

	outcome := p.tool("evidence_captures", `{"commit":"`+bypassCommit+`"}`)
	if outcome.isError {
		t.Fatalf("evidence_captures returned an error: %s", outcome.text)
	}
	lists, _ := fake.received()
	want := &v1.ListCapturesRequest{Commit: bypassCommit}
	if len(lists) != 1 || !proto.Equal(lists[0], want) {
		t.Fatalf("ListCaptures requests = %v, want one for the commit %s", lists, bypassCommit)
	}
	if got := outcome.text; got != "capture-41 run-3 exit 0\ncapture-42 run-4 exit 1" {
		t.Errorf("evidence_captures text = %q, want the two lines orreryd returned, one per line", got)
	}
}

// TestBypassFormsGoneEvidenceLeaveLeavesTheRunsAndPrintsThem checks that evidence_leave calls LeaveEvidence with its
// briefs and reason and answers with each run it left on one line: id, item, phase and state.
func TestBypassFormsGoneEvidenceLeaveLeavesTheRunsAndPrintsThem(t *testing.T) {
	t.Parallel()
	fake := &capturesAndLeaves{
		fakeEvidence: &fakeEvidence{},
		leaveReply: &v1.LeaveEvidenceResponse{Runs: []*v1.EvidenceRun{
			{Id: "run-1", Item: "item-a", Phase: "red", State: "open"},
			{Id: "run-2", Item: "item-b", Phase: "green", State: "open"},
		}},
	}
	p := newPeerWithEvidence(t, nil, nil, fake)

	outcome := p.tool("evidence_leave",
		`{"briefs":["run-1","run-2"],"reason":"the capture ran at the wrong commit"}`)
	if outcome.isError {
		t.Fatalf("evidence_leave returned an error: %s", outcome.text)
	}
	_, leaves := fake.received()
	want := &v1.LeaveEvidenceRequest{Briefs: []string{"run-1", "run-2"}, Reason: "the capture ran at the wrong commit"}
	if len(leaves) != 1 || !proto.Equal(leaves[0], want) {
		t.Fatalf("LeaveEvidence requests = %v, want one with the briefs and reason %v", leaves, want)
	}
	if got := outcome.text; got != "run-1 item-a red open\nrun-2 item-b green open" {
		t.Errorf("evidence_leave text = %q, want the two runs left, one line each", got)
	}
}

// TestBypassFormsGoneStepResumeCountsACutCallThatHearsNotLimitedAsResumed checks that a resume whose first attempt is
// cut after it connected, and whose retry hears that the step is not limited, reports the step resumed, on a fake
// clock whose waits cost no time.
func TestBypassFormsGoneStepResumeCountsACutCallThatHearsNotLimitedAsResumed(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	service := &notLimitedSteps{}
	handler := &dropper{
		t:         t,
		procedure: enginev1connect.StepsResumeStepProcedure,
		drops:     1,
		next:      stepsHandler(service),
	}
	p := startRetryPeer(t, handler, clock)

	outcome := p.tool("step_resume", `{"id":"s1"}`)
	if outcome.isError {
		t.Fatalf("step_resume reported an error for a cut call that heard not limited: %s", outcome.text)
	}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, map[string]any{"id": "s1", "resumed": true}) {
		t.Fatalf("step_resume result = %v, want id s1 resumed", got)
	}
	if got := handler.count(); got != 2 {
		t.Errorf("ResumeStep requests = %d, want 2: the cut one and the retry", got)
	}
	if got := service.count(); got != 1 {
		t.Errorf("ResumeStep calls answered = %d, want 1: only the retry reached the service", got)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

// TestBypassFormsGoneStepResumeRefusesAnAttemptThatNeverConnected checks that a resume whose first attempt never
// connected, and whose retry hears that the step is not limited, is refused as it is today, with the text of the
// refusal, and not reported as resumed.
func TestBypassFormsGoneStepResumeRefusesAnAttemptThatNeverConnected(t *testing.T) {
	t.Parallel()
	path := refusedSocket(t)
	service := &notLimitedSteps{}
	clock := newTestClock()
	clock.onWait = func(waits int) {
		if waits == 1 {
			serveSteps(t, path, stepsHandler(service))
		}
	}
	p := newRetryPeer(t, retryClient(path), clock)

	outcome := p.tool("step_resume", `{"id":"s1"}`)
	if !outcome.isError {
		t.Fatalf("step_resume = %q, want the refusal that the step is not limited", outcome.text)
	}
	if !strings.Contains(outcome.text, "step is not limited") {
		t.Errorf("step_resume error = %q, want it to carry the refusal that the step is not limited", outcome.text)
	}
	if got := service.count(); got != 1 {
		t.Errorf("ResumeStep calls answered = %d, want 1", got)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// attachingEvidence is the Evidence service of the attach test. Its AttachEvidence answers with runs, and its other
// calls are unimplemented.
type attachingEvidence struct {
	enginev1connect.UnimplementedEvidenceHandler

	runs []*v1.EvidenceRun
}

// AttachEvidence answers with the runs the service was built with.
func (e attachingEvidence) AttachEvidence(
	context.Context,
	*connect.Request[v1.AttachEvidenceRequest],
) (*connect.Response[v1.AttachEvidenceResponse], error) {
	return connect.NewResponse(&v1.AttachEvidenceResponse{Runs: e.runs}), nil
}

// serveEvidenceDaemon serves service as Evidence on the session socket beside a daemon socket in a temporary
// directory. It returns the daemon socket path that `--socket` names, and the server is closed at cleanup.
func serveEvidenceDaemon(t *testing.T, service enginev1connect.EvidenceHandler) string {
	t.Helper()
	dir := t.TempDir()
	ln, err := enginehost.Listen(filepath.Join(dir, "sessions.sock"))
	if err != nil {
		t.Fatalf("enginehost.Listen: %v", err)
	}
	_, handler := enginev1connect.NewEvidenceHandler(service)
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close evidence server: %v", err)
		}
	})
	return filepath.Join(dir, "orreryd.sock")
}

// TestBypassFormsGoneEvidenceExitTwoAndNameTheTools runs `orrery evidence` bare, with each former verb and invented
// arguments, and with --help. Each exits 2 with a usage error that says `orrery tool --help` lists the tools, and
// dials nothing.
func TestBypassFormsGoneEvidenceExitTwoAndNameTheTools(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
	}{
		{name: "bare", args: nil},
		{name: "run", args: []string{"run", "invented-epic", "R9", "invented-revision", "red"}},
		{name: "list", args: []string{"list", "invented-epic"}},
		{name: "get", args: []string{"get", "invented-run", "invented/artifact.log"}},
		{name: "capture", args: []string{"capture", "--commit", "invented-commit", "--brief", "invented-run",
			"--", "invented-command"}},
		{name: "attach", args: []string{"attach", "invented-capture", "invented-run"}},
		{name: "captures", args: []string{"captures", "--commit", "invented-commit"}},
		{name: "leave", args: []string{"leave", "invented-run", "--reason", "invented reason"}},
		{name: "help flag", args: []string{"--help"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &toolFake{}
			daemon := startToolDaemon(t, fake)
			var stdout, stderr bytes.Buffer
			code := run(append([]string{"--socket", daemon, "evidence"}, tc.args...), toolStdin(t, ""),
				&stdout, &stderr, envFrom(nil))
			if code != exitUsage {
				t.Errorf("exit = %d, want %d; stderr %q", code, exitUsage, stderr.String())
			}
			if !strings.Contains(stderr.String(), "`orrery tool --help` lists the tools") {
				t.Errorf("stderr %q, want a usage error that says orrery tool --help lists the tools", stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout %q, want nothing", stdout.String())
			}
			if rpcs := fake.take(); len(rpcs) != 0 {
				t.Errorf("made RPCs %q, want none", rpcKeys(rpcs))
			}
		})
	}
}

// TestBypassFormsGoneEvidenceToolHelpListsEvidenceCapturesAndLeave checks that `orrery tool --help`, which lists the
// tools the table serves, lists evidence_captures and evidence_leave, the tools the forms `captures` and `leave` became.
func TestBypassFormsGoneEvidenceToolHelpListsEvidenceCapturesAndLeave(t *testing.T) {
	t.Parallel()
	daemon := startToolDaemon(t, &toolFake{})
	got := runToolCommand(t, envFrom(nil), daemon, "", "--help")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool --help = exit %d stderr %q, want exit %d and no stderr", got.code, got.stderr, exitOK)
	}
	for _, name := range []string{"evidence_captures", "evidence_leave"} {
		if !strings.Contains(got.stdout, "\n"+name+"\t") && !strings.HasPrefix(got.stdout, name+"\t") {
			t.Errorf("orrery tool --help does not list %s:\n%s", name, got.stdout)
		}
	}
}

// TestEvidenceAttachToolPrintsAGatheringRunAsStored runs `orrery tool evidence_attach` with JSON on stdin, where
// AttachEvidence answers a run that is still gathering. The tool prints the run as the engine stores it, in state
// gathering, which is what the form's `joined` word stood for.
func TestEvidenceAttachToolPrintsAGatheringRunAsStored(t *testing.T) {
	t.Parallel()
	daemon := serveEvidenceDaemon(t, attachingEvidence{runs: []*v1.EvidenceRun{
		{Id: "invented-run", Item: "R9", Phase: "red", State: "gathering"},
	}})
	got := runToolCommand(t, envFrom(nil), daemon,
		`{"capture":"invented-capture","briefs":["invented-run"]}`, "evidence_attach")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool evidence_attach = exit %d stdout %q stderr %q, want exit %d and no stderr",
			got.code, got.stdout, got.stderr, exitOK)
	}
	var attached struct {
		Runs []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"runs"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &attached); err != nil {
		t.Fatalf("decode evidence_attach text %q: %v", got.stdout, err)
	}
	if len(attached.Runs) != 1 || attached.Runs[0].ID != "invented-run" || attached.Runs[0].State != "gathering" {
		t.Fatalf("evidence_attach printed runs %+v, want the one run in state gathering", attached.Runs)
	}
}

// refusingEvidence is the Evidence service of the refusal tests. Its ListCaptures and LeaveEvidence record each request
// and refuse it, and its other calls are unimplemented.
type refusingEvidence struct {
	enginev1connect.UnimplementedEvidenceHandler

	mu     sync.Mutex
	lists  []*v1.ListCapturesRequest
	leaves []*v1.LeaveEvidenceRequest
}

// ListCaptures records the listing and refuses it as an unresolved commit.
func (e *refusingEvidence) ListCaptures(
	_ context.Context,
	req *connect.Request[v1.ListCapturesRequest],
) (*connect.Response[v1.ListCapturesResponse], error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lists = append(e.lists, req.Msg)
	return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("commit: does not resolve"))
}

// LeaveEvidence records the leave and refuses it as a blank reason.
func (e *refusingEvidence) LeaveEvidence(
	_ context.Context,
	req *connect.Request[v1.LeaveEvidenceRequest],
) (*connect.Response[v1.LeaveEvidenceResponse], error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.leaves = append(e.leaves, req.Msg)
	return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("reason: must not be empty"))
}

// received returns how many listings and leaves the service received.
func (e *refusingEvidence) received() (int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.lists), len(e.leaves)
}

// TestEvidenceCapturesToolRefusalsExitOne runs `orrery tool evidence_captures` with a commit orreryd refuses and with no
// commit. The refusal reaches the service and exits 1 with its message on stderr; a missing commit exits 1 with its
// field named and reaches nothing.
func TestEvidenceCapturesToolRefusalsExitOne(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		stdin   string
		refusal string
		sent    int
	}{
		{
			name:    "unresolved commit",
			stdin:   `{"commit":"invented-commit"}`,
			refusal: "commit: does not resolve",
			sent:    1,
		},
		{name: "no commit", stdin: `{}`, refusal: "commit is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			service := &refusingEvidence{}
			daemon := serveEvidenceDaemon(t, service)
			got := runToolCommand(t, envFrom(nil), daemon, tc.stdin, "evidence_captures")
			if got.code != exitFailure || got.stdout != "" || !strings.Contains(got.stderr, tc.refusal) {
				t.Fatalf("orrery tool evidence_captures = exit %d stdout %q stderr %q, want exit %d, no stdout and "+
					"stderr naming %q", got.code, got.stdout, got.stderr, exitFailure, tc.refusal)
			}
			if lists, _ := service.received(); lists != tc.sent {
				t.Errorf("ListCaptures calls = %d, want %d", lists, tc.sent)
			}
		})
	}
}

// TestEvidenceLeaveToolRefusalsExitOne runs `orrery tool evidence_leave` with a blank reason, which orreryd refuses,
// and with no brief. The refusal reaches the service with the blank reason and exits 1 with orreryd's message on
// stderr; a missing brief exits 1 with its field named and reaches nothing.
func TestEvidenceLeaveToolRefusalsExitOne(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		stdin   string
		refusal string
		sent    int
	}{
		{
			name:    "blank reason",
			stdin:   `{"briefs":["invented-run"],"reason":""}`,
			refusal: "reason: must not be empty",
			sent:    1,
		},
		{name: "no brief", stdin: `{"reason":"invented reason"}`, refusal: "briefs is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			service := &refusingEvidence{}
			daemon := serveEvidenceDaemon(t, service)
			got := runToolCommand(t, envFrom(nil), daemon, tc.stdin, "evidence_leave")
			if got.code != exitFailure || got.stdout != "" || !strings.Contains(got.stderr, tc.refusal) {
				t.Fatalf("orrery tool evidence_leave = exit %d stdout %q stderr %q, want exit %d, no stdout and "+
					"stderr naming %q", got.code, got.stdout, got.stderr, exitFailure, tc.refusal)
			}
			if _, leaves := service.received(); leaves != tc.sent {
				t.Errorf("LeaveEvidence calls = %d, want %d", leaves, tc.sent)
			}
		})
	}
}

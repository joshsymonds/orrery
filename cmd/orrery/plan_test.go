package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type recordingDelivery struct {
	get      *v1.DeliveryGetRequest
	decision *v1.DeliveryDecideRequest
	record   *v1.DeliveryRecord
	err      error
}

func (f *recordingDelivery) Get(_ context.Context, req *connect.Request[v1.DeliveryGetRequest]) (
	*connect.Response[v1.DeliveryGetResponse], error,
) {
	f.get = req.Msg
	return connect.NewResponse(&v1.DeliveryGetResponse{Record: f.record}), f.err
}

func (f *recordingDelivery) Decide(_ context.Context, req *connect.Request[v1.DeliveryDecideRequest]) (
	*connect.Response[v1.DeliveryDecideResponse], error,
) {
	f.decision = req.Msg
	return connect.NewResponse(&v1.DeliveryDecideResponse{Record: f.record}), f.err
}

func TestPlanReadByParentAndChange(t *testing.T) {
	t.Parallel()
	record := &v1.DeliveryRecord{
		Design:       "design-a",
		Contract:     "agreement",
		OwnerVersion: 1,
		Version:      2,
		AcceptedPlan: 3,
		Snapshot:     "proof-sha",
		PendingSeq:   8, PendingPlan: &v1.DeliveryPlan{Revision: 5}, PendingBody: `{"proposal":"new"}`,
		Body: `{"effective":"current"}`, OwnerBody: `{"agreed":"original"}`,
		Plan: &v1.DeliveryPlan{Revision: 4, Changes: []*v1.DeliveryChange{
			{Id: "one", Owns: []string{"R1"}},
			{
				Id:          "two",
				Contributes: []string{"R1"},
				After:       []*v1.DeliveryDependency{{Change: "one", Reason: "uses API"}},
			},
		}},
		Requirements: []*v1.DeliveryRequirement{
			{
				Id:           "R1",
				Owner:        "one",
				Contributors: []string{"two"},
				Evidence: []*v1.DeliveryProof{
					{Change: "two", Task: "T3", Run: "proof", Version: 2, Plan: 4, Revision: "sha"},
				},
				Verdict: &v1.DeliveryVerdict{Requirement: "R1", Verdict: "holds", Runs: []string{"proof"}},
			},
		},
		Decisions: []*v1.DeliveryDecision{
			{Action: "revise", Actor: "director", Reason: "retain API", Version: 2, Plan: 4},
			{
				Action:   "judge",
				Actor:    "judge",
				Reason:   "all claims verified",
				Version:  2,
				Plan:     4,
				Snapshot: "proof-sha",
			},
		},
	}
	for _, tc := range []struct {
		args  []string
		query *v1.DeliveryGetRequest
	}{
		{[]string{"get", "--design", "design-a"}, &v1.DeliveryGetRequest{Design: "design-a"}},
		{[]string{"proof", "--change", "two", "--requirement", "R1", "--version", "2", "--plan", "4"},
			&v1.DeliveryGetRequest{Change: "two", Requirement: "R1", Version: 2, Plan: 4}},
		{[]string{"proof", "--contract", "agreement", "--plan", "4", "--snapshot", "proof-sha", "--requirement", "R1"},
			&v1.DeliveryGetRequest{Contract: "agreement", Plan: 4, Snapshot: "proof-sha", Requirement: "R1"}},
		{[]string{"history", "--contract", "agreement"}, &v1.DeliveryGetRequest{Contract: "agreement"}},
	} {
		f := &recordingDelivery{record: proto.CloneOf(record)}
		var out strings.Builder
		if err := planCommand(t.Context(), f, tc.args, nil, &out, ""); err != nil {
			t.Fatal(err)
		}
		want := proto.CloneOf(record)
		if tc.args[0] != "get" {
			want.PendingPlan = nil
			want.PendingBody = ""
			want.Body = ""
			want.OwnerBody = ""
		}
		switch tc.args[0] {
		case "proof":
			want.Decisions = nil
			want.Plan.Changes = nil
		case "history":
			want.Requirements = nil
			want.Plan.Changes = nil
		}
		got := &v1.DeliveryRecord{}
		if err := protojson.Unmarshal(
			[]byte(out.String()),
			got,
		); err != nil || !proto.Equal(got, want) ||
			!proto.Equal(f.get, tc.query) {
			t.Fatalf("%v: query %v, record %s: %v", tc.args, f.get, out.String(), err)
		}
	}
}

func TestPlanDecideReadsFileOrStdin(t *testing.T) {
	t.Parallel()
	decision := &v1.DeliveryDecideRequest{
		Action:   "plan",
		Contract: "agreement",
		Version:  2,
		Plan:     1,
		Reason:   "add a consumer",
		Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{{Id: "login", Base: "synthetic-base",
			Specification: `{"workflow":"demo","decisions":[{"id":"d1","text":"use OIDC"}]}`}}},
	}
	input, err := protojson.Marshal(decision)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "decision.json")
	if err = os.WriteFile(path, input, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{path, "-"} {
		f := &recordingDelivery{
			record: &v1.DeliveryRecord{Contract: "agreement", Version: 2, Plan: &v1.DeliveryPlan{Revision: 2}},
		}
		var out strings.Builder
		var stdin io.Reader
		if source == "-" {
			stdin = strings.NewReader(string(input))
		}
		if err = planCommand(t.Context(), f, []string{"decide", source}, stdin, &out, ""); err != nil {
			t.Fatal(err)
		}
		got := &v1.DeliveryRecord{}
		if err = protojson.Unmarshal(
			[]byte(out.String()),
			got,
		); err != nil || !proto.Equal(got, f.record) ||
			!proto.Equal(f.decision, decision) {
			t.Fatalf("%s: sent %v, returned %s: %v", source, f.decision, out.String(), err)
		}
	}
}

func TestPlanRefusesInvalidFormsAndForwardsRefusal(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"get"}, {"proof", "--change", "c", "--contract", "a"}, {"history", "--design", "d", "--plan", "-1"},
		{"get", "--change", "x", "extra"}, {"proof", "--change", "x", "--snapshot", ""}, {"decide"}, {"decide", "-"}} {
		f := &recordingDelivery{}
		var out strings.Builder
		err := planCommand(t.Context(), f, args, strings.NewReader(`{"action":"begin","caller":"owner"}`), &out, "")
		if _, ok := errors.AsType[usageError](err); !ok || f.decision != nil || f.get != nil || out.Len() != 0 {
			t.Errorf("%v: %v, %v, %q", args, err, f, out.String())
		}
	}
	f := &recordingDelivery{err: errors.New("stale plan")}
	var out strings.Builder
	err := planCommand(
		t.Context(),
		f,
		[]string{"decide", "-"},
		strings.NewReader(`{"action":"begin","contract":"a","version":2,"plan":1}`),
		&out, "",
	)
	if !errors.Is(err, f.err) || out.Len() != 0 {
		t.Fatalf("%v, %q", err, out.String())
	}
}

func TestPlanCommandSendsSessionAndReportsDecisionConflict(t *testing.T) {
	t.Parallel()
	const session = "session-12"
	fake := &toolFake{failPath: "/orrery.v1.Delivery/Decide", failMsg: "stale agreement"}
	socket := startToolDaemon(t, fake)
	file := filepath.Join(t.TempDir(), "begin.json")
	if err := os.WriteFile(
		file,
		[]byte(`{"contract":"demo","version":2,"plan":3,"pendingSeq":8,"action":"accept","reason":"confirmed"}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	var out, stderr strings.Builder
	code := run(
		[]string{"--socket", socket, "plan", "decide", file},
		nil,
		&out,
		&stderr,
		envFrom(map[string]string{protocol.EnvSession: session}),
	)
	calls := fake.take()
	if code != exitFailure || out.Len() != 0 || !strings.Contains(stderr.String(), fake.failMsg) || len(calls) != 1 ||
		calls[0].path != fake.failPath ||
		calls[0].header.Get(protocol.HeaderSession) != session {
		t.Fatalf("exit %d, stdout %q, stderr %q, calls %v", code, out.String(), stderr.String(), calls)
	}
	req := &v1.DeliveryDecideRequest{}
	if err := proto.Unmarshal(calls[0].body, req); err != nil || req.GetPendingSeq() != 8 || req.GetCaller() != "" {
		t.Fatalf("decision: %v, %v", req, err)
	}
}

func TestPlanDecisionUsesAuthenticatedServeForOwner(t *testing.T) {
	t.Parallel()
	f := &recordingDelivery{record: &v1.DeliveryRecord{Contract: "a", State: "active"}}
	_, handler := orreryv1connect.NewDeliveryHandler(f)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(clientinbox.HeaderDevice) != "registered-device" || r.Header.Get("X-Orrery-Client") == "" ||
			r.Header.Get(protocol.HeaderSession) != "" ||
			r.Header.Get(protocol.HeaderTmux) != "" {
			http.Error(w, "expected a serve client without session credentials", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	file := filepath.Join(t.TempDir(), "decision.json")
	if err := os.WriteFile(
		file,
		[]byte(
			`{"contract":"a","version":2,"plan":3,"action":"begin","reason":"build","quote":"build as drawn","accepting":["Q4"]}`,
		),
		0o600,
	); err != nil {
		srv.Close()
		t.Fatal(err)
	}
	var out, stderr strings.Builder
	code := run(
		[]string{"plan", "decide", "--url", srv.URL, "--device", "registered-device", file},
		nil,
		&out,
		&stderr,
		envFrom(nil),
	)
	srv.Close()
	if code != exitOK || stderr.Len() != 0 || !strings.Contains(out.String(), "active") ||
		f.decision.GetQuote() != "build as drawn" ||
		len(f.decision.GetAccepting()) != 1 ||
		f.decision.GetAccepting()[0] != "Q4" ||
		f.decision.GetCaller() != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q, decision %v", code, out.String(), stderr.String(), f.decision)
	}
}

func TestPlanDecisionRefusesMissingSessionAndOwnerImpersonation(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	socket := startToolDaemon(t, fake)
	public := httptest.NewServer(fake)
	defer public.Close()
	for _, tc := range []struct {
		env      map[string]string
		input    string
		viaServe bool
	}{
		{nil, `{"action":"begin"}`, false},
		{map[string]string{protocol.EnvSession: "model"}, `{"action":"ask","quote":"yes"}`, false},
		{map[string]string{protocol.EnvSession: "model"}, `{"action":"begin","accepting":["Q4"]}`, false},
		{map[string]string{protocol.EnvSession: "model"}, `{"action":"begin"}`, true},
		{map[string]string{"TMUX": "a", "TMUX_PANE": "%1"}, `{"action":"begin"}`, true},
		{map[string]string{"TMUX_PANE": "%1"}, `{"action":"begin"}`, false},
		{nil, `{"action":"begin","caller":"owner"}`, true},
	} {
		file := filepath.Join(t.TempDir(), "decision.json")
		if err := os.WriteFile(file, []byte(tc.input), 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{"--socket", socket, "plan", "decide", file}
		if tc.viaServe {
			args = []string{"plan", "decide", "--url", public.URL, "--device", "registered-device", file}
		}
		var out, stderr strings.Builder
		code := run(args, nil, &out, &stderr, envFrom(tc.env))
		if calls := fake.take(); code != exitUsage || len(calls) != 0 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), "plan decide") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q, calls %v", tc, code, out.String(), stderr.String(), calls)
		}
	}
}

func TestPlanOwnerNeedsRegisteredDeviceAndNoSocket(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	for _, args := range [][]string{
		{"plan", "decide", "--url", srv.URL, "-"},
		{"plan", "decide", "--url", srv.URL, "--device", "", "-"},
		{"--socket", "synthetic", "plan", "decide", "--url", srv.URL, "--device", "abc", "-"},
	} {
		var stderr strings.Builder
		if code := run(
			args,
			nil,
			io.Discard,
			&stderr,
			envFrom(nil),
		); code != exitUsage ||
			!strings.Contains(stderr.String(), "--device") {
			t.Errorf("%v: exit %d: %s", args, code, stderr.String())
		}
	}
	if calls := fake.take(); len(calls) != 0 {
		t.Fatalf("unexpected owner request: %v", calls)
	}
}

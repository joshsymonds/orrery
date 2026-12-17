package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// fakeMachines answers the machine calls with the configured replies and records each request. Its err, when set,
// answers every call.
type fakeMachines struct {
	mu             sync.Mutex
	boards         []*v1.WardenBoardRequest
	estimates      []*v1.RunEstimatesRequest
	boardReply     *v1.WardenBoardResponse
	estimatesReply *v1.RunEstimatesResponse
	nows           []*v1.MachineNowRequest
	histories      []*v1.MachineHistoryRequest
	metrics        []*v1.CommandMetricsRequest
	nowReply       *v1.MachineNowResponse
	historyReply   *v1.MachineHistoryResponse
	metricsReply   *v1.CommandMetricsResponse
	err            error
}

func (f *fakeMachines) MachineNow(
	_ context.Context,
	req *connect.Request[v1.MachineNowRequest],
) (*connect.Response[v1.MachineNowResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nows = append(f.nows, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.nowReply), nil
}

func (f *fakeMachines) MachineHistory(
	_ context.Context,
	req *connect.Request[v1.MachineHistoryRequest],
) (*connect.Response[v1.MachineHistoryResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.histories = append(f.histories, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.historyReply), nil
}

func (f *fakeMachines) CommandMetrics(
	_ context.Context,
	req *connect.Request[v1.CommandMetricsRequest],
) (*connect.Response[v1.CommandMetricsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.metrics = append(f.metrics, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.metricsReply), nil
}

func (f *fakeMachines) WardenBoard(
	_ context.Context,
	req *connect.Request[v1.WardenBoardRequest],
) (*connect.Response[v1.WardenBoardResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.boards = append(f.boards, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.boardReply), nil
}

func (f *fakeMachines) RunEstimates(
	_ context.Context,
	req *connect.Request[v1.RunEstimatesRequest],
) (*connect.Response[v1.RunEstimatesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.estimates = append(f.estimates, req.Msg)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(f.estimatesReply), nil
}

// stepPeerWith serves the step server of a table built with opts, and completes the handshake.
func stepPeerWith(t *testing.T, opts ...Option) *peer {
	t.Helper()
	table, err := NewTable(nil, nil, nil, nil, opts...)
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	p, _ := servePipes(t, table.StepServer())
	initialize(p)
	return p
}

func TestRulingToolsStepServerListsTheReadsAndNotFailureSet(t *testing.T) {
	t.Parallel()
	p := stepPeerWith(t, WithMachines(&fakeMachines{}), WithFailures(&fakeFailures{}))

	reply := p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := sortedToolNames(listed.Tools)
	reads := []string{
		"machine_now",
		"machine_history",
		"command_metrics",
		"warden_board",
		"run_estimates",
		"failure_list",
		"failure_get",
	}
	for _, want := range reads {
		if !slices.Contains(names, want) {
			t.Errorf("step server tools/list lacks %s; it lists %v", want, names)
		}
	}
	if slices.Contains(names, "failure_set") {
		t.Errorf("step server tools/list lists failure_set, which is not a step tool; it lists %v", names)
	}
}

func TestRulingToolsMachineNowIsCalledThroughTheStepServer(t *testing.T) {
	t.Parallel()
	reply := &v1.MachineNowResponse{Machine: "vermissian", Class: "gpu", Instance: true, NoReadings: "no node yet"}
	fake := &fakeMachines{nowReply: reply}
	p := stepPeerWith(t, WithMachines(fake))

	outcome := p.tool("machine_now", `{"machine":"vermissian"}`)

	if outcome.isError {
		t.Fatalf("machine_now returned an error: %s", outcome.text)
	}
	want := &v1.MachineNowRequest{Machine: "vermissian"}
	if got := fake.nowRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("MachineNow requests = %v, want %v", got, want)
	}
	var got v1.MachineNowResponse
	unmarshalResult(t, outcome.text, &got)
	if !proto.Equal(&got, reply) {
		t.Fatalf("machine_now result = %s, want the machine as MachineNow gave it", outcome.text)
	}
}

func TestRulingToolsMachineHistoryIsCalledThroughTheStepServer(t *testing.T) {
	t.Parallel()
	reply := &v1.MachineHistoryResponse{Machine: "vermissian", BucketSeconds: 60, Note: "no readings"}
	fake := &fakeMachines{historyReply: reply}
	p := stepPeerWith(t, WithMachines(fake))

	outcome := p.tool("machine_history",
		`{"machine":"vermissian","minutes":30,"fromMs":1700000000000,"toMs":1700001800000}`)

	if outcome.isError {
		t.Fatalf("machine_history returned an error: %s", outcome.text)
	}
	want := &v1.MachineHistoryRequest{Machine: "vermissian", Minutes: 30, FromMs: 1700000000000, ToMs: 1700001800000}
	if got := fake.historyRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("MachineHistory requests = %v, want %v", got, want)
	}
	var got v1.MachineHistoryResponse
	unmarshalResult(t, outcome.text, &got)
	if !proto.Equal(&got, reply) {
		t.Fatalf("machine_history result = %s, want the history as MachineHistory gave it", outcome.text)
	}
}

func TestRulingToolsCommandMetricsIsCalledThroughTheStepServer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		arguments string
		want      *v1.CommandMetricsRequest
	}{
		{
			name:      "by grant",
			arguments: `{"grant":"grant-7","count":3}`,
			want:      &v1.CommandMetricsRequest{Grant: "grant-7", Count: 3},
		},
		{
			name:      "by argv and project",
			arguments: `{"argv":["just","check"],"project":"/repo"}`,
			want:      &v1.CommandMetricsRequest{Argv: []string{"just", "check"}, Project: "/repo"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reply := &v1.CommandMetricsResponse{Project: "/repo"}
			fake := &fakeMachines{metricsReply: reply}
			p := stepPeerWith(t, WithMachines(fake))

			outcome := p.tool("command_metrics", tc.arguments)

			if outcome.isError {
				t.Fatalf("command_metrics returned an error: %s", outcome.text)
			}
			if got := fake.metricsRequests(); len(got) != 1 || !proto.Equal(got[0], tc.want) {
				t.Fatalf("CommandMetrics requests = %v, want %v", got, tc.want)
			}
			var got v1.CommandMetricsResponse
			unmarshalResult(t, outcome.text, &got)
			if !proto.Equal(&got, reply) {
				t.Fatalf("command_metrics result = %s, want the metrics as CommandMetrics gave them", outcome.text)
			}
		})
	}
}

func TestRulingToolsFailureListSendsTheKind(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{listReply: &v1.ListFailuresResponse{Items: []*v1.FailureItem{sampleFailureItem()}}}
	p := stepPeerWith(t, WithFailures(fake))

	outcome := p.tool("failure_list", `{"kind":"hang"}`)

	if outcome.isError {
		t.Fatalf("failure_list returned an error: %s", outcome.text)
	}
	want := &v1.ListFailuresRequest{Kind: "hang"}
	if got := fake.listRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("ListFailures requests = %v, want one with kind hang", got)
	}
}

func TestRulingToolsFailureGetIsCalledThroughTheStepServer(t *testing.T) {
	t.Parallel()
	fake := &fakeFailures{getReply: &v1.GetFailureResponse{Item: sampleFailureItem()}}
	p := stepPeerWith(t, WithFailures(fake))

	outcome := p.tool("failure_get", `{"item":7}`)

	if outcome.isError {
		t.Fatalf("failure_get returned an error: %s", outcome.text)
	}
	want := &v1.GetFailureRequest{Item: 7}
	if got := fake.getRequests(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("GetFailure requests = %v, want %v", got, want)
	}
}

func TestRulingToolsMachineRefusalIsAToolError(t *testing.T) {
	t.Parallel()
	p := stepPeerWith(t, WithMachines(&fakeMachines{err: errors.New("no such machine")}))

	outcome := p.tool("machine_now", `{"machine":"nowhere"}`)

	if !outcome.isError || outcome.text != "no such machine" {
		t.Fatalf("machine_now = %+v, want a tool error with the refusal's text", outcome)
	}
}

func TestRulingToolsWithoutMachinesAnswersNoConnection(t *testing.T) {
	t.Parallel()
	p := stepPeerWith(t)

	for _, name := range []string{"machine_now", "machine_history", "command_metrics"} {
		outcome := p.tool(name, `{}`)
		if !outcome.isError || outcome.text != machineUnavailableText {
			t.Fatalf("%s = %+v, want a tool error saying there is no orreryd connection", name, outcome)
		}
	}
}

// nowRequests is a copy of the MachineNow requests the fake received.
func (f *fakeMachines) nowRequests() []*v1.MachineNowRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.nows)
}

// historyRequests is a copy of the MachineHistory requests the fake received.
func (f *fakeMachines) historyRequests() []*v1.MachineHistoryRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.histories)
}

// metricsRequests is a copy of the CommandMetrics requests the fake received.
func (f *fakeMachines) metricsRequests() []*v1.CommandMetricsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.metrics)
}

func TestFleetSignals_StepTools(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{boardReply: &v1.WardenBoardResponse{Page: &v1.SignalPageResult{NextCursor: "next"}},
		estimatesReply: &v1.RunEstimatesResponse{Page: &v1.SignalPageResult{Snapshot: "snap"}}}
	p := stepPeerWith(t, WithMachines(machines))
	for _, name := range []string{"warden_board", "run_estimates"} {
		if got := p.tool(name, `{"session":"forged"}`); !got.isError {
			t.Fatalf("%s accepted authority", name)
		}
		if got := p.tool(name, `{"page":{"role":"forged"}}`); !got.isError {
			t.Fatalf("%s accepted nested authority", name)
		}
	}
	board := p.tool("warden_board", `{"part":"dump","key":"d"}`)
	estimates := p.tool("run_estimates", `{"page":{"snapshot":"snap","cursor":"next"}}`)
	var b v1.WardenBoardResponse
	var e v1.RunEstimatesResponse
	if board.isError || estimates.isError || protojson.Unmarshal([]byte(board.text), &b) != nil ||
		protojson.Unmarshal([]byte(estimates.text), &e) != nil ||
		!proto.Equal(&b, machines.boardReply) ||
		!proto.Equal(&e, machines.estimatesReply) {
		t.Fatalf("board=%v estimates=%v", board, estimates)
	}
	machines.mu.Lock()
	defer machines.mu.Unlock()
	if len(machines.boards) != 1 || machines.boards[0].GetKey() != "d" || len(machines.estimates) != 1 ||
		machines.estimates[0].GetPage().GetCursor() != "next" {
		t.Fatalf("board calls=%v estimate calls=%v", machines.boards, machines.estimates)
	}
}

func TestFleetSignals_CaptureSizing(t *testing.T) {
	t.Parallel()
	fake := newCaptureFake()
	fake.captureReply.RequestId = "request"
	fake.captureReply.Prior = []*fleetv1.FleetFeedback{{
		AttemptId: "earlier", SignedError: &fleetv1.FleetDimensions{GpuCount: proto.Int64(-1)},
	}}
	p := newPeerWithEvidence(t, nil, nil, fake)
	const prefix = `{"commit":"rev","argv":["check"],"briefs":["b"],`
	for _, invalid := range []string{
		`"gpus":0.5}`, `"memory":-1}`, `"cores":1e999}`, `"role":"warden"}`,
		`"Cores":2}`, `"cores":2,"cores":null}`, `"argv":["other"]}`,
	} {
		if got := p.tool("evidence_capture", prefix+invalid); !got.isError {
			t.Fatalf("accepted %s", invalid)
		}
	}
	got := p.tool("evidence_capture", prefix+`"cores":0.5,"gpus":0,"vram":12}`)
	var reply v1.CaptureEvidenceResponse
	decoder := protojson.UnmarshalOptions{DiscardUnknown: true} // The tool adds its next instruction.
	err := decoder.Unmarshal([]byte(got.text), &reply)
	if got.isError || err != nil || !proto.Equal(&reply, fake.captureReply) {
		t.Fatalf("capture acknowledgement lost prior feedback: %s, %v", got.text, err)
	}
	calls, _ := fake.received()
	if len(calls) != 1 {
		t.Fatalf("capture calls=%v", calls)
	}
	estimate := calls[0].GetEstimate()
	if estimate.GetCpuCores() != 0.5 || estimate.GpuCount == nil || estimate.GetGpuCount() != 0 ||
		estimate.RamBytes != nil ||
		estimate.GetVramBytes() != 12 {
		t.Fatalf("estimate lost optional dimensions: %v", estimate)
	}
}

func TestAccountingWindowTool(t *testing.T) {
	t.Parallel()
	machines := &fakeMachines{estimatesReply: &v1.RunEstimatesResponse{Window: &v1.CommandWindow{Included: 2}}}
	p := stepPeerWith(t, WithMachines(machines))
	got := p.tool("run_estimates", `{"scope":"self","fromMs":0,"toMs":9000,"machine":"local"}`)
	var reply v1.RunEstimatesResponse
	if got.isError || protojson.Unmarshal([]byte(got.text), &reply) != nil || reply.GetWindow().GetIncluded() != 2 {
		t.Fatal(got)
	}
	machines.mu.Lock()
	defer machines.mu.Unlock()
	if len(machines.estimates) != 1 || machines.estimates[0].FromMs == nil || machines.estimates[0].GetToMs() != 9000 ||
		machines.estimates[0].Machine != "local" {
		t.Fatal(machines.estimates)
	}
}

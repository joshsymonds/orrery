package main

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// TestRulingToolsRunAsOrreryTool runs each of the seven ruling reads as `orrery tool NAME` with its arguments as JSON on
// stdin, against a fake daemon that serves Machines and Failures. Each exits 0 with no stderr, and makes the one RPC
// that the read is, with the request its arguments give.
func TestRulingToolsRunAsOrreryTool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stdin string
		path  string
		want  proto.Message
	}{
		{
			name:  "warden_board",
			stdin: `{"grant":"g","part":"guidance","key":"entry","page":{"snapshot":"s","cursor":"next","limit":2}}`,
			path:  enginev1connect.MachinesWardenBoardProcedure,
			want: &v1.WardenBoardRequest{
				Grant: "g",
				Part:  "guidance",
				Key:   "entry",
				Page:  &v1.SignalPage{Snapshot: "s", Cursor: "next", Limit: 2},
			},
		},
		{
			name:  "run_estimates",
			stdin: `{"request":"q","project":"paper","scope":"self"}`,
			path:  enginev1connect.MachinesRunEstimatesProcedure,
			want:  &v1.RunEstimatesRequest{Request: "q", Project: "paper", Scope: "self"},
		},
		{
			name:  "machine_now",
			stdin: `{"machine":"vermissian"}`,
			path:  enginev1connect.MachinesMachineNowProcedure,
			want:  &v1.MachineNowRequest{Machine: "vermissian"},
		},
		{
			name:  "machine_history",
			stdin: `{"machine":"vermissian","minutes":30}`,
			path:  enginev1connect.MachinesMachineHistoryProcedure,
			want:  &v1.MachineHistoryRequest{Machine: "vermissian", Minutes: 30},
		},
		{
			name:  "command_metrics",
			stdin: `{"grant":"grant-7","count":3}`,
			path:  enginev1connect.MachinesCommandMetricsProcedure,
			want:  &v1.CommandMetricsRequest{Grant: "grant-7", Count: 3},
		},
		{
			name:  "failure_list",
			stdin: `{"repository":"orrery","kind":"hang"}`,
			path:  enginev1connect.FailuresListFailuresProcedure,
			want:  &v1.ListFailuresRequest{Repository: "orrery", Kind: "hang"},
		},
		{
			name:  "failure_get",
			stdin: `{"item":7}`,
			path:  enginev1connect.FailuresGetFailureProcedure,
			want:  &v1.GetFailureRequest{Item: 7},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &toolFake{}
			daemon := startToolDaemon(t, fake)

			got := runToolCommand(t, envFrom(nil), daemon, tc.stdin, tc.name)
			if got.code != exitOK || got.stderr != "" {
				t.Fatalf("orrery tool %s = exit %d stderr %q, want exit %d and no stderr",
					tc.name, got.code, got.stderr, exitOK)
			}
			rpcs := fake.take()
			if len(rpcs) != 1 || rpcs[0].path != tc.path {
				t.Fatalf("orrery tool %s made RPCs %q, want one at %s", tc.name, rpcKeys(rpcs), tc.path)
			}
			sent := tc.want.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(rpcs[0].body, sent); err != nil {
				t.Fatalf("decode request of %s: %v", tc.name, err)
			}
			if !proto.Equal(sent, tc.want) {
				t.Fatalf("%s request = %v, want %v", tc.name, sent, tc.want)
			}
		})
	}
}

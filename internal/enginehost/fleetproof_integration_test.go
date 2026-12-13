package enginehost_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/joinedtest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

func joinedReceipt(t *testing.T, rig *joinedtest.Rig) fleetproof.Trace {
	t.Helper()
	cfg := enginehost.ServeConfig{CommandRuns: rig.Commands()}
	enginehost.InstallFleetProof(&cfg, rig.Dir)
	rig.Serve(t, cfg)
	httpClient := cli.SessionHTTPClient(protocol.SessionSocketPath(rig.Socket))
	control := enginev1connect.NewFleetProofControlClient(httpClient, cli.SessionBaseURL)
	published, err := control.ExerciseFleet(t.Context(), connect.NewRequest(rig.Request))
	if err != nil {
		t.Fatal(err)
	}
	reader := fleetproof.ReceiptReader{StateDir: rig.Dir}
	local, err := reader.Latest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(published.Msg.Receipt, local.Ref) {
		t.Fatal("publication mismatch")
	}
	receipts := enginev1connect.NewFleetReceiptsClient(httpClient, cli.SessionBaseURL)
	table, err := stepmcp.NewTable(nil, nil, nil, nil, stepmcp.WithFleetReceipts(receipts))
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	for len(data) < len(local.Bytes) {
		args := fmt.Sprintf(`{"receiptId":%q,"offsetBytes":%d}`, local.Ref.ReceiptId, len(data))
		page, err := table.Call(t.Context(), "fleet_receipt_get", json.RawMessage(args))
		if err != nil || page.IsError {
			t.Fatalf("receipt page: %v %v", err, page)
		}
		var reply v1.GetFleetReceiptResponse
		if err := protojson.Unmarshal([]byte(page.Content[0].Text), &reply); err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(reply.Receipt, local.Ref) || int(reply.OffsetBytes) != len(data) || len(reply.Page) == 0 {
			t.Fatal("different receipt or discontinuous step pages")
		}
		data = append(data, reply.Page...)
	}
	if !bytes.Equal(data, local.Bytes) || fmt.Sprintf("%x", sha256.Sum256(data)) != local.Ref.Sha256 ||
		bytes.Contains(data, []byte("/private/")) {
		t.Fatal("step and local receipt differ or expose private data")
	}
	exercise := new(v1.FleetExercise)
	if err := proto.Unmarshal(data, exercise); err != nil {
		t.Fatal(err)
	}
	current, err := reader.Current(t.Context(), exercise.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	return fleetproof.Trace{Ref: local.Ref, Exercise: exercise, Current: current}
}

func TestFleetR12_JoinedReceipt(t *testing.T) {
	rig := joinedtest.New(t)
	trace := joinedReceipt(t, rig)
	if rig.Lookups.Load() != 0 {
		t.Fatal("direct interrupt reply required reconciliation")
	}
	for _, requirement := range []string{"R12", "R10", "R11"} {
		verdict := (fleetproof.Contributions{Checks: fleetproof.Verifier{}}).Contribution(trace, requirement)
		if verdict.Outcome != fleetproof.Proven {
			t.Fatalf("%s %v gaps=%v", requirement, verdict, trace.Exercise.GapCodes)
		}
	}
	t.Logf(
		"step tool and local CLI reader: same sealed digest %s for three views of %d histories",
		trace.Ref.Sha256,
		len(trace.Exercise.Histories),
	)
}

func TestFleetR12_ReconciledInterruption(t *testing.T) {
	for name, reads := range map[string]int32{"immediate": 1, "delayed": 2} {
		t.Run(name, func(t *testing.T) {
			rig := joinedtest.New(t)
			rig.LoseReply, rig.DelayLookup = true, name == "delayed"
			trace := joinedReceipt(t, rig)
			effects, lookups, submissions := rig.Losses.Load(), rig.Lookups.Load(), rig.Submitted.Load()
			if effects != 1 || lookups != reads || int(submissions) != len(rig.Requests) {
				t.Fatalf("effects=%d lookups=%d submissions=%d", effects, lookups, submissions)
			}
			checkInterruptionOrder(t, trace.Exercise.Observations)
			verdict := (fleetproof.Contributions{Checks: fleetproof.Verifier{}}).Contribution(trace, "R12")
			if len(trace.Exercise.GapCodes) != 0 || verdict.Outcome != fleetproof.Proven {
				t.Fatalf("R12 %v gaps=%v", verdict, trace.Exercise.GapCodes)
			}
			t.Logf("one effect, lookups=%d; fence -> operator -> provider interrupt; sealed R12 Proven", lookups)
		})
	}
}

func checkInterruptionOrder(t *testing.T, facts []*v1.ProofObservation) {
	t.Helper()
	fence, intervention, effect := -1, -1, -1
	for i, fact := range facts {
		if op := fact.GetIntervention(); op != nil {
			if intervention != -1 {
				t.Fatal("duplicate intervention")
			}
			intervention = i
			for j, prior := range facts[:i] {
				if prior.ObservationId == op.FenceId && prior.GetProvider().GetAction() == "list" {
					fence = j
				}
			}
		}
		if fact.GetProvider().GetAction() == "interrupt" {
			effect = i
		}
	}
	if fence < 0 || intervention >= effect || facts[intervention].InstanceId != facts[effect].InstanceId {
		t.Fatalf("fence=%d intervention=%d interrupt=%d", fence, intervention, effect)
	}
}

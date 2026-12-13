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

func TestFleetR12_JoinedReceipt(t *testing.T) {
	rig := joinedtest.New(t)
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
	trace := fleetproof.Trace{Ref: local.Ref, Exercise: exercise, Current: current}
	for _, requirement := range []string{"R12", "R10", "R11"} {
		verdict := (fleetproof.Contributions{Checks: fleetproof.Verifier{}}).Contribution(trace, requirement)
		if verdict.Outcome != fleetproof.Proven {
			t.Fatalf("%s %v gaps=%v", requirement, verdict, exercise.GapCodes)
		}
	}
	t.Logf(
		"step tool and local CLI reader: same sealed digest %s for three views of %d histories",
		local.Ref.Sha256,
		len(exercise.Histories),
	)
}

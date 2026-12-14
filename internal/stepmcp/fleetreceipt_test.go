package stepmcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestFleetR12_ReceiptTool(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writer := fleetproof.ReceiptWriter{StateDir: state, AliasKey: sha256.Sum256([]byte("invented"))}
	input := &v1.FleetExercise{
		Version:    1,
		ExerciseId: "sample",
		ReceiptId:  "sealed",
		Scenario:   &v1.FleetScenarioRef{Version: 1, ScenarioId: "test"},
		Provenance: v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
	}
	for index := range 80 {
		input.Histories = append(input.Histories, &v1.ProofHistory{RequestId: fmt.Sprintf("req-%d", index)})
	}
	sealed, err := writer.Seal(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	service := enginehost.FleetReceiptService{
		Reader:    fleetproof.ReceiptReader{StateDir: state},
		Authorize: func(_ context.Context, id string) bool { calls++; return id == "sealed" },
	}
	table, err := NewTable(nil, nil, nil, nil, WithFleetReceipts(service))
	if err != nil {
		t.Fatal(err)
	}
	call := func(args string) ToolResult {
		t.Helper()
		result, callErr := table.Call(t.Context(), "fleet_receipt_get", json.RawMessage(args))
		if callErr != nil {
			t.Fatal(callErr)
		}
		return result
	}
	for _, invalid := range []string{`{}`, `{"receiptId":"../outside"}`, `{"receiptId":"sealed","path":"/etc"}`, `{"receiptId":"sealed","offsetBytes":-1}`} {
		if !call(invalid).IsError || calls != 0 {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if !call(`{"receiptId":"denied"}`).IsError || calls != 1 {
		t.Fatal("missing authorized RPC error")
	}
	var joined []byte
	for len(joined) < len(sealed.Bytes) {
		limit := 10000
		if len(joined) == 0 {
			limit = 17
		}
		result := call(fmt.Sprintf(`{"receiptId":"sealed","limitBytes":%d,"offsetBytes":%d}`, limit, len(joined)))
		if result.IsError || len(result.Content) != 1 {
			t.Fatalf("page: %+v", result)
		}
		var page v1.GetFleetReceiptResponse
		if err = protojson.Unmarshal([]byte(result.Content[0].Text), &page); err != nil {
			t.Fatal(err)
		}
		want := min(limit, fleetproof.ReceiptPageBytes, len(sealed.Bytes)-len(joined))
		if !proto.Equal(sealed.Ref, page.Receipt) || page.OffsetBytes != uint64(len(joined)) ||
			page.TotalBytes != uint64(len(sealed.Bytes)) ||
			len(page.Page) != want {
			t.Fatal("wrong seal or byte range")
		}
		joined = append(joined, page.Page...)
		if len(joined) < len(sealed.Bytes) && page.GetNextOffsetBytes() != uint64(len(joined)) ||
			len(joined) == len(sealed.Bytes) && page.NextOffsetBytes != nil {
			t.Fatal("bad continuation")
		}
	}
	if calls < 4 || !bytes.Equal(joined, sealed.Bytes) ||
		fmt.Sprintf("%x", sha256.Sum256(joined)) != sealed.Ref.Sha256 {
		t.Fatal("tool did not reconstruct exact receipt")
	}
}

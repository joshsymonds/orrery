package server_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestContractsGetOmitsLengthForVersionAndWorkingCopy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	proposal := contractTestVersion(
		t, contractTestBody(contractIDW, contractTitleVersion, "serious"), 1,
		contractWriterA, "Synthetic proposal.", contractTimeA, nil,
	)
	if err := st.ProposeContract(ctx, contractIDW, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))
	get := func() *orreryv1.ContractsGetResponse {
		t.Helper()
		reply, err := client.Get(ctx, connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractIDW}))
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		return reply.Msg
	}
	if got := get().GetLength(); got != nil {
		t.Fatalf("version carries a length: %v", got)
	}

	working := contractTestBody(contractIDW, contractTitleRows, "serious")
	working.Intent = strings.Repeat("Synthetic detail.\n", 200)
	encoded, err := protojson.Marshal(working)
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	writeWorkingRow(t, st, "R1", string(encoded), contractTimeBRev)
	msg := get()
	if got := msg.GetLength(); got != nil {
		t.Fatalf("working copy carries a length: %v", got)
	}
	if got := msg.GetWorking().GetContract().GetIntent(); got != working.GetIntent() {
		t.Fatalf("working copy intent = %q, want %q", got, working.GetIntent())
	}
}

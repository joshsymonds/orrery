package server_test

import (
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// rowStepStep is the research step the row step test names on one of its writes.
const rowStepStep = "step-research-synthetic"

// writeRowStepRow stores one write to row of contractIDW in st, from contractWriterA at at, naming step, which leaves
// the body as rowWriteBody gives it.
func writeRowStepRow(t *testing.T, st *store.Store, row, step string, at int64) {
	t.Helper()
	if _, _, err := st.WriteContractRow(t.Context(), store.ContractRowChange{
		Contract: contractIDW, Row: row, Action: store.RowActionWrite, Step: step, Session: contractWriterA, At: at,
	}, func(current store.ContractBody) (store.ContractBody, error) {
		current.Body = rowWriteBody(t, contractTitleRows)
		return current, nil
	}); err != nil {
		t.Fatalf("WriteContractRow %s: %v", row, err)
	}
}

func TestContractsRowStepWriteServesStepOnRowWrite(t *testing.T) {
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
	writeRowStepRow(t, st, "F1", rowStepStep, contractTimeBRev)
	writeRowStepRow(t, st, "R1", "", contractTimeBRev+10)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	got, err := client.Get(ctx, connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractIDW}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	rows := got.Msg.GetRows()
	if len(rows) != 2 || rows[0].GetRow() != "F1" || rows[0].GetStep() != rowStepStep ||
		rows[1].GetRow() != "R1" || rows[1].GetStep() != "" {
		t.Fatalf("rows = %v, want F1 from step %s and R1 from no step", rows, rowStepStep)
	}
}

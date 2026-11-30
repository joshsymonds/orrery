package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// typedContractBody returns contractTestBody for id with its failure F1 answering with the verb recover, and two
// premises: P1 whose survival is recorded as true, and P2 whose survival is recorded as false.
func typedContractBody(id string) *enginev1.EpicContract {
	body := contractTestBody(id, "Synthetic typed", "serious")
	body.Failures[0].Verb = "recover"
	body.Premises = []*enginev1.EpicPremise{
		{Id: "P1", Text: "Synthetic premise.", IfWrong: "Synthetic consequence.", Survives: proto.Bool(true)},
		{Id: "P2", Text: "Synthetic premise.", IfWrong: "Synthetic consequence.", Survives: proto.Bool(false)},
	}
	return body
}

// assertTypedRows fails the test unless contract carries the verb and the survivals typedContractBody sets, and says
// where they were read.
func assertTypedRows(t *testing.T, where string, contract *orreryv1.EpicContract) {
	t.Helper()
	if len(contract.GetFailures()) != 1 || len(contract.GetPremises()) != 2 {
		t.Fatalf("%s has %d failures and %d premises, want 1 and 2", where, len(contract.GetFailures()),
			len(contract.GetPremises()))
	}
	if verb := contract.GetFailures()[0].GetVerb(); verb != "recover" {
		t.Fatalf("%s failure verb = %q, want %q", where, verb, "recover")
	}
	if survives := contract.GetPremises()[0].Survives; survives == nil || !*survives {
		t.Fatalf("%s premise P1 survives = %v, want true", where, survives)
	}
	if survives := contract.GetPremises()[1].Survives; survives == nil || *survives {
		t.Fatalf("%s premise P2 survives = %v, want false", where, survives)
	}
}

// TestContractRowsTypedGetServesVerbAndSurvives checks that a contract stored with a failure's verb and premises'
// survivals is served by Contracts.Get with both, in its version and in its working copy.
func TestContractRowsTypedGetServesVerbAndSurvives(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	proposal := contractTestVersion(
		t, typedContractBody(contractIDW), 1, contractWriterA, "Synthetic proposal.", contractTimeA, nil,
	)
	if err := st.ProposeContract(ctx, contractIDW, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	encoded, err := protojson.Marshal(typedContractBody(contractIDW))
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	writeWorkingRow(t, st, "F1", string(encoded), contractTimeBRev)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(ctx, connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractIDW}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	versions := reply.Msg.GetVersions()
	if len(versions) != 1 {
		t.Fatalf("versions = %d, want 1", len(versions))
	}
	assertTypedRows(t, "version 1", versions[0].GetContract())
	working := reply.Msg.GetWorking()
	if working == nil {
		t.Fatal("Get has no working copy, want the row write's copy")
	}
	assertTypedRows(t, "working copy", working.GetContract())
}

// TestContractRowsTypedGetWithoutVerbOrSurvivesServesUnset checks that a contract stored without a failure's verb or a
// premise's survival is served with the verb empty and the survival unset.
func TestContractRowsTypedGetWithoutVerbOrSurvivesServesUnset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	body := contractTestBody(contractIDW, "Synthetic plain", "serious")
	body.Premises = []*enginev1.EpicPremise{{Id: "P1", Text: "Synthetic premise.", IfWrong: "Synthetic consequence."}}
	proposal := contractTestVersion(t, body, 1, contractWriterA, "Synthetic proposal.", contractTimeA, nil)
	if err := st.ProposeContract(ctx, contractIDW, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(ctx, connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractIDW}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	versions := reply.Msg.GetVersions()
	if len(versions) != 1 || len(versions[0].GetContract().GetFailures()) != 1 ||
		len(versions[0].GetContract().GetPremises()) != 1 {
		t.Fatalf("versions = %v, want version 1 with one failure and one premise", versions)
	}
	contract := versions[0].GetContract()
	if verb := contract.GetFailures()[0].GetVerb(); verb != "" {
		t.Fatalf("failure verb = %q, want none", verb)
	}
	if survives := contract.GetPremises()[0].Survives; survives != nil {
		t.Fatalf("premise survives = %v, want unset", *survives)
	}
}

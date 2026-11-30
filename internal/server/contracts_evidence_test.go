package server_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// contractIDE is the proposed contract the evidence tests read. Its R1 is judged by an evidence item and its R2 is a
// legacy requirement with no item.
const contractIDE = "synthetic-repo/evidence"

// evidenceItemBody returns the body of contractIDE with R1 judged by an evidence item that captures a command and names
// a test file, and R2 a legacy requirement with its evidence and kind and no item.
func evidenceItemBody(t *testing.T) *enginev1.EpicContract {
	t.Helper()
	body := contractTestBody(contractIDE, "Synthetic evidence", "serious")
	body.Requirements = []*enginev1.EpicRequirement{
		{
			Id: "R1", Text: "Synthetic requirement one.",
			Item: &enginev1.EvidenceItem{
				Capture:    []string{"go", "test", "./internal/synthetic/..."},
				Tests:      []string{"internal/synthetic/synthetic_test.go"},
				Conclusion: "Synthetic conclusion one.",
			},
		},
		{Id: "R2", Text: "Synthetic requirement two.", Evidence: "Synthetic evidence.", Kind: "check"},
	}
	return body
}

// proposeEvidenceContract proposes contractIDE at version 1 with body, written by contractWriterA.
func proposeEvidenceContract(t *testing.T, st *store.Store, body *enginev1.EpicContract) {
	t.Helper()
	version := contractTestVersion(t, body, 1, contractWriterA, "Synthetic proposal.", contractTimeA, nil)
	if err := st.ProposeContract(t.Context(), contractIDE, version); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
}

// evidenceGet answers the Get of contractIDE through client, and fails t unless it answers without error.
func evidenceGet(t *testing.T, client orreryv1connect.ContractsClient) *orreryv1.ContractsGetResponse {
	t.Helper()
	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractIDE}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return reply.Msg
}

// wantEvidenceRequirements is the requirement list of evidenceItemBody as Get serves it: R1 with its conclusion, its
// capture and its tests, and R2 with its evidence and kind and nothing of an item.
func wantEvidenceRequirements() []*orreryv1.EpicRequirement {
	return []*orreryv1.EpicRequirement{
		{
			Id: "R1", Text: "Synthetic requirement one.", Conclusion: "Synthetic conclusion one.",
			Capture: []string{"go", "test", "./internal/synthetic/..."},
			Tests:   []string{"internal/synthetic/synthetic_test.go"},
		},
		{Id: "R2", Text: "Synthetic requirement two.", Evidence: "Synthetic evidence.", Kind: "check"},
	}
}

func TestRequirementEvidenceServedVersionCarriesCaptureAndTests(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeEvidenceContract(t, st, evidenceItemBody(t))
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	versions := evidenceGet(t, client).GetVersions()
	if len(versions) != 1 {
		t.Fatalf("versions = %d, want 1", len(versions))
	}
	got := versions[0].GetRequirements()
	want := wantEvidenceRequirements()
	if !proto.Equal(&orreryv1.ContractVersion{Requirements: got}, &orreryv1.ContractVersion{Requirements: want}) {
		t.Fatalf("version requirements = %v, want %v", got, want)
	}
}

func TestRequirementEvidenceServedWorkingCopyCarriesCaptureAndTests(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposeEvidenceContract(t, st, contractTestBody(contractIDE, "Synthetic evidence", "serious"))
	body, err := protojson.Marshal(evidenceItemBody(t))
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	if _, _, err := st.WriteContractRow(t.Context(), store.ContractRowChange{
		Contract: contractIDE, Row: "R1", Action: store.RowActionWrite, Words: "Synthetic evidence for R1.",
		Session: contractWriterA, At: contractTimeB,
	}, func(current store.ContractBody) (store.ContractBody, error) {
		current.Body = string(body)
		return current, nil
	}); err != nil {
		t.Fatalf("WriteContractRow: %v", err)
	}
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply := evidenceGet(t, client)
	if len(reply.GetVersions()) != 1 {
		t.Fatalf("versions = %d, want 1", len(reply.GetVersions()))
	}
	if versionR1 := reply.GetVersions()[0].GetRequirements()[0]; len(versionR1.GetCapture()) != 0 ||
		len(versionR1.GetTests()) != 0 {
		t.Fatalf("version R1 = %v, want no capture or tests: the working copy alone carries them", versionR1)
	}
	got := reply.GetWorking().GetRequirements()
	want := wantEvidenceRequirements()
	if !proto.Equal(&orreryv1.ContractWorking{Requirements: got}, &orreryv1.ContractWorking{Requirements: want}) {
		t.Fatalf("working requirements = %v, want %v", got, want)
	}
}

package server_test

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// contractCompatibleID is the contract the legacy body test stores, and contractCompatibleBody is its body as it was
// stored before the contract fields: no failure verb, no premise survival, and a requirement R1 with an evidence item
// and a requirement R2 with none, which is a legacy requirement.
const (
	contractCompatibleID   = "synthetic-repo/compatible"
	contractCompatibleBody = `{
  "id": "synthetic-repo/compatible",
  "repository": "/synthetic/repo",
  "title": "Synthetic compatible",
  "care": "serious",
  "intent": "Synthetic intent.",
  "failures": [
    {"id": "F1", "text": "Synthetic failure.", "rating": "serious", "response": "prevent: R1"}
  ],
  "premises": [
    {"id": "P1", "text": "Synthetic premise.", "ifWrong": "Synthetic consequence."}
  ],
  "requirements": [
    {
      "id": "R1",
      "text": "Synthetic requirement.",
      "item": {
        "capture": ["go", "test", "./..."],
        "tests": ["internal/synthetic/synthetic_test.go"],
        "conclusion": "Synthetic conclusion.",
        "kind": "test"
      }
    },
    {"id": "R2", "text": "Synthetic review.", "evidence": "Synthetic evidence.", "kind": "review"}
  ]
}`
)

// assertProtos fails the test unless got and want hold equal messages in the same order. where names the list.
func assertProtos[T proto.Message](t *testing.T, where string, got, want []T) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s has %d entries, want %d: %v", where, len(got), len(want), got)
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("%s entry %d = %v, want %v", where, i, got[i], want[i])
		}
	}
}

// TestContractFieldsCompatibleGetServesLegacyBody checks that a contract version stored with a body from before the
// contract fields is served by Contracts.Get with the new fields empty: the failure's verb is "", the premise's
// survival is unset, and each requirement carries its item's capture and tests, or none when it has no item. The
// failure's response and the premise's text are served as stored.
func TestContractFieldsCompatibleGetServesLegacyBody(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	proposal := store.ContractVersion{
		Version: 1, Repository: "/synthetic/repo", Title: "Synthetic compatible", Care: "serious",
		Body: contractCompatibleBody, Words: "Synthetic proposal.", Writer: contractWriterA, At: contractTimeA,
	}
	if err := st.ProposeContract(ctx, contractCompatibleID, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(ctx, connect.NewRequest(&orreryv1.ContractsGetRequest{Id: contractCompatibleID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	versions := reply.Msg.GetVersions()
	if len(versions) != 1 {
		t.Fatalf("versions = %d, want 1", len(versions))
	}
	contract := versions[0].GetContract()
	assertProtos(t, "failures", contract.GetFailures(), []*orreryv1.EpicFailure{{
		Id: "F1", Text: "Synthetic failure.", Rating: "serious", Response: "prevent: R1", Verb: "",
	}})
	assertProtos(t, "premises", contract.GetPremises(), []*orreryv1.EpicPremise{{
		Id: "P1", Text: "Synthetic premise.", IfWrong: "Synthetic consequence.",
	}})
	if survives := contract.GetPremises()[0].Survives; survives != nil {
		t.Fatalf("premise P1 survives = %v, want unset", *survives)
	}
	assertProtos(t, "requirements", versions[0].GetRequirements(), []*orreryv1.EpicRequirement{
		{
			Id: "R1", Text: "Synthetic requirement.", Conclusion: "Synthetic conclusion.",
			Capture: []string{"go", "test", "./..."}, Tests: []string{"internal/synthetic/synthetic_test.go"},
		},
		{Id: "R2", Text: "Synthetic review.", Evidence: "Synthetic evidence.", Kind: "review"},
	})
}

// insertLegacyEdge writes the edge from contract to after of design into the store file at path with no reason, as an
// edge stored before the reason column names none, so the column takes its default.
func insertLegacyEdge(t *testing.T, path, design, contract, after string, created time.Time) {
	t.Helper()
	raw, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open raw handle: %v", err)
	}
	defer func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	}()
	if _, err := pgtest.ExecContext(
		t.Context(),
		raw,
		`INSERT INTO design_edges (design, contract, after, created) VALUES ($1, $2, $3, $4)`,
		design,
		contract,
		after,
		created.Unix(),
	); err != nil {
		t.Fatalf("insert legacy edge %s after %s: %v", contract, after, err)
	}
}

// TestContractFieldsCompatibleDesignEdgeWithoutReason checks that Designs.Get serves an edge stored without a reason
// with an empty reason beside its after id, and that the after list of the contract still names that id.
func TestContractFieldsCompatibleDesignEdgeWithoutReason(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, path := openContractStore(t)
	const (
		designID    = "synthetic-design-legacy"
		firstID     = "synthetic-repo/legacy-first"
		secondID    = "synthetic-repo/legacy-second"
		firstTitle  = "Synthetic legacy one"
		secondTitle = "Synthetic legacy two"
	)
	if err := st.CreateDesign(ctx, store.Design{
		ID: designID, Title: "Synthetic legacy design", Conversation: designSession, Created: time.Unix(designTime, 0),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	for _, member := range []struct{ id, title string }{{firstID, firstTitle}, {secondID, secondTitle}} {
		proposal := contractTestVersion(t, contractTestBody(member.id, member.title, "serious"), 1,
			designSession, "Synthetic proposal.", designTime, nil)
		if err := st.ProposeContractInDesign(ctx, designID, member.id, proposal); err != nil {
			t.Fatalf("ProposeContractInDesign %s: %v", member.id, err)
		}
	}
	insertLegacyEdge(t, path, designID, secondID, firstID, time.Unix(designTime, 0))

	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))
	got, err := client.Get(ctx, connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := &orreryv1.Design{
		Id:           designID,
		Title:        "Synthetic legacy design",
		Conversation: designSession,
		Created:      designTime,
		State:        "drafting: 0 of 2 accepted",
		Contracts: []*orreryv1.DesignContract{
			{
				Id: firstID, Title: firstTitle, Repository: "/synthetic/repo", State: "proposed", Position: 1,
			},
			{
				Id: secondID, Title: secondTitle, Repository: "/synthetic/repo", State: "proposed", Position: 2,
				After:       []string{firstID},
				StartsAfter: []*orreryv1.DesignStartAfter{{After: firstID, Reason: ""}},
			},
		},
	}
	if !proto.Equal(got.Msg.GetDesign(), want) {
		t.Fatalf("Get design = %v, want %v", got.Msg.GetDesign(), want)
	}
}

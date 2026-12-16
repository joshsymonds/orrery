package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	reservedDesign    = "joined-behavior"
	reservedContract  = "example-1234567/agreement"
	reservedChange    = "example-1234567/first"
	reservedWriter    = "writer"
	reservedAgreement = `{"id":"example-1234567/agreement","title":"Joined result","repository":"/work/example",
		"intent":"Two repositories behave as one","requirements":[
		{"id":"R7","text":"Joined result","item":{"conclusion":"Output agrees"}},
		{"id":"R3","text":"Shared interface","item":{"conclusion":"Interface works"}}]}`
	reservedDeclaration = `version=1
[[recipes]]
id="suite"
argv=["go","test","./internal/store/"]
directory="."
members=[{id="open",selector="TestOpen",artifacts=["out/store.json"]},{id="close",selector="TestClose"}]
[[obligations]]
id="read"
recipe="suite"
scope={required=true,phases=["green"]}
witnesses=[{id="opens",member="open",assertion="Can read",artifact="out/store.json"}]
`
)

// reservedStore opens a store whose delivery plan carries one change with its proof pin, through exported APIs only.
func reservedStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "orrery.db"), storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err = st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: reservedWriter, Dir: "/work/engine", State: "idle"}},
		time.Unix(1700004000, 0),
	); err != nil {
		t.Fatal(err)
	}
	if err = st.CreateDesign(
		ctx,
		store.Design{
			ID:           reservedDesign,
			Title:        "Both together",
			Conversation: reservedWriter,
			Created:      time.Unix(100, 0),
		},
	); err != nil {
		t.Fatal(err)
	}
	proposal := store.ContractVersion{
		Title:      "Joined result",
		Repository: "/work/example",
		Body:       reservedAgreement,
		Writer:     reservedWriter,
		At:         101,
	}
	if err = st.ProposeContractInDesign(ctx, reservedDesign, reservedContract, proposal); err != nil {
		t.Fatal(err)
	}
	change := &v1.DeliveryChange{
		Id:            reservedChange,
		Title:         "Interface",
		Repository:    "/work/example",
		Host:          "local",
		Base:          strings.Repeat("a", 40),
		Target:        "main",
		Reason:        "Both callers need the interface",
		Owns:          []string{"R3", "R7"},
		Specification: `{"id":"example-1234567/first","title":"Interface","repository":"/work/example","requirements":[{"id":"R3","text":"Shared interface"},{"id":"R7","text":"Joined result"}]}`,
	}
	plan, err := st.DecideDelivery(ctx, &v1.DeliveryDecideRequest{
		Contract: reservedContract, Version: 1, Action: "plan", Reason: "Interface",
		Proposed: &v1.DeliveryPlan{Changes: []*v1.DeliveryChange{change}},
	}, "director", reservedWriter, time.Unix(102, 0), nil, reservedStage)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	rows := reservedRows(t, plan.GetPlan().GetChanges()...)
	if _, err = st.DecideDelivery(ctx, &v1.DeliveryDecideRequest{
		Contract: reservedContract, Version: 1, Plan: plan.GetPlan().GetRevision(), Action: "begin", Reason: "Build",
	}, "owner", "", time.Unix(1700000000, 0), rows, reservedStage); err != nil {
		t.Fatalf("begin: %v", err)
	}
	return st
}

func reservedStage(context.Context, string, []string) (store.AcceptedOpen, error) {
	return store.AcceptedOpen{}, nil
}

func reservedRows(t *testing.T, changes ...*v1.DeliveryChange) []store.ChangeRow {
	t.Helper()
	rows := make([]store.ChangeRow, 0, len(changes))
	for _, change := range changes {
		created := time.Unix(1700000000, 0)
		pin := reservedPin(t, change)
		row := store.ChangeRow{
			ID: change.Id, Repository: change.Repository, Title: change.Title, Base: change.Base, Host: change.Host,
			Created: created, Changed: created, Phase: "accepted", ProofPin: pin,
		}
		row.Workflow.Name = store.DefaultWorkflowName
		spec, err := store.DeliverySpecification(change)
		if err != nil {
			t.Fatal(err)
		}
		for _, requirement := range spec.GetRequirements() {
			row.Requirements = append(row.Requirements, store.RequirementOf(requirement))
		}
		rows = append(rows, row)
	}
	return rows
}

// reservedPin is the proof pin of change: its declaration, resolved as trusted preparation resolves it.
func reservedPin(t *testing.T, change *v1.DeliveryChange) *proof.Pin {
	t.Helper()
	pin := &proof.Pin{
		Version:    1,
		Repository: change.Repository,
		Host:       change.Host,
		Base:       change.Base,
		GitObject:  strings.Repeat("c", 40),
		Original:   []byte(reservedDeclaration),
		Authority:  "accepted execution",
	}
	pin.SHA256 = fmt.Sprintf("%x", sha256.Sum256(pin.Original))
	if _, err := toml.Decode(reservedDeclaration, &pin.Effective); err != nil {
		t.Fatal(err)
	}
	return pin
}

// reservedRun is the proof run the ledger reserves for the change: its one write, and the member set it executes.
type reservedRun struct {
	event proof.RunEvent
	set   proof.MemberSet
}

// reservedRunFor is the run of the reserved change, written by the reserved writer through the store's own access.
func reservedRunFor(t *testing.T, st *store.Store) reservedRun {
	t.Helper()
	pin := reservedPin(t, &v1.DeliveryChange{Repository: "/work/example", Host: "local", Base: strings.Repeat("a", 40)})
	scope := &v1.ProofRecord_Scope{
		Design:     reservedDesign,
		Change:     reservedChange,
		Repository: pin.Repository,
		Base:       pin.Base,
		Candidate:  pin.Base,
		Target:     "main",
	}
	key := &v1.ProofRecord_Agreement{Contract: reservedContract, Version: 1, Plan: 1}
	scope.Original, scope.Effective, scope.Authorized = key, key, key
	node := func(id string) *proof.Record {
		return &proof.Record{
			Version: 1,
			Id:      "reserved-" + id,
			Scope:   scope,
			Reason:  "inspect " + id,
			Actor:   reservedWriter,
			State:   v1.ProofRecord_OUTCOME_PENDING,
		}
	}
	members := []string{"open", "close"}
	consumer := &v1.ProofRecord_Consumer{
		Scope:       scope,
		Requirement: "R7",
		Phase:       "green",
		ConsumerId:  "primary",
		Obligation:  "read",
		Expectation: "opens",
	}
	consumer.Slot = proto.Uint32(0)
	decl := node("decl")
	decl.Payload = &v1.ProofRecord_Declaration_{Declaration: &v1.ProofRecord_Declaration{
		SchemaVersion: 1, GitObject: pin.GitObject, Sha256: pin.SHA256, OriginalToml: pin.Original,
		EffectiveJson: reservedJSON(t, pin.Effective), Authority: pin.Authority,
	}}
	manifest := node("manifest")
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{
		Recipe: "suite", Argv: []string{"go", "test", "./internal/store/"}, Directory: ".", Tree: "tree",
		Digest: "resolved", DeclarationSha256: pin.SHA256,
		Coverage: &v1.ProofRecord_Coverage{Kind: "suite", Members: members},
	}}
	witness := pin.Effective.Obligations[0].Witnesses[0]
	exp := node(witness.ID)
	exp.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
		Consumer:  consumer,
		Witness:   witness.ID,
		Member:    witness.Member,
		Assertion: witness.Assertion,
		Artifact:  witness.Artifact,
	}}
	ob := node(consumer.Obligation)
	ob.Payload = &v1.ProofRecord_Obligation_{Obligation: &v1.ProofRecord_Obligation{
		Consumer: consumer, Claim: "Joined result", Required: true, Recipe: "suite",
		ExpectationIds: []string{exp.Id}, DeclarationId: decl.Id,
	}}
	ex := &v1.ProofRecord_Execution{
		ManifestId: manifest.Id,
		Consumers:  []*v1.ProofRecord_Consumer{consumer},
		Members:    members,
		Generation: 1,
	}
	req := node("request")
	req.RequestId = req.Id
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: consumer, Operation: &v1.ProofRecord_Request_Execution{Execution: ex},
	}}
	auth := proof.RunAuthority{Access: ProofRunAccess(st, reservedWriter), Isolation: "workspace"}
	event := proof.RunEvent{Authority: auth, Write: proof.Append{
		Version: 1, Scope: scope, Actor: reservedWriter, WriteID: "reserve",
		Records: []*proof.Record{decl, manifest, exp, ob, req},
	}}
	set := proof.MemberSet{
		RequestID: req.Id,
		Execution: ex,
		Inputs: proof.ResolvedInputs{
			InputRequest: proof.InputRequest{Receiver: consumer, Requested: manifest.GetManifest()},
		},
	}
	return reservedRun{event: event, set: set}
}

func reservedJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// reservedRecipe is the invocation recipe of a reserved run. The production recipe resolves the project's inventory on a
// host, which a ledger test does not have; this one resolves nothing, so the production ProofCheck and BindProofCheck run
// over exactly what the ledger reserved.
func reservedRecipe(context.Context, proof.RunAuthority, proof.RunWork) (ProofCheck, error) {
	return ProofCheck{}, nil
}

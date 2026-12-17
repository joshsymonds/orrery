package store

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

func TestUpgradeWriterProof(t *testing.T) {
	ctx := t.Context()
	st := graphStore(t)
	active := beginGraph(t, st)
	member := active.Plan.Changes[0]
	row, err := st.Epic(ctx, member.Id)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := proof.Resolve(
		ctx,
		storedProofSource{},
		proof.ResolveRequest{Repository: row.Repository, Host: row.Host, Base: row.Base, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := proof.PinStages(pin, strings.Repeat("b", 40), []byte(`version = 1
[[bindings]]
stage="task-gate"
gate="check"
scope={required=true,phases=["green"]}
[[bindings]]
stage="release"
scope={required=true,phases=["green"]}
`))
	if err != nil {
		t.Fatal(err)
	}
	row.ProofPin, row.ProofStages = pin, policy
	adopt := func(candidate ChangeRow, maker Maker) error {
		return st.UpgradeWriterProof(ctx, candidate, "reuse applicable checks", maker, epicCreated())
	}
	owner := Maker{By: MakerOwner}
	stale := row
	stale.StoredBase = "moved"
	if adopt(stale, owner) == nil || adopt(row, Maker{By: MakerConversation, Session: "other"}) == nil {
		t.Fatal("accepted stale or unauthorized upgrade")
	}
	if err = adopt(row, owner); err != nil {
		t.Fatal(err)
	}
	if adopt(row, owner) == nil {
		t.Fatal("overwrote existing pin")
	}
	got, err := st.Epic(ctx, row.ID)
	if err != nil || got.ProofStages != nil || got.WriterUpgrade == nil ||
		got.WriterUpgrade.AgreementBase != member.Base ||
		got.WriterUpgrade.Policy.SHA256 != policy.SHA256 ||
		got.Base != row.Base ||
		got.StoredBase != row.StoredBase ||
		len(got.Decisions) != len(row.Decisions)+1 {
		t.Fatalf("wrong upgrade %v %v", got.WriterUpgrade, err)
	}
	if release, e := st.ReleasePolicy(ctx, row.ID); e != nil || release != nil {
		t.Fatal("changed release", e)
	}
}

// A later origin supplies the reporter while proof still cites the original
// agreement. A step prepared before adoption cannot claim writer credit.
func TestWriterUpgradeStageAuthority(t *testing.T) {
	_, spec, bind := writerGateFixture(t)
	if err := bind(spec); err != nil {
		t.Fatal(err)
	}
}

func TestProductionWriterGateRound(t *testing.T) {
	st, spec, bind := writerGateFixture(t)
	save := func(round int, stage string) {
		t.Helper()
		loop := StepLoop{ID: spec.WriterStep, Round: round, Stage: stage, StageFrom: epicCreated()}
		if err := st.ApplyEngine(t.Context(), []EngineOp{loop}, epicCreated()); err != nil {
			t.Fatal(err)
		}
	}
	spec.Round = 1
	if bind(spec) == nil {
		t.Fatal("authorized a future round before checks")
	}
	save(0, StepStageChecks)
	if err := bind(spec); err != nil {
		t.Fatalf("first gate before return: %v", err)
	}
	bad := spec
	bad.WriterStep = "another-writer"
	if bind(bad) == nil {
		t.Fatal("authorized a different writer")
	}
	bad = spec
	bad.Round = 2
	if bind(bad) == nil {
		t.Fatal("skipped a round")
	}
	save(1, StepStageChecks)
	if err := bind(spec); err != nil {
		t.Fatalf("re-adopt recorded return: %v", err)
	}
	spec.Round = 2
	if err := bind(spec); err != nil {
		t.Fatalf("next gate before return: %v", err)
	}
	save(2, StepStageChecks)
	spec.Round = 1
	if bind(spec) == nil {
		t.Fatal("authorized obsolete round")
	}
}

func writerGateFixture(t *testing.T) (*Store, proof.ActivationSpec, func(proof.ActivationSpec) error) {
	t.Helper()
	ctx := t.Context()
	st := graphStore(t)
	member := beginGraph(t, st).Plan.Changes[0]
	origin, merge := strings.Repeat("d", 40), strings.Repeat("e", 40)
	proofExec(t, st, "UPDATE epics SET base=$1,stored_base=$2 WHERE id=$3", origin, merge, member.Id)
	row, err := st.Epic(ctx, member.Id)
	if err != nil {
		t.Fatal(err)
	}
	row.ProofPin, err = proof.Resolve(
		ctx,
		storedProofSource{},
		proof.ResolveRequest{Repository: row.Repository, Host: row.Host, Base: origin, Authority: "reviewed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	row.ProofStages, err = proof.PinStages(row.ProofPin, "policy", []byte(`version=1
[[bindings]]
stage="task-gate"
gate="check"
scope={required=true,phases=["green"]}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err = st.UpgradeWriterProof(
		ctx,
		row,
		"reviewed",
		Maker{By: MakerConversation, Session: "writer"},
		epicCreated(),
	); err != nil {
		t.Fatal(err)
	}
	item, err := encodeItem(runItem())
	if err != nil {
		t.Fatal(err)
	}
	proofExec(
		t,
		st,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,attempt,base,step) VALUES ($1,1,1,'T1','Joined',$2,1,$3,'writer-step')`,
		row.ID,
		item,
		merge,
	)
	step := StepAdd{
		ID:         "writer-step",
		Epic:       row.ID,
		Task:       "T1",
		Revision:   merge,
		GateName:   "check",
		GateSource: "data",
		Host:       row.Host,
	}
	if err = st.ApplyEngine(ctx, []EngineOp{step}, epicCreated()); err != nil {
		t.Fatal(err)
	}
	auth := proof.RunAuthority{Access: (&traceAccess{}).access()}
	auth.Access.Principal.ID = "writer"
	rev := proof.AgreementRevision{Contract: graphContractID, Version: 1, Plan: 1}
	spec := proof.ActivationSpec{
		Actor:             "writer",
		Authority:         "reviewed",
		Host:              row.Host,
		Repository:        row.Repository,
		Design:            graphDesignID,
		Change:            row.ID,
		Original:          rev,
		Effective:         rev,
		Authorized:        rev,
		AgreementBase:     member.Base,
		ExecutionBase:     merge,
		TargetRef:         member.Target,
		Candidate:         strings.Repeat("f", 40),
		DeclarationDigest: row.ProofPin.SHA256,
		PolicyDigest:      row.ProofStages.SHA256,
		ResolutionDigest:  "resolved",
		InputDigest:       "inputs",
		Task:              "T1",
		Slot:              new(uint32),
		TaskVersion:       1,
		Try:               1,
		WriterStep:        step.ID,
		Provisional:       true,
	}
	policy, err := row.ProofStages.Policy(row.ProofPin)
	if err != nil {
		t.Fatal(err)
	}
	bind := func(input proof.ActivationSpec) error {
		_, e := st.PrepareStage(ctx, auth, input, policy.Bindings[0])
		return e
	}
	if bind(spec) == nil {
		t.Fatal("retroactive credit")
	}
	source := "task-proof-v1:" + traceJSON(
		t,
		map[string]any{
			"step":    step.ID,
			"change":  row.ID,
			"task":    "T1",
			"gate":    "check",
			"stage":   writerGateStage,
			"base":    merge,
			"version": 1,
			"try":     1,
			"slot":    0,
		},
	)
	proofExec(t, st, "UPDATE steps SET gate_source=$1 WHERE id=$2", source, step.ID)
	bad := spec
	bad.AgreementBase = origin
	if bind(bad) == nil {
		t.Fatal("substituted agreement base")
	}
	return st, spec, bind
}

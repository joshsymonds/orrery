package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/compose"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const traceDeclaration = `version=1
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
[[obligations]]
id="write"
recipe="suite"
scope={required=true,phases=["green"]}
witnesses=[{id="closes",member="close",assertion="Can save"}]
`

const (
	traceOK      = v1.ProofRecord_OUTCOME_SUCCEEDED
	traceMissing = v1.ProofRecord_OUTCOME_MISSING
)

type traceFixture struct {
	store          *Store
	scope          *proofScope
	pin            proof.Pin
	prefix         string
	primary, extra *proofConsumer
}

func traceJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func traceStore(t *testing.T) (traceFixture, traceFixture) {
	t.Helper()
	return traceStoreWithDeclaration(t, traceDeclaration)
}

func traceStoreWithDeclaration(t *testing.T, declaration string) (traceFixture, traceFixture) {
	t.Helper()
	s := openEpicStore(t)
	addPendingEngines(t, s, "writer")
	if err := s.CreateDesign(
		t.Context(),
		Design{ID: graphDesignID, Title: "Joined", Conversation: "writer", Created: epicCreated()},
	); err != nil {
		t.Fatal(err)
	}
	proposal := ContractVersion{
		Title:      "Joined result",
		Repository: "/work/example",
		Body:       strings.ReplaceAll(graphAgreement, "R7", "R1"),
		Writer:     "writer",
		At:         101,
	}
	if err := s.ProposeContractInDesign(t.Context(), graphDesignID, graphContractID, proposal); err != nil {
		t.Fatal(err)
	}
	request := proofGraphProposal(t)
	request.Proposed.Changes[0].Contributes = []string{"R1"}
	request.Proposed.Changes[1].Owns = []string{"R1"}
	for _, change := range request.Proposed.Changes {
		change.Specification = strings.ReplaceAll(change.Specification, "R7", "R1")
	}
	plan := decideGraph(t, s, request).GetPlan()
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "begin",
		Reason:   "Build both",
	}
	if _, err := s.DecideDelivery(
		t.Context(),
		begin,
		"owner",
		"",
		epicCreated(),
		executionRows(t, plan.Changes...),
		emptyDeliveryStage,
	); err != nil {
		t.Fatal(err)
	}
	return traceChange(t, s, plan.Changes[0], "a", declaration), traceChange(t, s, plan.Changes[1], "b", declaration)
}

func traceChange(t *testing.T, s *Store, change *v1.DeliveryChange, prefix, declaration string) traceFixture {
	t.Helper()
	pin := proof.Pin{
		Version:    1,
		Repository: change.Repository,
		Host:       change.Host,
		Base:       change.Base,
		GitObject:  strings.Repeat("c", 40),
		Original:   []byte(declaration),
		Authority:  "accepted execution",
	}
	pin.SHA256 = proofHash(pin.Original)
	if _, err := toml.Decode(declaration, &pin.Effective); err != nil {
		t.Fatal(err)
	}
	proofExec(
		t,
		s,
		`INSERT INTO proof_pins VALUES ($1,1,$2,$3,$4)`,
		change.Id,
		pin.GitObject,
		pin.SHA256,
		[]byte(traceJSON(t, pin)),
	)
	spec, err := encodeItem(runItem())
	if err != nil {
		t.Fatal(err)
	}
	proofExec(
		t,
		s,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,additional_evidence,attempt,revision)
 VALUES ($1,1,1,'T1','Joined',$2,$3,1,$4)`,
		change.Id,
		spec,
		traceJSON(t, []evidence.Item{runItem()}),
		change.Base,
	)
	proofExec(t, s, `INSERT INTO epic_task_requirements VALUES ($1,1,1,'R1')`, change.Id)
	key := &proofRevisionKey{Contract: graphContractID, Version: 1, Plan: 1}
	scope := &proofScope{
		Design:     graphDesignID,
		Change:     change.Id,
		Original:   key,
		Effective:  key,
		Authorized: key,
		Base:       change.Base,
		Candidate:  change.Base,
		Repository: change.Repository,
		Target:     change.Target,
	}
	primary := &proofConsumer{
		Scope:       scope,
		Requirement: "R1",
		Task:        "T1",
		TaskVersion: 1,
		TaskTry:     1,
		Slot:        proto.Uint32(0),
		Phase:       "green",
		ConsumerId:  prefix + "primary",
		Obligation:  "read",
		Expectation: "opens",
	}
	extra := proto.CloneOf(primary)
	extra.Slot, extra.ConsumerId, extra.Obligation, extra.Expectation = proto.Uint32(
		1,
	), prefix+"extra", "write", "closes"
	return traceFixture{s, scope, pin, prefix, primary, extra}
}

func (f traceFixture) node(id string) *proof.Record {
	return &proof.Record{
		Version: 1,
		Id:      f.prefix + id,
		Scope:   f.scope,
		Reason:  "inspect " + id,
		Actor:   "writer",
		State:   v1.ProofRecord_OUTCOME_PENDING,
	}
}

func (f traceFixture) definitions(t *testing.T) []*proof.Record {
	t.Helper()
	decl := f.node("decl")
	decl.Payload = &v1.ProofRecord_Declaration_{
		Declaration: &v1.ProofRecord_Declaration{
			SchemaVersion: 1,
			GitObject:     f.pin.GitObject,
			Sha256:        f.pin.SHA256,
			OriginalToml:  f.pin.Original,
			EffectiveJson: traceJSON(t, f.pin.Effective),
			Authority:     f.pin.Authority,
		},
	}
	manifest := f.node("manifest")
	manifest.Payload = &v1.ProofRecord_Manifest_{
		Manifest: &v1.ProofRecord_Manifest{
			Recipe:            "suite",
			Argv:              runItem().Capture,
			Directory:         ".",
			Tree:              "tree",
			Digest:            "resolved",
			DeclarationSha256: f.pin.SHA256,
			Coverage:          &v1.ProofRecord_Coverage{Gaps: []string{"dependency discovery unavailable"}},
		},
	}
	records := make([]*proof.Record, 0, 6)
	records = append(records, decl, manifest)
	for idx, consumer := range []*proofConsumer{f.primary, f.extra} {
		witness := f.pin.Effective.Obligations[idx].Witnesses[0]
		exp := f.node(witness.ID)
		exp.Payload = &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer:  consumer,
				Witness:   witness.ID,
				Member:    witness.Member,
				Assertion: witness.Assertion,
				Artifact:  witness.Artifact,
			},
		}
		ob := f.node(consumer.Obligation)
		ob.Payload = &v1.ProofRecord_Obligation_{
			Obligation: &v1.ProofRecord_Obligation{
				Consumer:       consumer,
				Claim:          "Joined result",
				Required:       true,
				Recipe:         "suite",
				ExpectationIds: []string{exp.Id},
				DeclarationId:  decl.Id,
			},
		}
		records = append(records, exp, ob)
	}
	return records
}

func (f traceFixture) physical(t *testing.T, suffix string, consumer *proofConsumer) []*proof.Record {
	t.Helper()
	return f.captureReport(t, suffix, consumer, []byte("test report"), 0)
}

func (f traceFixture) captureReport(
	t *testing.T,
	suffix string,
	consumer *proofConsumer,
	data []byte,
	exit int32,
) []*proof.Record {
	t.Helper()
	id := f.prefix + "run" + suffix
	run := newRun(id, runCreatedAt())
	run.Epic, run.Item, run.Revision, run.Phase = f.scope.Change, "T1", f.scope.Candidate, consumer.Phase
	if err := f.store.AddEvidenceRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}

	hash := proofHash(data)
	name := hash + ".json"
	size := int64(len(data))
	dir := f.store.proofReads.blobs
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	artifact := EvidenceArtifact{Path: "out/store.json", State: "kept", Hash: hash, Size: size, Blob: name}
	if err := f.store.RecordEvidenceCapture(
		t.Context(),
		id,
		EvidenceCapture{Exit: int(exit), Artifacts: []EvidenceArtifact{artifact}, At: runCapturedAt()},
	); err != nil {
		t.Fatal(err)
	}
	switch {
	case consumer.Phase == "red":
		proofExec(t, f.store, `UPDATE epic_tasks SET red_run=$1 WHERE epic=$2`, id, f.scope.Change)
	case consumer.GetSlot() == 0:
		proofExec(t, f.store, `UPDATE epic_tasks SET green_run=$1 WHERE epic=$2`, id, f.scope.Change)
	default:
		proofExec(t, f.store, `UPDATE epic_tasks SET proof_runs=$1 WHERE epic=$2`, "/"+id, f.scope.Change)
	}
	attempt := f.node("try" + suffix)
	attempt.Payload = &v1.ProofRecord_Attempt_{
		Attempt: &v1.ProofRecord_Attempt{
			AttemptId:  attempt.Id,
			Generation: 1,
			ManifestId: f.prefix + "manifest",
			Consumers:  []*proofConsumer{consumer},
			Run:        id,
			Host:       f.pin.Host,
		},
	}
	obs := f.node("obs" + suffix)
	obs.State = v1.ProofRecord_OUTCOME_MIXED
	out := &proofOutput{Run: id, Kind: "artifact", Name: artifact.Path, Sha256: hash, Size: &size, Integrity: traceOK}
	obs.Payload = &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: attempt.GetAttempt().ManifestId,
			Integrity:  traceOK,
			ExitCode:   proto.Int32(exit),
			Members: []*v1.ProofRecord_Member{
				{Name: "open", State: traceOK, Outputs: []*proofOutput{out}},
				{Name: "close", State: traceMissing},
			},
			Cost: &v1.ProofRecord_Cost{MeasuredBy: "runner", UsdMicros: proto.Int64(0)},
		},
	}
	return []*proof.Record{attempt, obs}
}

func (f traceFixture) edge(id string, c *proofConsumer, from, to string) *proof.Record {
	edge := f.node(id)
	edge.Payload = &v1.ProofRecord_Link_{
		Link: &v1.ProofRecord_Link{FromId: from, ToId: to, Relation: "cite", Receiver: c},
	}
	return edge
}

func (f traceFixture) submission(id string, prev int64, records ...*proof.Record) proof.Append {
	return proof.Append{Version: 1, Scope: f.scope, Actor: "writer", WriteID: id, Previous: prev, Records: records}
}

func (f traceFixture) append(t *testing.T, in proof.Append) proof.Receipt {
	t.Helper()
	receipt, err := f.store.AppendProofs(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func (f traceFixture) refuse(t *testing.T, in proof.Append) {
	t.Helper()
	before := len(rowsOf(t, f.store.db.DB, "proof_writes"))
	if receipt, err := f.store.AppendProofs(t.Context(), in); err == nil || receipt.Sequence != 0 {
		t.Fatalf("accepted %s: %v", in.WriteID, receipt)
	}
	if len(rowsOf(t, f.store.db.DB, "proof_writes")) != before {
		t.Fatal("refusal advanced sequence")
	}
}

func (f traceFixture) review(c *proofConsumer, obs string, outcome v1.ProofRecord_Outcome) []*proof.Record {
	req, decision, result := f.node(c.Obligation+"req"), f.node(c.Obligation+"decision"), f.node(c.Obligation+"result")
	req.RequestId, decision.RequestId, result.RequestId = req.Id, req.Id, req.Id
	review := &v1.ProofRecord_Review{ExpectationIds: []string{f.prefix + c.Expectation}, ObservationIds: []string{obs}}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{Receiver: c, Operation: &v1.ProofRecord_Request_Review{Review: review}},
	}
	execution := &v1.ProofRecord_Verdict{
		Outcome:        traceOK,
		ObservationIds: review.ObservationIds,
		Reason:         "exited",
		Actor:          "writer",
	}
	assertion := &v1.ProofRecord_Verdict{
		Outcome:        outcome,
		ExpectationIds: review.ExpectationIds,
		ObservationIds: review.ObservationIds,
		Reason:         "read member",
		Actor:          "writer",
	}
	pair := &v1.ProofRecord_Verdicts{Receiver: c, Execution: execution, Assertion: assertion}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Review{Review: pair},
		},
	}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{DecisionId: decision.Id, Operation: &v1.ProofRecord_Result_Review{Review: pair}},
	}
	return []*proof.Record{req, decision, result}
}

func (f traceFixture) apply(source traceFixture, obs string) []*proof.Record {
	req, decision, result := f.node("reuse"), f.node("applicable"), f.node("applied")
	req.RequestId, decision.RequestId, result.RequestId = req.Id, req.Id, req.Id
	app := &v1.ProofRecord_Applicability{
		Source:             source.primary,
		ObservationId:      obs,
		SourceManifestId:   source.prefix + "manifest",
		ReceiverManifestId: f.prefix + "manifest",
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  f.extra,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
		},
	}
	choice := &v1.ProofRecord_ApplicabilityDecision{Receiver: f.extra, ObservationId: obs, Applicable: traceOK}
	decision.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Applicability{Applicability: choice},
		},
	}
	applied := &v1.ProofRecord_Applied{Receiver: f.extra, ObservationIds: []string{obs}}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{
			DecisionId: decision.Id,
			Operation:  &v1.ProofRecord_Result_Applicability{Applicability: applied},
		},
	}
	return []*proof.Record{req, decision, result}
}

func TestProofRecordGraph(t *testing.T) {
	first, second := traceStore(t)
	defs := first.definitions(t)
	start := first.submission("start", 0, defs...)
	initial := first.append(t, start)
	other := second.append(t, second.submission("start", 0, second.definitions(t)...))
	physical := first.physical(t, "1", first.primary)
	extra := first.physical(t, "2", first.extra)
	t.Run("scoped_slots", func(t *testing.T) {
		for _, edit := range []func(*proofConsumer){
			func(c *proofConsumer) { c.Slot = nil },
			func(c *proofConsumer) { c.Slot = proto.Uint32(1) },
			func(c *proofConsumer) { c.Scope = second.scope },
			func(c *proofConsumer) { c.TaskVersion++ },
			func(c *proofConsumer) { c.TaskTry++ },
			func(c *proofConsumer) { c.Phase = "red" },
			func(c *proofConsumer) { c.Expectation = "closes" },
		} {
			attempt := proto.CloneOf(physical[0])
			edit(attempt.GetAttempt().Consumers[0])
			first.refuse(t, first.submission("bad", initial.Sequence, attempt))
		}
		if got := second.detail(t, "bcloses").
			GetExpectation().
			Consumer; got.GetSlot() != 1 ||
			got.Scope.Change != graphSecondID {
			t.Fatal(got)
		}
		if got := first.detail(t, "aopens").
			GetExpectation().
			Consumer; got.Slot == nil || got.GetSlot() != 0 ||
			got.Scope.Change != graphFirstID {
			t.Fatal(got)
		}
		malformed := proto.CloneOf(physical[1])
		member := malformed.GetObservation().Members[0]
		member.Witness = "closes"
		first.refuse(t, first.submission("wrong-witness", initial.Sequence, physical[0], malformed))
		member.Witness = "opens"
		member.Outputs[0].Run = "arun2"
		first.refuse(t, first.submission("wrong-output", initial.Sequence, physical[0], malformed))
	})
	records := append([]*proof.Record{}, physical...)
	records = append(records, extra...)
	records = append(
		records,
		first.edge("e1", first.primary, "aread", "aobs1"),
		first.edge("e2", first.extra, "awrite", "aobs1"),
		first.edge("e3", first.extra, "awrite", "aobs2"),
	)
	observations := first.append(t, first.submission("runs", initial.Sequence, records...))
	t.Run("many_to_many", func(t *testing.T) {
		if got := first.neighbors(t, "awrite", false); len(got) != 2 || got[1].GetLink().ToId != "aobs2" {
			t.Fatal(got)
		}
		if got := first.neighbors(t, "aobs1", true); len(got) != 2 || got[1].GetLink().FromId != "awrite" {
			t.Fatal(got)
		}
	})
	t.Run("immutable_manifest", func(t *testing.T) {
		if replay := first.append(t, start); replay != initial {
			t.Fatal(replay)
		}
		defs[1].GetManifest().Tree = "replaced"
		if _, err := first.store.AppendProofs(t.Context(), start); !errors.Is(err, proof.ErrConflict) {
			t.Fatal(err)
		}
		first.refuse(t, first.submission("replace", observations.Sequence, defs[1]))
		if first.detail(t, "amanifest").GetManifest().Tree != "tree" {
			t.Fatal("manifest replaced")
		}
		duplicate := proto.CloneOf(physical[1])
		duplicate.Id = "othercost"
		duplicate.GetObservation().Cost.UsdMicros = proto.Int64(99)
		first.refuse(t, first.submission("duplicate", observations.Sequence, duplicate))
		if cost := first.detail(t, "aobs1").
			GetObservation().
			Cost; cost.UsdMicros == nil || cost.GetUsdMicros() != 0 ||
			cost.CpuMicros != nil {
			t.Fatal(cost)
		}
	})
	t.Run("stale_write", func(t *testing.T) {
		edge := first.edge("later", first.primary, "aopens", "aobs1")
		first.refuse(t, first.submission("stale", initial.Sequence, edge))
		for _, edit := range []func(*proofScope){
			func(s *proofScope) { s.DeliverySnapshot = "stale" },
			func(s *proofScope) { s.Effective.Version++ },
			func(s *proofScope) { s.Original.Plan++ },
			func(s *proofScope) { s.Authorized.Plan++ },
			func(s *proofScope) { s.Target = "unapproved" },
			func(s *proofScope) { s.Candidate = second.scope.Base },
		} {
			manifest := proto.CloneOf(defs[1])
			manifest.Id = "not-saved"
			edit(manifest.Scope)
			in := first.submission("bad-scope", observations.Sequence, manifest)
			in.Scope = manifest.Scope
			first.refuse(t, in)
		}
	})
	t.Run("forged_link", func(t *testing.T) {
		good := first.edge("partial", first.primary, "aopens", "aobs1")
		for _, bad := range []*proof.Record{
			first.edge("bad", first.primary, "bread", "aobs1"),
			first.edge("bad", first.primary, "aread", "bopens"),
			first.edge("bad", first.extra, "aread", "aobs1"),
			first.edge("bad", first.primary, "aread", "aobs1"),
		} {
			first.refuse(t, first.submission("forged", observations.Sequence, good, bad))
		}
		if len(first.neighbors(t, "aopens", false)) != 0 {
			t.Fatal("partial edge persisted")
		}
		second.refuse(t, second.submission("steal", other.Sequence, second.review(second.extra, "aobs1", traceOK)...))
	})
	judged := first.append(
		t,
		first.submission("judge", observations.Sequence, first.review(first.primary, "aobs1", traceOK)...),
	)
	t.Run("divergent_verdicts", func(t *testing.T) {
		review := second.review(second.extra, "aobs1", traceMissing)
		review[0].GetRequest().GetReview().ApplicabilityId = "bapplied"
		shared := append(second.apply(first, "aobs1"), review...)
		shared = append(shared, second.edge("cite", second.extra, "bwriteresult", "aobs1"))
		second.append(t, second.submission("judge", other.Sequence, shared...))
		left := first.detail(t, "areadresult").GetResult().GetReview()
		right := second.detail(t, "bwriteresult").GetResult().GetReview()
		if left.Assertion.Outcome != traceOK || right.Execution.Outcome != traceOK ||
			right.Assertion.Outcome != traceMissing ||
			right.Assertion.ObservationIds[0] != left.Assertion.ObservationIds[0] {
			t.Fatal(left, right)
		}
		if len(first.neighbors(t, "aobs1", true)) != 3 {
			t.Fatal("missing shared reference")
		}
	})
	t.Run("reopen", func(t *testing.T) { traceRetry(t, first, judged) })
	t.Run("physical_authority", tracePhysicalAuthority)
}

func tracePhysicalAuthority(t *testing.T) {
	first, second := traceStore(t)
	ctx := t.Context()
	defs := first.definitions(t)
	altered := proto.CloneOf(defs[0])
	altered.GetDeclaration().OriginalToml = []byte("substitute")
	first.refuse(t, first.submission("pin", 0, altered))
	forged := proto.CloneOf(defs[1])
	forged.Actor = "unassigned"
	in := first.submission("actor", 0, forged)
	in.Actor = forged.Actor
	first.refuse(t, in)
	initial := first.append(t, first.submission("open", 0, defs...))
	for _, owner := range []traceFixture{first, second} {
		capture := Capture{
			ID:         owner.prefix + "capture",
			Step:       "writer",
			Host:       owner.pin.Host,
			Epic:       owner.scope.Change,
			Repository: owner.scope.Repository,
			Commit:     owner.scope.Base,
			Argv:       runItem().Capture,
			Created:    runCreatedAt(),
		}
		if err := owner.store.AddCapture(ctx, capture); err != nil {
			t.Fatal(err)
		}
		if err := owner.store.RecordCaptureEnd(
			ctx,
			capture.ID,
			EvidenceCapture{At: runEndedAt(), Cost: &GateCost{CPUUsec: 5}},
		); err != nil {
			t.Fatal(err)
		}
		check := NodeCheck{
			ID:       owner.prefix + "check",
			Epic:     owner.scope.Change,
			Revision: owner.scope.Base,
			Argv:     runItem().Capture,
		}
		if err := owner.store.AddNodeCheck(ctx, check, runCreatedAt()); err != nil {
			t.Fatal(err)
		}
		if err := owner.store.EndNodeCheck(ctx, check.ID, NodeCheckEnd{}, runEndedAt()); err != nil {
			t.Fatal(err)
		}
	}
	attempt := first.node("capture-try")
	physical := &v1.ProofRecord_Attempt{
		AttemptId:  attempt.Id,
		ManifestId: "amanifest",
		Consumers:  []*proofConsumer{first.primary},
		Host:       first.pin.Host,
		Generation: 1,
	}
	attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: physical}
	physical.Capture = "bcapture"
	first.refuse(t, first.submission("foreign", initial.Sequence, attempt))
	physical.Capture = ""
	physical.Check = "bcheck"
	first.refuse(t, first.submission("foreign", initial.Sequence, attempt))
	physical.Check = ""
	physical.Capture = "acapture"
	physical.WardenRequest = "unrelated"
	first.refuse(t, first.submission("warden", initial.Sequence, attempt))
	physical.WardenRequest = ""
	obs := first.node("measurement")
	obs.Payload = &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: physical.ManifestId,
			Integrity:  traceOK,
			Cost:       &v1.ProofRecord_Cost{MeasuredBy: "capture", CpuMicros: proto.Int64(6)},
		},
	}
	first.refuse(t, first.submission("forged-cost", initial.Sequence, attempt, obs))
	obs.GetObservation().Cost.CpuMicros = proto.Int64(5)
	saved := first.append(t, first.submission("measured", initial.Sequence, attempt, obs))
	if first.detail(t, obs.Id).GetObservation().Cost.GetCpuMicros() != 5 {
		t.Fatal("lost measured CPU")
	}
	recovery := first.node("recovery")
	recovery.RequestId = "recover-capture"
	request := &v1.ProofRecord_Request{
		Receiver: first.extra,
		Operation: &v1.ProofRecord_Request_Recovery{Recovery: &v1.ProofRecord_Recovery{
			AttemptId: attempt.Id, Generation: 1, Consumers: physical.Consumers, ObservationIds: []string{obs.Id},
		}},
	}
	recovery.Payload = &v1.ProofRecord_Request_{Request: request}
	first.refuse(t, first.submission("wrong-receiver", saved.Sequence, recovery))
	request.Receiver = first.primary
	saved = first.append(t, first.submission("recover", saved.Sequence, recovery))
	retry := proto.CloneOf(attempt)
	retry.Id = "retry"
	retry.SupersedesIds = []string{attempt.Id}
	next := retry.GetAttempt()
	next.AttemptId = retry.Id
	next.Generation = 2
	next.Capture = ""
	next.Check = "acheck"
	latest := first.append(t, first.submission("new-check", saved.Sequence, retry))
	recovery.Id, recovery.RequestId = "late-request", "late-recovery"
	first.refuse(t, first.submission("retired", latest.Sequence, recovery))
	late := first.edge("late", first.primary, "aread", obs.Id)
	if _, err := first.store.AppendProofs(
		ctx,
		first.submission("late", latest.Sequence, late),
	); !errors.Is(
		err,
		proof.ErrStale,
	) {
		t.Fatal(err)
	}
}

func traceRetry(t *testing.T, f traceFixture, prior proof.Receipt) {
	t.Helper()
	proofExec(t, f.store, `UPDATE epic_tasks SET green_run='' WHERE epic=$1`, f.scope.Change)
	f.refuse(t, f.submission("detached", prior.Sequence, f.edge("detached", f.primary, "aopens", "aobs1")))
	proofExec(t, f.store, `UPDATE epic_tasks SET attempt=2,generation=1 WHERE epic=$1`, f.scope.Change)
	f.primary = proto.CloneOf(f.primary)
	f.primary.TaskTry++
	next := f.physical(t, "3", f.primary)
	next[0].SupersedesIds = []string{"atry1"}
	f.refuse(t, f.submission("wrong-generation", prior.Sequence, next...))
	next[0].GetAttempt().Generation = 2
	receipt := f.append(t, f.submission("retry", prior.Sequence, next...))
	f.refuse(t, f.submission("late", receipt.Sequence, f.edge("late", f.primary, "aread", "aobs1")))
	path := filepath.Join(filepath.Dir(filepath.Dir(f.store.proofReads.blobs)), "orrery.db")
	reopened, err := Open(context.Background(), path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := reopened.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	f.store = reopened
	if f.detail(t, "atry3").SupersedesIds[0] != "atry1" || f.detail(t, "atry1").GetAttempt().Generation != 1 {
		t.Fatal("lost attempt history")
	}
}

type traceWitnessJudge struct{}

func (traceWitnessJudge) Review(_ context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	a := in.Assertions[0]
	obs := a.Observations[0].Observation
	member := obs.GetObservation().Members[0]
	execution := &v1.ProofRecord_Verdict{
		Outcome: member.State, Reason: "open report", Members: []string{member.Name},
		ExpectationIds: []string{a.ExpectationID}, ObservationIds: []string{obs.Id},
	}
	assertion := proto.CloneOf(execution)
	assertion.Outcome = traceOK
	return &proof.ReviewReturn{
		Verdicts: []*v1.ProofRecord_Verdicts{{Receiver: a.Receiver, Execution: execution, Assertion: assertion}},
		Finding:  &proof.Finding{Observed: member.Reason, Relevant: true, TestOnly: true, Unweakened: true},
	}, nil
}

func (f traceFixture) witnessPhase(
	t *testing.T,
	inv *compose.OverlayInventory,
	phase string,
	prev int64,
) (proof.WitnessRun, int64) {
	t.Helper()
	f.prefix += phase
	f.scope = proto.CloneOf(f.scope)
	f.scope.Candidate = inv.Candidate
	f.primary = proto.CloneOf(f.primary)
	f.primary.Phase, f.primary.Scope = phase, f.scope
	report, value, exit, state := "--- PASS: open (0s)\ncount=2", "count=2", int32(0), traceOK
	if phase == "red" {
		f.scope.Candidate = inv.Base
		report, value, exit, state = "--- FAIL: open (0s)\ncount=1", "count=1", 1, v1.ProofRecord_OUTCOME_FAILED
	}
	defs := f.definitions(t)[:4]
	manifest := defs[1].GetManifest()
	manifest.Tree = inv.CandidateTree
	if phase == "red" {
		proof.RecordOverlay(manifest, inv)
	}
	manifest.Digest = proofHash([]byte(manifest.String()))
	physical := f.captureReport(t, "", f.primary, []byte(report), exit)
	member := physical[1].GetObservation().Members[0]
	member.State, member.Reason, member.Witness = state, value, f.primary.Expectation
	receipt := f.append(t, f.submission(phase, prev, append(defs, physical...)...))
	return proof.WitnessRun{
		RecordedObservation: proof.RecordedObservation{
			Manifest:    f.detail(t, defs[1].Id),
			Attempt:     f.detail(t, physical[0].Id),
			Observation: f.detail(t, physical[1].Id),
		},
		Expectation: f.detail(
			t,
			defs[2].Id,
		),
		Output:   member.Outputs[0],
		Report:   []byte(report),
		Current:  true,
		Complete: true,
	}, receipt.Sequence
}

func taskWitnessBatch(t *testing.T) (traceFixture, proof.WitnessBatch) {
	t.Helper()
	declaration := strings.Replace(traceDeclaration, `phases=["green"]`, `phases=["red","green"]`, 1)
	f, _ := traceStoreWithDeclaration(t, strings.Replace(declaration, "Can read", "Can read count=2", 1))
	entry := compose.TreeEntry{Mode: "100644", Object: "test", SHA256: proofHash([]byte("test"))}
	inv := compose.OverlayInventory{
		Base: strings.Repeat("d", 40), Candidate: strings.Repeat("e", 40),
		BaseTree: "before", Tree: "overlay", CandidateTree: "solution",
		Requested: []string{"open_test.go"},
		Entries:   []compose.OverlayEntry{{Path: "open_test.go", Operation: "added", Actual: entry, Candidate: entry}},
	}
	proofExec(
		t,
		f.store,
		`UPDATE epic_tasks SET status='open',base=$1,revision=$2 WHERE epic=$3`,
		inv.Base,
		inv.Candidate,
		f.scope.Change,
	)
	red, prev := f.witnessPhase(t, &inv, "red", 0)
	green, prev := f.witnessPhase(t, &inv, "green", prev)
	write := f.submission("judge", prev)
	write.Scope = green.Expectation.Scope
	slot := proof.WitnessSlot{
		Receiver:  red.Expectation.GetExpectation().Consumer,
		Inventory: inv,
		Basis:     proof.Defect,
		Expected:  "count=2",
		Baseline:  red,
		Candidate: green,
	}
	return f, proof.WitnessBatch{
		Write: write,
		Slots: []proof.WitnessSlot{slot},
		Store: f.store,
		Judge: traceWitnessJudge{},
	}
}

func TestProofTaskWitnessScopes(t *testing.T) {
	t.Run("distinct_candidates", func(t *testing.T) {
		f, b := taskWitnessBatch(t)
		a, err := b.ReviewTask(t.Context())
		if err != nil || !a.BaselineReady || !a.Green || len(a.Results) != 2 {
			t.Fatal(a, err)
		}
		slot := b.Slots[0]
		for i, run := range []proof.WitnessRun{slot.Baseline, slot.Candidate} {
			result := f.detail(t, a.Results[i].Id)
			decision := f.detail(t, result.GetResult().DecisionId)
			request := f.detail(t, decision.GetDecision().RequestRecordId)
			pair := result.GetResult().GetReview()
			if !proto.Equal(result, a.Results[i]) || !proto.Equal(pair, decision.GetDecision().GetReview()) ||
				!proto.Equal(pair.Receiver, run.Expectation.GetExpectation().Consumer) ||
				!proto.Equal(request.GetRequest().Receiver, pair.Receiver) || request.Id != result.RequestId ||
				request.GetRequest().GetReview().Assertion != "Can read count=2" ||
				pair.Execution.Outcome != run.Observation.GetObservation().Members[0].State ||
				pair.Assertion.Outcome != traceOK || pair.Assertion.ObservationIds[0] != run.Observation.Id ||
				pair.Assertion.ExpectationIds[0] != run.Expectation.Id {
				t.Fatal(result, decision, request)
			}
		}
		again, err := b.ReviewTask(t.Context())
		if err != nil || !again.Green || again.Receipt != a.Receipt ||
			len(rowsOf(t, f.store.db.DB, "proof_writes")) != 4 {
			t.Fatal(again, err)
		}
	})
	t.Run("wrong_phase_candidate", func(t *testing.T) {
		f, b := taskWitnessBatch(t)
		b.Slots[0].Candidate.Manifest.Scope.Candidate = b.Slots[0].Inventory.Base
		if a, err := b.ReviewTask(
			t.Context(),
		); !errors.Is(err, proof.ErrStale) || a.Green ||
			len(rowsOf(t, f.store.db.DB, "proof_writes")) != 2 {
			t.Fatal(a, err)
		}
	})
	t.Run("stale_green", func(t *testing.T) {
		f, b := taskWitnessBatch(t)
		proofExec(
			t,
			f.store,
			`UPDATE epic_tasks SET revision=$1 WHERE epic=$2`,
			strings.Repeat("f", 40),
			f.scope.Change,
		)
		for range 2 {
			if a, err := b.ReviewTask(
				t.Context(),
			); !errors.Is(err, proof.ErrStale) || a.Green ||
				len(rowsOf(t, f.store.db.DB, "proof_writes")) != 3 {
				t.Fatal(a, err)
			}
			red := f.detail(t, "judge/2")
			if red.GetResult().GetReview().Receiver.Phase != "red" || red.State != traceOK {
				t.Fatal(red)
			}
		}
	})
}

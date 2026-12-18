package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// witnessSolutionTOML declares one obligation measured in both phases, so one stage policy can bind the pre-fix
// witness (red, at the task's base) and the candidate (green, at the solution) of the same task and slot. The recipe
// runs the task's own capture, so a run of the task's item is a measurement of the recipe.
const witnessSolutionTOML = `version = 1
[[recipes]]
id = "suite"
argv = ["go", "test", "./internal/store/"]
directory = "."
members = [{id="docs",selector="manual",artifacts=["out/store.json"]}]
[[obligations]]
id = "manual"
recipe = "suite"
scope = {required=true,phases=["red","green"]}
witnesses = [{id="links",member="docs",assertion="All links work",artifact="out/store.json"}]
`

type witnessSolutionDeclaration struct{}

func (witnessSolutionDeclaration) ReadProofBlob(
	context.Context,
	string, string, string, string,
) (string, []byte, bool, error) {
	return strings.Repeat("c", 40), []byte(witnessSolutionTOML), true, nil
}

// solutionFixture is T1 on try 2 at its live green unit, with its red run at the base linked and a kept report for it
// in the blob store. The witness spec is the pre-fix witness of the unit the runner gives this try and slot.
type solutionFixture struct {
	trace    traceFixture // the witness's scope: the task's base checkout
	auth     proof.RunAuthority
	witness  proof.ActivationSpec
	bindings map[string]proof.StageBinding
	unit     ChangeTask // the task as the runner sees it, for unit ids
	solution string
	red      string
	blob     string // path of the red run's kept report
}

func newSolutionFixture(t *testing.T, slot uint32) solutionFixture {
	t.Helper()
	ctx := t.Context()
	st := graphStore(t)
	plan := decideGraph(t, st, graphProposal()).Plan
	rows := executionRows(t, plan.Changes...)
	row := &rows[0]
	decl, err := proof.Resolve(ctx, witnessSolutionDeclaration{},
		proof.ResolveRequest{Repository: row.Repository, Host: row.Host, Base: row.Base, Authority: "reviewed"})
	if err != nil {
		t.Fatal(err)
	}
	stages := []byte("version=1\n" +
		"[[bindings]]\nstage='" + witnessStage + "'\nscope={required=true,phases=['red']}\n" +
		"[[bindings]]\nstage='" + candidateStage + "'\nscope={required=true,phases=['green']}\n")
	pin, err := proof.PinStages(decl, "stage-object", stages)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := pin.Policy(decl)
	if err != nil {
		t.Fatal(err)
	}
	row.ProofPin, row.ProofStages = decl, pin
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "reviewed",
	}
	if _, err = st.DecideDelivery(ctx, begin, "owner", "", epicCreated(), rows, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	item, err := encodeItem(runItem())
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, st,
		`INSERT INTO epic_tasks(epic,seq,turn,title,deliverable,evidence,additional_evidence,attempt,revision)
 VALUES ($1,1,1,'T1','Joined',$2,$3,1,$4)`,
		row.ID, item, traceJSON(t, []evidence.Item{runItem()}), row.Base)
	fx := solutionFixture{solution: strings.Repeat("5", 40), bindings: map[string]proof.StageBinding{}}
	for _, b := range policy.Bindings {
		fx.bindings[b.Stage] = b
	}
	proofExec(t, st, `UPDATE epic_tasks SET status='open',stage='green',attempt=2,rerun=0,generation=0,
 base=$1,revision=$2,green_run='',proof_pos=$3 WHERE epic=$4`, row.Base, fx.solution, int64(slot), row.ID)
	// R7 is linked before any run is recorded, so delivery ownership of every run below includes it.
	proofExec(t, st, "INSERT INTO epic_task_contributes VALUES ($1,1,1,'R7')", row.ID)
	rev := &proofRevisionKey{Contract: graphContractID, Version: 1, Plan: 1}
	fx.trace = traceFixture{store: st, pin: *decl, scope: &proofScope{
		Original: rev, Effective: rev, Authorized: rev, Design: graphDesignID, Change: row.ID, Base: row.Base,
		Candidate: row.Base, Repository: row.Repository, Target: plan.Changes[0].Target,
	}}
	fx.auth = proof.RunAuthority{Access: (&traceAccess{}).access()}
	fx.auth.Access.Principal.ID = "writer"
	fx.red, fx.blob = fx.keepRed(t)
	fx.unit = ChangeTask{
		Seq: 1, Evidence: runItem(), AdditionalEvidence: []evidence.Item{runItem()},
		Build: TaskBuild{ProofPos: int64(slot), RedRun: fx.red},
	}
	r := proof.AgreementRevision{Contract: graphContractID, Version: 1, Plan: 1}
	digest := proofHash([]byte(traceJSON(t, runItem())))
	fx.witness = proof.ActivationSpec{
		Actor: "writer", Authority: decl.Authority, Host: decl.Host, Repository: row.Repository,
		Design: graphDesignID, Change: row.ID, Original: r, Effective: r, Authorized: r,
		AgreementBase: row.Base, ExecutionBase: row.Base, TargetRef: plan.Changes[0].Target,
		Candidate: row.Base, Solution: fx.solution,
		DeclarationDigest: decl.SHA256, PolicyDigest: pin.SHA256, ResolutionDigest: "resolved",
		InputDigest: "inputs", Task: "T1", Slot: proto.Uint32(slot), TaskVersion: 1, Try: 2,
		TaskStage: witnessStage, Requirement: "R7", EvidenceDigest: digest,
		EvidenceRun: fx.greenRun(0), ClaimBasis: proof.Direct,
	}
	fx.witness.Claim = &proof.ClaimExpectation{
		ItemDigest: digest, Conclusion: runItem().Conclusion, Assertion: "All links work",
	}
	return fx
}

// keepRed records the red run of try 2 at the base with a kept report in the blob store, judges it and links it, as
// Decide does after judgment. It returns the run's id and the report's path.
func (fx solutionFixture) keepRed(t *testing.T) (red, blob string) {
	t.Helper()
	ctx := t.Context()
	st, change := fx.trace.store, fx.trace.scope.Change
	planned := ChangeTask{Seq: 1, Evidence: runItem()}
	red = planned.ProofRunID(planned.UnitScope(change), evidence.PhaseRed, 2, 0)
	fx.record(t, red, evidence.PhaseRed, fx.trace.scope.Base)
	report := []byte("--- PASS: TestLinks\nAll links work")
	hash, size := proofHash(report), int64(len(report))
	dir := st.proofReads.blobs
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	blob = filepath.Join(dir, hash+".json")
	if err := os.WriteFile(blob, report, 0o600); err != nil {
		t.Fatal(err)
	}
	artifact := EvidenceArtifact{Path: "out/store.json", State: "kept", Hash: hash, Size: size, Blob: hash + ".json"}
	capture := EvidenceCapture{Artifacts: []EvidenceArtifact{artifact}, At: runCapturedAt()}
	if err := st.RecordEvidenceCapture(ctx, red, capture); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordEvidenceVerdict(ctx, red, runVerdict()); err != nil {
		t.Fatal(err)
	}
	proofExec(t, st, "UPDATE epic_tasks SET red_run=$1 WHERE epic=$2", red, change)
	return red, blob
}

// greenRun is the id the runner gives T1's green unit on try 2 at the fixture's slot and rerun, as build.RunID does.
func (fx solutionFixture) greenRun(rerun int64) string {
	return fx.unit.ProofRunID(fx.unit.UnitScope(fx.trace.scope.Change), evidence.PhaseGreen, 2, rerun)
}

// record stores a run of T1 the way the runner starts one.
func (fx solutionFixture) record(t *testing.T, id, phase, revision string) {
	t.Helper()
	run := EvidenceRun{ID: id, Epic: fx.trace.scope.Change, Item: "T1", Revision: revision, Phase: phase,
		Spec: runItem(), Created: epicCreated(), Source: evidence.SourceCaptured}
	if err := fx.trace.store.AddEvidenceRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
}

// green records a run of T1 at the solution, captures it with exit and judges it with verdict, ending it.
func (fx solutionFixture) green(t *testing.T, id string, exit int, verdict EvidenceVerdict) {
	t.Helper()
	fx.record(t, id, evidence.PhaseGreen, fx.solution)
	capture := runCapture()
	capture.Exit = exit
	if err := fx.trace.store.RecordEvidenceCapture(t.Context(), id, capture); err != nil {
		t.Fatal(err)
	}
	if err := fx.trace.store.RecordEvidenceVerdict(t.Context(), id, verdict); err != nil {
		t.Fatal(err)
	}
}

func (fx solutionFixture) prepare(t *testing.T, spec proof.ActivationSpec) (proof.StageKey, error) {
	t.Helper()
	return fx.trace.store.PrepareStage(t.Context(), fx.auth, spec, fx.bindings[spec.TaskStage])
}

// candidate is the candidate receiver of the same unit that RequireSolution registers after the witness.
func (fx solutionFixture) candidate(witness string) proof.ActivationSpec {
	spec := fx.witness
	spec.TaskStage, spec.Candidate, spec.Solution, spec.Witness = candidateStage, fx.solution, "", witness
	return spec
}

// candidateTrace writes records in the candidate's scope: the solution checkout.
func (fx solutionFixture) candidateTrace() traceFixture {
	c := fx.trace
	c.prefix = "c"
	c.scope = proto.CloneOf(fx.trace.scope)
	c.scope.Candidate = fx.solution
	return c
}

func (fx solutionFixture) receiver(scope *proofScope, key proof.StageKey, phase string) *proofConsumer {
	return &proofConsumer{
		Scope: scope, Task: "T1", TaskVersion: 1, TaskTry: 2, Slot: proto.Uint32(*fx.witness.Slot),
		Requirement: "R7", Obligation: "manual", Expectation: "links", Phase: phase, ConsumerId: key.Key(),
	}
}

// manifest is a resolved measurement of the recipe with every input class inventoried.
func (fx solutionFixture) manifest(t *testing.T, record *proof.Record) *proof.Record {
	t.Helper()
	input := []*v1.ProofRecord_Input{{Name: "inventory", Identity: "v1", Provenance: "fixture", State: traceOK,
		Sha256: proofHash([]byte("inventory"))}}
	m := &v1.ProofRecord_Manifest{Recipe: "suite", Argv: runItem().Capture, Directory: ".", Tree: "tree"}
	m.DeclarationSha256 = fx.trace.pin.SHA256
	m.Coverage = &v1.ProofRecord_Coverage{Kind: "member", Basis: "suite selection", Members: []string{"docs"}}
	m.Dependencies, m.SelectionBases, m.Sources, m.Config = input, input, input, input
	m.Toolchain, m.Environment, m.External = input, input, input
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Digest = digest
	record.Payload = &v1.ProofRecord_Manifest_{Manifest: m}
	return record
}

// settle measures the witness receiver on the linked red run, whose observation cites the kept report, files the
// strict applicability and review through the witness stage, and settles the receiver through RecordProofReceiver.
// It returns the witness identity RequireTaskProof reads from the inspected rows, and the last proof write.
func (fx solutionFixture) settle(t *testing.T, key proof.StageKey) (string, int64) {
	t.Helper()
	ctx := t.Context()
	st := fx.trace.store
	w := fx.trace
	w.prefix = "w"
	c := fx.receiver(w.scope, key, evidence.PhaseRed)
	decl := w.node("decl")
	decl.Payload = &v1.ProofRecord_Declaration_{Declaration: &v1.ProofRecord_Declaration{
		SchemaVersion: 1, GitObject: w.pin.GitObject, Sha256: w.pin.SHA256, OriginalToml: w.pin.Original,
		EffectiveJson: traceJSON(t, w.pin.Effective), Authority: w.pin.Authority,
	}}
	manifest := fx.manifest(t, w.node("manifest"))
	exp := w.node(c.Expectation)
	exp.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
		Consumer: c, Witness: "links", Member: "docs", Assertion: "All links work", Artifact: "out/store.json",
	}}
	ob := w.node("ob")
	ob.Payload = &v1.ProofRecord_Obligation_{Obligation: &v1.ProofRecord_Obligation{
		Consumer: c, Claim: "Joined result", Required: true, Recipe: "suite", DeclarationId: decl.Id,
		ExpectationIds: []string{exp.Id},
	}}
	attempt := w.node("try")
	attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: &v1.ProofRecord_Attempt{
		AttemptId: attempt.Id, Generation: 1, ManifestId: manifest.Id, Consumers: []*proofConsumer{c},
		Run: fx.red, Host: w.pin.Host,
	}}
	data, err := os.ReadFile(fx.blob)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(len(data))
	out := &proofOutput{Run: fx.red, Kind: "artifact", Name: "out/store.json", Sha256: proofHash(data), Size: &size,
		Integrity: traceOK}
	member := &v1.ProofRecord_Member{Name: "docs", State: traceOK, Witness: "links", Outputs: []*proofOutput{out}}
	ran := &v1.ProofRecord_Coverage{Kind: "member", Basis: "suite selection", Members: []string{"docs"}}
	cost := &v1.ProofRecord_Cost{MeasuredBy: "runner", UsdMicros: proto.Int64(0)}
	obs := w.node("obs")
	obs.Payload = &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{
		AttemptId: attempt.Id, ManifestId: manifest.Id, Integrity: traceOK, ExitCode: proto.Int32(0),
		Members: []*v1.ProofRecord_Member{member}, Coverage: ran, Cost: cost,
	}}
	measured, err := st.AppendStageProofs(ctx, fx.auth, key, w.submission("measure", 0,
		decl, manifest, exp, ob, attempt, obs))
	if err != nil {
		t.Fatal("measure witness:", err)
	}
	coverage := &v1.ProofRecord_Coverage{Kind: "member", Basis: "the witness member ran on this attempt",
		Members: []string{"docs"}}
	req, choice, applied := w.node("apply"), w.node("applicable"), w.node("applied")
	req.RequestId, choice.RequestId, applied.RequestId = req.Id, req.Id, req.Id
	required := &v1.ProofRecord_Coverage{Kind: "member", Basis: "All links work", Members: []string{"docs"}}
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: c, Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
			Source: c, ObservationId: obs.Id, SourceManifestId: manifest.Id, ReceiverManifestId: manifest.Id,
			Required: required,
		}},
	}}
	choice.Payload = &v1.ProofRecord_Decision_{Decision: &v1.ProofRecord_Decision{
		RequestRecordId: req.Id, Operation: &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver: c, ObservationId: obs.Id, Applicable: traceOK, Coverage: coverage,
			},
		},
	}}
	applied.Payload = &v1.ProofRecord_Result_{Result: &v1.ProofRecord_Result{
		DecisionId: choice.Id, Operation: &v1.ProofRecord_Result_Applicability{Applicability: &v1.ProofRecord_Applied{
			Receiver: c, ObservationIds: []string{obs.Id}, Coverage: coverage,
		}},
	}}
	review := w.review(c, obs.Id, traceOK)
	review[0].GetRequest().GetReview().ApplicabilityId = applied.Id
	judged, err := st.AppendStageProofs(ctx, fx.auth, key, w.submission("judge", measured.Sequence,
		append([]*proof.Record{req, choice, applied}, review...)...))
	if err != nil {
		t.Fatal("judge witness:", err)
	}
	settler := fx.auth
	settler.Access.Stage = key
	if err = st.RecordProofReceiver(ctx, settler, proof.StageProgress{
		Key: key, Obligation: "manual", Disposition: proof.Settled, RequestID: review[0].Id,
		DecisionID: review[1].Id, ApplicationID: applied.Id, VerdictID: review[2].Id,
	}); err != nil {
		t.Fatal("settle witness:", err)
	}
	rows, err := st.InspectDelivery(ctx, fx.auth, key.Activation)
	if err != nil {
		t.Fatal("inspect witness:", err)
	}
	return proof.WitnessIdentity(key, rows), judged.Sequence
}

func (fx solutionFixture) taskLinks(t *testing.T) (green, additional string) {
	t.Helper()
	if err := fx.trace.store.read.QueryRowContext(t.Context(),
		"SELECT green_run,proof_runs FROM epic_tasks WHERE epic=$1 AND seq=1", fx.trace.scope.Change).
		Scan(&green, &additional); err != nil {
		t.Fatal(err)
	}
	return green, additional
}

func wantStale(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, proof.ErrStale) {
		t.Fatalf("%s: got %v, want %v", what, err, proof.ErrStale)
	}
}

// TestCandidateCitesUnlinkedGreenThroughSettledWitness follows RequireSolution's order before Decide links the green
// run: the pre-fix witness of the unit is registered and settled through the stage APIs, the candidate is registered
// with that witness's identity, through solutionWitness and verifyWitness, and an attempt of the candidate stage cites
// the unit's run, through runOwner. A candidate naming an unsettled or substituted witness, an attempt citing another
// run, and an attempt after the task has left the unit are refused as stale.
func TestCandidateCitesUnlinkedGreenThroughSettledWitness(t *testing.T) {
	ctx := t.Context()
	fx := newSolutionFixture(t, 0)
	st := fx.trace.store
	unit := fx.witness.EvidenceRun
	fx.green(t, unit, 0, runVerdict())
	wkey, err := fx.prepare(t, fx.witness)
	if err != nil {
		t.Fatal("pre-fix witness of the unlinked unit:", err)
	}
	_, err = fx.prepare(t, fx.candidate(proof.WitnessIdentity(wkey, nil)))
	wantStale(t, "candidate before its witness settled", err)
	identity, last := fx.settle(t, wkey)
	stage, _, _ := strings.Cut(identity, "/")
	_, err = fx.prepare(t, fx.candidate(stage+"/"+strings.Repeat("0", 64)))
	wantStale(t, "candidate naming a substituted witness", err)
	ckey, err := fx.prepare(t, fx.candidate(identity))
	if err != nil {
		t.Fatal("candidate with the settled witness:", err)
	}

	c := fx.candidateTrace()
	receiver := fx.receiver(c.scope, ckey, evidence.PhaseGreen)
	cite := func(id, run string) *proof.Record {
		attempt := c.node(id)
		attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: &v1.ProofRecord_Attempt{
			AttemptId: attempt.Id, Generation: 1, ManifestId: c.prefix + "manifest",
			Consumers: []*proofConsumer{receiver}, Run: run, Host: c.pin.Host,
		}}
		return attempt
	}
	manifest := fx.manifest(t, c.node("manifest"))
	rerun := fx.greenRun(1)
	fx.green(t, rerun, 0, runVerdict())
	substitute := c.submission("substitute", last, manifest, cite("rerun", rerun))
	_, err = st.AppendStageProofs(ctx, fx.auth, ckey, substitute)
	wantStale(t, "candidate attempt citing a rerun of the unit", err)
	measure := c.submission("measure", last, manifest, cite("try", unit))
	receipt, err := st.AppendStageProofs(ctx, fx.auth, ckey, measure)
	if err != nil {
		t.Fatal("candidate attempt citing the unlinked unit:", err)
	}
	if green, _ := fx.taskLinks(t); green != "" {
		t.Fatalf("green link moved to %s before judgment", green)
	}

	proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", fx.witness.Change)
	_, err = st.AppendStageProofs(ctx, fx.auth, ckey, c.submission("late", receipt.Sequence, cite("late", unit)))
	wantStale(t, "candidate attempt after the task left the unit", err)
}

// TestRecoverableCandidateReadsSettledWitness: startup recovery of a candidate-stage reservation rechecks the settled
// pre-fix witness, whose observation cites a kept report. The sweep returns the reservation while the report is
// readable. Once the report is gone the sweep fails as unavailable instead of returning an empty list, while a
// candidate whose task has left the unit is skipped as stale.
func TestRecoverableCandidateReadsSettledWitness(t *testing.T) {
	ctx := t.Context()
	fx := newSolutionFixture(t, 0)
	st := fx.trace.store
	fx.green(t, fx.witness.EvidenceRun, 0, runVerdict())
	wkey, err := fx.prepare(t, fx.witness)
	if err != nil {
		t.Fatal(err)
	}
	identity, last := fx.settle(t, wkey)
	ckey, err := fx.prepare(t, fx.candidate(identity))
	if err != nil {
		t.Fatal("candidate with the settled witness:", err)
	}

	c := fx.candidateTrace()
	receiver := fx.receiver(c.scope, ckey, evidence.PhaseGreen)
	manifest := fx.manifest(t, c.node("manifest"))
	m := manifest.GetManifest()
	ex := &v1.ProofRecord_Execution{
		ManifestId: manifest.Id, Consumers: []*proofConsumer{receiver}, Members: []string{"docs"}, Generation: 1,
	}
	request := c.node("request")
	request.RequestId = request.Id
	request.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: receiver, Operation: &v1.ProofRecord_Request_Execution{Execution: ex},
	}}
	auth := fx.auth
	auth.Access.Stage, auth.Isolation = ckey, c.scope.Repository
	event := proof.RunEvent{Authority: auth, Write: c.submission("reserve", last, manifest, request)}
	set := proof.MemberSet{RequestID: request.Id, Execution: ex, Inputs: proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: receiver, Requested: m}, Actual: m}}
	runs := &ProofRunStore{Ledger: st}
	if res, reserveErr := runs.ReserveOrJoin(ctx, event, set); reserveErr != nil || !res.Created {
		t.Fatalf("candidate reservation %+v: %v", res, reserveErr)
	}

	works, err := runs.Recoverable(ctx, auth)
	if err != nil {
		t.Fatal("recover candidate with a readable witness report:", err)
	}
	if len(works) != 1 || len(works[0].Owners) != 1 || !proto.Equal(works[0].Owners[0].Receiver, receiver) {
		t.Fatalf("recovered %v, want the candidate reservation owned by its receiver", works)
	}

	if err = os.Remove(fx.blob); err != nil {
		t.Fatal(err)
	}
	works, err = runs.Recoverable(ctx, auth)
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("recover with the witness report gone: %v, %v; want %v", works, err, proof.ErrUnavailable)
	}

	proofExec(t, st, "UPDATE epic_tasks SET stage='implement' WHERE epic=$1", fx.witness.Change)
	if works, err = runs.Recoverable(ctx, auth); err != nil || len(works) != 0 {
		t.Fatalf("stale candidate recovered %v, %v; want it skipped", works, err)
	}
}

// TestUnlinkedGreenAdditionalSlot: at an additional slot the runner's unit is anchored to the primary red run, so the
// store accepts that exact unit before Decide links it, and refuses the primary unit in its place and the additional
// unit from the primary slot.
func TestUnlinkedGreenAdditionalSlot(t *testing.T) {
	fx := newSolutionFixture(t, 1)
	unit := fx.witness.EvidenceRun
	fx.green(t, unit, 0, runVerdict())
	primary := ChangeTask{Seq: 1, Evidence: runItem()}
	primaryUnit := primary.ProofRunID(primary.UnitScope(fx.witness.Change), evidence.PhaseGreen, 2, 0)
	if primaryUnit == unit {
		t.Fatal("primary and additional units share an id")
	}
	fx.green(t, primaryUnit, 0, runVerdict())

	bad := fx.witness
	bad.EvidenceRun = primaryUnit
	_, err := fx.prepare(t, bad)
	wantStale(t, "primary unit at the additional slot", err)
	bad = fx.witness
	bad.Slot = proto.Uint32(0)
	_, err = fx.prepare(t, bad)
	wantStale(t, "additional unit at the primary slot", err)

	key, err := fx.prepare(t, fx.witness)
	if err != nil {
		t.Fatal("pre-fix witness of the unlinked additional unit:", err)
	}
	if _, err = fx.trace.store.InspectDelivery(t.Context(), fx.auth, key.Activation); err != nil {
		t.Fatal("inspect pre-fix witness:", err)
	}
	if green, additional := fx.taskLinks(t); green != "" || additional != "" {
		t.Fatalf("links moved to %q and %q before judgment", green, additional)
	}
}

// TestUnlinkedGreenFailedRun: the store accepts the exact ended unit whatever its outcome, as the linked path does, and
// leaves filtering a failed green to the engine. A failed rerun of the unit is still not the unit.
func TestUnlinkedGreenFailedRun(t *testing.T) {
	fx := newSolutionFixture(t, 0)
	failed := EvidenceVerdict{Verdict: "fails", Reason: "A link is broken", Passed: false, At: runEndedAt()}
	unit := fx.witness.EvidenceRun
	fx.green(t, unit, 1, failed)
	rerun := fx.greenRun(1)
	fx.green(t, rerun, 1, failed)

	bad := fx.witness
	bad.EvidenceRun = rerun
	_, err := fx.prepare(t, bad)
	wantStale(t, "failed rerun of the unit", err)

	key, err := fx.prepare(t, fx.witness)
	if err != nil {
		t.Fatal("pre-fix witness of the failed, unlinked unit:", err)
	}
	if _, err = fx.trace.store.InspectDelivery(t.Context(), fx.auth, key.Activation); err != nil {
		t.Fatal("inspect pre-fix witness:", err)
	}
	if green, _ := fx.taskLinks(t); green != "" {
		t.Fatalf("green link moved to %s before judgment", green)
	}
}

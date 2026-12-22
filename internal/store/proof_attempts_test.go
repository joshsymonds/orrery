package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	attemptPhase = "check-changed"
	attemptTip   = "composition"
)

// attemptPins declares one ordinary check that every composition and release boundary owes.
type attemptPins struct{}

func (attemptPins) ReadProofBlob(context.Context, string, string, string, string) (string, []byte, bool, error) {
	const data = `version = 1
[[recipes]]
id = "lint"
argv = ["./lint"]
directory = "."
members = [{id="docs",selector="manual"}]
[[obligations]]
id = "manual"
recipe = "lint"
scope = {required=true,phases=["check-changed"]}
witnesses = [{id="links",member="docs",assertion="All links work"}]
`
	return strings.Repeat("c", 40), []byte(data), true, nil
}

// changeAttempts runs successive node attempts of one Change at one candidate, on the real ledger.
type changeAttempts struct {
	f        traceFixture
	auth     proof.RunAuthority
	spec     proof.ActivationSpec
	bindings map[string]proof.StageBinding
	runs     *ProofRunStore
	// count numbers node attempts and receivers their registrations.
	count, receivers int
}

func newChangeAttempts(t *testing.T) *changeAttempts {
	t.Helper()
	f, auth, spec, first := phaseStageFixture(
		t, integrateKind, attemptPhase, attemptPins{}, TakeMainKind, releaseKind,
	)
	spec.Task, spec.Slot, spec.TaskVersion, spec.Try = "", nil, 0, 0
	spec.Provisional, spec.Candidate = true, attemptTip
	f.scope.Candidate = attemptTip
	if err := f.store.RecordRelease(t.Context(), spec.Change, ReleaseRun{
		Part: ReleasePartCandidate, Attempt: 1, Passed: true, Start: spec.ExecutionBase, Head: attemptTip,
		Evidence: "0 origin target\n{}", At: epicCreated(),
	}); err != nil {
		t.Fatal(err)
	}
	a := &changeAttempts{f: f, auth: auth, spec: spec, runs: &ProofRunStore{Ledger: f.store},
		bindings: map[string]proof.StageBinding{}}
	for _, stage := range []string{integrateKind, TakeMainKind, releaseKind} {
		b := first
		b.Stage = stage
		a.bindings[stage] = b
	}
	return a
}

// nodeAttempt is one registered receiver with its own measured inventory.
type nodeAttempt struct {
	*changeAttempts
	f        traceFixture
	auth     proof.RunAuthority
	key      proof.StageKey
	receiver *proofConsumer
	manifest *v1.ProofRecord_Manifest
}

// start replaces the running node with the next attempt of stage, as a retry does. tree is what its inventory measures.
func (a *changeAttempts) start(t *testing.T, stage, tree string) *nodeAttempt {
	t.Helper()
	a.count++
	a.spec.Node, a.spec.Attempt, a.spec.Generation = "M1/"+stage, int64(a.count), int64(a.count)
	spec := a.spec
	proofExec(t, a.f.store, "UPDATE epic_node_runs SET state='passed' WHERE epic=$1", spec.Change)
	proofExec(t, a.f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt,round,mark,revision)
 VALUES ($1,$2,$3,$4,$4,'running',$5,0,$5,$6)
 ON CONFLICT(epic,path) DO UPDATE SET id=excluded.id,state='running',attempt=excluded.attempt,mark=excluded.mark`,
		spec.Change, spec.Node, fmt.Sprintf("run-%d", a.count), stage, spec.Attempt, spec.Candidate)
	return a.register(t, stage, tree)
}

// register prepares a receiver on the running node and files its inventory. A later release step registers again on
// the same node.
func (a *changeAttempts) register(t *testing.T, stage, tree string) *nodeAttempt {
	t.Helper()
	ctx := t.Context()
	a.receivers++
	n := &nodeAttempt{changeAttempts: a, f: a.f, auth: a.auth}
	n.f.prefix = fmt.Sprintf("n%d-", a.receivers)
	spec := a.spec
	if stage == releaseKind {
		runs, err := readReleaseRuns(ctx, sqlcgen.New(a.f.store.read), spec.Change)
		if err != nil {
			t.Fatal(err)
		}
		selection, err := ReleaseProofSelection(runs, spec.Attempt, spec.Candidate)
		if err != nil {
			t.Fatal("release selection:", err)
		}
		spec.InputDigest = selection.Digest
	}
	key, err := a.f.store.PrepareStage(ctx, a.auth, spec, a.bindings[stage])
	if err != nil {
		t.Fatal("prepare attempt:", err)
	}
	n.key, n.auth.Access.Stage, n.auth.Isolation = key, key, spec.Repository
	n.receiver = &proofConsumer{
		Scope: a.f.scope, Slot: new(uint32), Obligation: "manual", Expectation: "links", Phase: attemptPhase,
		ConsumerId: key.Key(),
	}
	n.manifest = n.measured(t, tree)
	n.file(t, "inventory", n.inventory(t)...)
	return n
}

// measured seals the physical inputs apart from this receiver's own review, as the project reporter does.
func (n *nodeAttempt) measured(t *testing.T, tree string) *v1.ProofRecord_Manifest {
	t.Helper()
	input := func(name, identity string) *v1.ProofRecord_Input {
		return &v1.ProofRecord_Input{
			Name: name, Identity: identity, Provenance: "fixture", State: traceOK,
			Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(identity))),
		}
	}
	list := []*v1.ProofRecord_Input{input("inventory", "v1")}
	m := &v1.ProofRecord_Manifest{
		Recipe: "lint", Argv: []string{"./lint"}, Directory: ".", Tree: tree, DeclarationSha256: n.f.pin.SHA256,
		Coverage:     &v1.ProofRecord_Coverage{Kind: attemptPhase, Basis: "base", Members: []string{"docs"}},
		Dependencies: list, SelectionBases: list, Sources: list, Toolchain: list, Environment: list, External: list,
		Config: []*v1.ProofRecord_Input{
			input(proof.PeerPhaseSeal, attemptPhase),
			input(proof.MeasurementSeal, proofHash([]byte("physical"))),
			input(proof.ReceiverSeal, proofHash([]byte(n.key.Key()))),
		},
	}
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	m.Digest = digest
	return m
}

func (n *nodeAttempt) inputs(t *testing.T) proof.ResolvedInputs {
	t.Helper()
	requested := &v1.ProofRecord_Manifest{
		Recipe: "lint", Argv: []string{"./lint"}, Directory: ".", DeclarationSha256: n.f.pin.SHA256,
		Coverage: &v1.ProofRecord_Coverage{Kind: attemptPhase, Basis: "base"},
	}
	digest, err := proof.ManifestDigest(requested)
	if err != nil {
		t.Fatal(err)
	}
	requested.Digest = digest
	return proof.ResolvedInputs{
		InputRequest: proof.InputRequest{Receiver: n.receiver, Requested: requested}, Actual: n.manifest,
	}
}

func (n *nodeAttempt) inventory(t *testing.T) []*proof.Record {
	t.Helper()
	decl, manifest, exp, ob := n.f.node("decl"), n.f.node("manifest"), n.f.node("links"), n.f.node("ob")
	decl.Payload = &v1.ProofRecord_Declaration_{Declaration: &v1.ProofRecord_Declaration{
		SchemaVersion: 1, GitObject: n.f.pin.GitObject, Sha256: n.f.pin.SHA256, OriginalToml: n.f.pin.Original,
		EffectiveJson: traceJSON(t, n.f.pin.Effective), Authority: n.f.pin.Authority,
	}}
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: n.manifest}
	exp.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
		Consumer: n.receiver, Witness: "links", Member: "docs", Assertion: "All links work",
	}}
	ob.Payload = &v1.ProofRecord_Obligation_{Obligation: &v1.ProofRecord_Obligation{
		Consumer: n.receiver, Required: true, Recipe: "lint", DeclarationId: decl.Id, ExpectationIds: []string{exp.Id},
	}}
	return []*proof.Record{decl, manifest, exp, ob}
}

func (n *nodeAttempt) submission(t *testing.T, id string, records ...*proof.Record) proof.Append {
	t.Helper()
	var seq int64
	if err := n.f.store.read.QueryRowContext(t.Context(),
		"SELECT COALESCE(max(seq),0) FROM proof_writes WHERE change_id=$1", n.f.scope.Change).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	return n.f.submission(n.f.prefix+id, seq, records...)
}

func (n *nodeAttempt) file(t *testing.T, id string, records ...*proof.Record) {
	t.Helper()
	if _, err := n.f.store.AppendStageProofs(t.Context(), n.auth, n.key, n.submission(t, id, records...)); err != nil {
		t.Fatalf("file %s: %v", id, err)
	}
}

// measure runs the check once and completes its physical run. It returns the retained observation.
func (n *nodeAttempt) measure(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	req := n.f.node("execute")
	req.RequestId = req.Id
	ex := &v1.ProofRecord_Execution{
		ManifestId: n.f.prefix + "manifest", Consumers: []*proofConsumer{n.receiver}, Members: []string{"docs"},
		Generation: 1,
	}
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: n.receiver, Operation: &v1.ProofRecord_Request_Execution{Execution: ex},
	}}
	event := proof.RunEvent{Authority: n.auth, Write: n.submission(t, "reserve", req)}
	res, err := n.runs.ReserveOrJoin(ctx, event, proof.MemberSet{RequestID: req.Id, Execution: ex, Inputs: n.inputs(t)})
	if err != nil || !res.Created {
		t.Fatalf("reserve %+v: %v", res, err)
	}
	report := []byte("no lint findings")
	size, hash := int64(len(report)), proofHash(report)
	if err = os.MkdirAll(n.f.store.proofReads.blobs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(n.f.store.proofReads.blobs, hash+".log"), report, 0o600); err != nil {
		t.Fatal(err)
	}
	capture := Capture{
		ID: n.f.prefix + "capture", Epic: n.f.scope.Change, Repository: n.f.scope.Repository,
		Commit: n.f.scope.Candidate, Host: n.f.pin.Host, Runner: "local", Argv: n.manifest.Argv, Limit: 60,
		Created: runCreatedAt(), Started: runCreatedAt(), Holder: "holder", Grant: "held",
	}
	run := EvidenceRun{ID: res.Work.WardenRequest, Phase: attemptPhase}
	if err = n.f.store.BindProofPlacement(ctx, res.Work.Fence, nil, []byte("placement"), capture, run); err != nil {
		t.Fatal("place:", err)
	}
	if err = n.f.store.KeepProofCapture(ctx, res.Work.Fence, []byte("placement"), capture.ID, run.ID,
		EvidenceCapture{LogHash: hash, LogBytes: size, At: runCapturedAt()}); err != nil {
		t.Fatal("capture:", err)
	}
	attempt, obs := n.f.node("capture"), n.f.node("obs")
	attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: &v1.ProofRecord_Attempt{
		AttemptId: attempt.Id, Generation: res.Work.Generation, ManifestId: ex.ManifestId, Run: run.ID,
		Capture: capture.ID, Host: capture.Host, Consumers: ex.Consumers,
	}}
	event.Fence = res.Work.Fence
	event.Write = n.submission(t, "start", attempt)
	if err = n.runs.Start(ctx, event, attempt.GetAttempt()); err != nil {
		t.Fatal("start:", err)
	}
	out := &proofOutput{Run: run.ID, Kind: "log", Sha256: hash, Size: &size, Integrity: traceOK}
	obs.State = traceOK
	obs.Payload = &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{
		AttemptId: attempt.Id, ManifestId: ex.ManifestId, Integrity: traceOK, ExitCode: new(int32),
		Coverage: &v1.ProofRecord_Coverage{Kind: "reported", Basis: attempt.Id, Members: ex.Members},
		Members: []*v1.ProofRecord_Member{{
			Name: "docs", Witness: "links", State: traceOK, Outputs: []*proofOutput{out},
		}},
		Outputs: []*proofOutput{out},
	}}
	event.Write = n.submission(t, "retain", obs)
	if err = n.runs.Retain(ctx, event, obs.Id, obs.GetObservation()); err != nil {
		t.Fatal("retain:", err)
	}
	f := runFixture{traceFixture: n.f, runs: n.runs, event: event, set: proof.MemberSet{RequestID: req.Id}}
	complete, done := f.finish(t, []*proof.Record{attempt, obs})
	complete.Write.WriteID = n.f.prefix + "complete"
	if err = n.runs.Complete(ctx, complete, done); err != nil {
		t.Fatal("complete:", err)
	}
	return obs.Id
}

// settle files this receiver's own applicability and review of an observation that source measured.
func (n *nodeAttempt) settle(t *testing.T, source *nodeAttempt, obs string, outcome v1.ProofRecord_Outcome) error {
	t.Helper()
	ctx := t.Context()
	app := &v1.ProofRecord_Applicability{
		Source: source.receiver, ObservationId: obs, SourceManifestId: source.f.prefix + "manifest",
		ReceiverManifestId: n.f.prefix + "manifest",
		Required:           &v1.ProofRecord_Coverage{Basis: "All links work", Members: []string{"docs"}},
	}
	req, choice, applied := n.f.node("apply"), n.f.node("applicable"), n.f.node("applied")
	req.RequestId, choice.RequestId, applied.RequestId = req.Id, req.Id, req.Id
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: n.receiver, Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
	}}
	chain, err := n.f.store.ApplicationEvidence(ctx, n.auth.Access, n.submission(t, "read"), req)
	if err != nil {
		return err
	}
	coverage := &v1.ProofRecord_Coverage{Basis: "the same sealed measurement", Members: []string{"docs"}}
	choice.Payload = &v1.ProofRecord_Decision_{Decision: &v1.ProofRecord_Decision{
		RequestRecordId: req.Id, Operation: &v1.ProofRecord_Decision_Applicability{
			Applicability: &v1.ProofRecord_ApplicabilityDecision{
				Receiver: n.receiver, ObservationId: obs, Applicable: traceOK, Coverage: coverage,
				Differences: chain.Differences(),
			},
		},
	}}
	applied.Payload = &v1.ProofRecord_Result_{Result: &v1.ProofRecord_Result{
		DecisionId: choice.Id, Operation: &v1.ProofRecord_Result_Applicability{Applicability: &v1.ProofRecord_Applied{
			Receiver: n.receiver, ObservationIds: []string{obs}, Coverage: coverage,
		}},
	}}
	review := n.f.review(n.receiver, obs, outcome)
	review[0].GetRequest().GetReview().ApplicabilityId = applied.Id
	records := append([]*proof.Record{req, choice, applied}, review...)
	if _, err = n.f.store.AppendStageProofs(ctx, n.auth, n.key, n.submission(t, "judge", records...)); err != nil {
		return err
	}
	return n.f.store.RecordProofReceiver(ctx, n.auth, proof.StageProgress{
		Key: n.key, Obligation: "manual", Disposition: proof.Settled, RequestID: review[0].Id,
		DecisionID: review[1].Id, ApplicationID: applied.Id, VerdictID: review[2].Id,
	})
}

// prove measures and settles one attempt on its own observation.
func (n *nodeAttempt) prove(t *testing.T, outcome v1.ProofRecord_Outcome) string {
	t.Helper()
	obs := n.measure(t)
	if err := n.settle(t, n, obs, outcome); err != nil {
		t.Fatal("settle own observation:", err)
	}
	return obs
}

// offered lists the observations the ledger offers this receiver for its check.
func (n *nodeAttempt) offered(t *testing.T) []string {
	t.Helper()
	offers, err := n.f.store.StagePriors(
		t.Context(), n.auth, map[string]proof.ResolvedInputs{"manual": n.inputs(t)}, nil, nil,
	)
	if err != nil {
		t.Fatal("priors:", err)
	}
	ids := make([]string, 0, len(offers.ByObligation["manual"]))
	for _, prior := range offers.ByObligation["manual"] {
		ids = append(ids, prior.Observation.Id)
	}
	return ids
}

func (n *nodeAttempt) wantOffer(t *testing.T, want ...string) {
	t.Helper()
	if got := n.offered(t); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("offered %q, want %q", got, want)
	}
}

// A retry at the same candidate is a new receiver. It can cite the physical check its Change already completed, and it
// still files its own applicability and review.
func TestEarlierAttemptChecksAreOffered(t *testing.T) {
	t.Parallel()
	for _, stages := range [][2]string{
		{integrateKind, integrateKind},
		{TakeMainKind, TakeMainKind},
		{TakeMainKind, integrateKind},
		{releaseKind, releaseKind},
	} {
		t.Run(stages[0]+" to "+stages[1], func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			a := newChangeAttempts(t)
			first := a.start(t, stages[0], "tree")
			obs := first.prove(t, traceOK)
			second := a.start(t, stages[1], "tree")
			second.wantOffer(t, obs)
			if err := second.settle(t, first, obs, traceOK); err != nil {
				t.Fatal("settle borrowed observation:", err)
			}
			rows, err := a.f.store.InspectDelivery(ctx, second.auth, second.key.Activation)
			if err != nil || len(rows) != 1 || !rows[0].Resolved() || rows[0].ApplicationID != "n2-applied" {
				t.Fatalf("retry has no settlement of its own: %+v, %v", rows, err)
			}
			// The third attempt cites the producer, never the second attempt's reuse of it.
			third := a.start(t, stages[1], "tree")
			third.wantOffer(t, obs)
			if err = third.settle(t, second, obs, traceOK); err == nil {
				t.Fatal("a borrowed review became a physical source")
			}
			if err = third.settle(t, first, obs, traceOK); err != nil {
				t.Fatal("settle a second borrow:", err)
			}
			if err = a.f.store.InvalidateStage(ctx, first.auth, first.key.Activation, "withdrawn"); err != nil {
				t.Fatal(err)
			}
			if _, err = a.f.store.InspectDelivery(
				ctx,
				third.auth,
				third.key.Activation,
			); !errors.Is(
				err,
				ErrStalePeerSource,
			) {
				t.Fatalf("withdrawn source kept its credit: %v", err)
			}
			if err = a.f.store.ReopenWithdrawnChecks(ctx, third.auth); err != nil {
				t.Fatal("reopen:", err)
			}
			rows, err = a.f.store.InspectDelivery(ctx, third.auth, third.key.Activation)
			if err != nil || len(rows) != 1 || rows[0].Disposition != proof.Outstanding {
				t.Fatalf("withdrawn check is not outstanding: %+v, %v", rows, err)
			}
			third.wantOffer(t)
		})
	}
}

// Every refusal leaves the retry to measure for itself.
func TestEarlierAttemptChecksAreWithheld(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*testing.T, *changeAttempts) *nodeAttempt{
		"changed tree": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").prove(t, traceOK)
			return a.start(t, releaseKind, "other tree")
		},
		"withdrawn attempt": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			first := a.start(t, releaseKind, "tree")
			first.prove(t, traceOK)
			if err := a.f.store.InvalidateStage(t.Context(), first.auth, first.key.Activation, "withdrawn"); err != nil {
				t.Fatal(err)
			}
			return a.start(t, releaseKind, "tree")
		},
		"unreviewed measurement": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").measure(t)
			return a.start(t, releaseKind, "tree")
		},
		"failed review": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").prove(t, v1.ProofRecord_OUTCOME_FAILED)
			return a.start(t, releaseKind, "tree")
		},
		"later failure": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").prove(t, traceOK)
			a.start(t, releaseKind, "tree").prove(t, v1.ProofRecord_OUTCOME_FAILED)
			return a.start(t, releaseKind, "tree")
		},
		"later unresolved": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, integrateKind, "tree").prove(t, traceOK)
			second := a.start(t, integrateKind, "tree")
			if err := a.f.store.CompleteStage(t.Context(), second.auth, proof.StageProgress{
				Key: second.key, Obligation: "manual", Revision: 1, Disposition: proof.Outstanding,
				Explanation: "the report was incomplete",
			}); err != nil {
				t.Fatal(err)
			}
			return a.start(t, integrateKind, "tree")
		},
		// The project maps composition checks to each other, never to publication.
		"unmapped boundary": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, integrateKind, "tree").prove(t, traceOK)
			return a.start(t, releaseKind, "tree")
		},
		"independent sample": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").prove(t, traceOK)
			n := a.start(t, releaseKind, "tree")
			n.auth.Independent = true
			return n
		},
		"unsealed inputs": func(t *testing.T, a *changeAttempts) *nodeAttempt {
			t.Helper()
			a.start(t, releaseKind, "tree").prove(t, traceOK)
			n := a.start(t, releaseKind, "tree")
			n.manifest = proto.CloneOf(n.manifest)
			n.manifest.Config = n.manifest.Config[1:]
			digest, err := proof.ManifestDigest(n.manifest)
			if err != nil {
				t.Fatal(err)
			}
			n.manifest.Digest = digest
			return n
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			prepare(t, newChangeAttempts(t)).wantOffer(t)
		})
	}
}

// The next publication step carries a borrowed receipt only while the attempt that measured it still stands.
func TestReleaseStepCarriesBorrowedCheck(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := newChangeAttempts(t)
	first := a.start(t, releaseKind, "tree")
	obs := first.prove(t, traceOK)
	if err := a.start(t, releaseKind, "tree").settle(t, first, obs, traceOK); err != nil {
		t.Fatal(err)
	}
	if err := a.f.store.RecordRelease(ctx, a.spec.Change, ReleaseRun{
		Part: ReleasePartStep, Position: 1, Attempt: a.spec.Attempt, Passed: true, Start: attemptTip, Head: attemptTip,
		At: epicCreated(),
	}); err != nil {
		t.Fatal(err)
	}
	next := a.register(t, releaseKind, "tree")
	sources, err := a.f.store.ReleaseSources(ctx, next.auth, next.key)
	if err != nil || len(sources) != 1 || sources[0].Progress.ApplicationID != "n2-applied" {
		t.Fatalf("next step lost the borrowed receipt: %+v, %v", sources, err)
	}
	if err = a.f.store.InvalidateStage(ctx, first.auth, first.key.Activation, "withdrawn"); err != nil {
		t.Fatal(err)
	}
	if sources, err = a.f.store.ReleaseSources(ctx, next.auth, next.key); err != nil || len(sources) != 0 {
		t.Fatalf("withdrawn source reached the next step: %+v, %v", sources, err)
	}
}

// A newer success after a failure is current evidence again.
func TestLatestAttemptCheckIsOffered(t *testing.T) {
	t.Parallel()
	a := newChangeAttempts(t)
	a.start(t, releaseKind, "tree").prove(t, v1.ProofRecord_OUTCOME_FAILED)
	obs := a.start(t, releaseKind, "tree").prove(t, traceOK)
	a.start(t, releaseKind, "tree").wantOffer(t, obs)
}

// A selection can wait on the model while another check finishes. A stored
// citation must not let a later receiver silently choose the old pass.
func TestEarlierAttemptCannotOutliveContradiction(t *testing.T) {
	t.Parallel()
	a := newChangeAttempts(t)
	first := a.start(t, releaseKind, "tree")
	obs := first.prove(t, traceOK)
	a.start(t, releaseKind, "tree").prove(t, v1.ProofRecord_OUTCOME_FAILED)
	latest := a.start(t, releaseKind, "tree")
	latest.wantOffer(t)
	if err := latest.settle(t, first, obs, traceOK); !errors.Is(err, ErrStalePeerSource) {
		t.Fatalf("applied an obsolete pass after a newer failure: %v", err)
	}
}

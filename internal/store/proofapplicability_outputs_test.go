package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// manyOutputs records one green capture of n kept artifacts and the attempt and observation that cite all of them.
// It is captureReport with n outputs in place of one, for the primary consumer's green slot.
func manyOutputs(t *testing.T, f traceFixture, suffix string, consumer *proofConsumer, n int) []*proof.Record {
	t.Helper()
	id := f.prefix + "run" + suffix
	run := newRun(id, runCreatedAt())
	run.Epic, run.Item, run.Revision, run.Phase = f.scope.Change, "T1", f.scope.Candidate, consumer.Phase
	dir := f.store.proofReads.blobs
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	artifacts := make([]EvidenceArtifact, 0, n)
	outputs := make([]*proofOutput, 0, n)
	run.Spec.Artifacts = nil
	for i := range n {
		data := []byte(fmt.Sprintf("report %d", i))
		hash, size := proofHash(data), int64(len(data))
		name := hash + ".json"
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		// The declared witness reads out/store.json, so the first output keeps that name.
		path := "out/store.json"
		if i > 0 {
			path = fmt.Sprintf("out/store-%d.json", i)
		}
		run.Spec.Artifacts = append(run.Spec.Artifacts, path)
		artifacts = append(artifacts, EvidenceArtifact{Path: path, State: "kept", Hash: hash, Size: size, Blob: name})
		outputs = append(outputs, &proofOutput{
			Run: id, Kind: "artifact", Name: path, Sha256: hash, Size: proto.Int64(size), Integrity: traceOK,
		})
	}
	// The task's evidence is the run's spec: a green run is accepted only when the task holds the item it ran.
	spec, err := encodeItem(run.Spec)
	if err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store, `UPDATE epic_tasks SET evidence=$1,additional_evidence=$2 WHERE epic=$3`,
		spec, traceJSON(t, []evidence.Item{run.Spec}), f.scope.Change)
	if err := f.store.AddEvidenceRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordEvidenceCapture(
		t.Context(),
		id,
		EvidenceCapture{Artifacts: artifacts, At: runCapturedAt()},
	); err != nil {
		t.Fatal(err)
	}
	proofExec(t, f.store, `UPDATE epic_tasks SET green_run=$1 WHERE epic=$2`, id, f.scope.Change)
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
	obs.Payload = &v1.ProofRecord_Observation_{
		Observation: &v1.ProofRecord_Observation{
			AttemptId:  attempt.Id,
			ManifestId: attempt.GetAttempt().ManifestId,
			Integrity:  traceOK,
			ExitCode:   proto.Int32(0),
			Members: []*v1.ProofRecord_Member{
				{Name: "open", State: traceOK, Outputs: outputs},
				{Name: "close", State: traceMissing},
			},
			Cost: &v1.ProofRecord_Cost{MeasuredBy: "runner", UsdMicros: proto.Int64(0)},
		},
	}
	return []*proof.Record{attempt, obs}
}

// manyOutputFixture is applicationFixture with an observation that cites n outputs of its run.
func manyOutputFixture(t *testing.T, n int) (traceFixture, proof.Append) {
	t.Helper()
	f, _ := traceStore(t)
	rows := resolvedDefinitions(t, f, false)
	physical := manyOutputs(t, f, "historical", f.primary, n)
	obs := physical[1].GetObservation()
	if got := len(observationOutputs(obs)); got != n {
		t.Fatalf("observation cites %d outputs, want %d", got, n)
	}
	obs.Members[0].Witness = "opens"
	obs.Coverage = rows[1].GetManifest().Coverage
	previous := f.append(t, f.submission("source", 0, append(rows, physical...)...))
	r := f
	r.scope = proto.CloneOf(f.scope)
	r.scope.Candidate = strings.Repeat("e", 40)
	r.prefix = "next"
	r.primary = proto.CloneOf(f.primary)
	r.primary.Scope = r.scope
	r.primary.TaskTry++
	r.extra = r.primary
	proofExec(
		t,
		f.store,
		"UPDATE epic_tasks SET attempt=2,revision=$1,green_run='' WHERE epic=$2",
		r.scope.Candidate,
		f.scope.Change,
	)
	previous = r.append(t, r.submission("receiver", previous.Sequence, resolvedDefinitions(t, r, false)...))
	chain := r.apply(f, physical[1].Id)
	required := &v1.ProofRecord_Coverage{Kind: "member", Basis: "Can read", Members: []string{"open"}}
	chain[0].GetRequest().GetApplicability().Required = required
	return r, r.submission("reuse", previous.Sequence, chain...)
}

// readCounter counts the statements a write runs, by sqlc name.
type readCounter struct{ queries []string }

func (*readCounter) Read(Call) {}
func (c *readCounter) Statement(_ context.Context, query string) error {
	c.queries = append(c.queries, query)
	return nil
}
func (*readCounter) Commit(context.Context, Call) error { return nil }

// evidenceReads counts the evidence run and artifact reads a write ran.
func (c *readCounter) evidenceReads() int {
	reads := 0
	for _, query := range c.queries {
		if query == "GetEvidenceRun" || query == "ListEvidenceArtifacts" {
			reads++
		}
	}
	return reads
}

// A write that verifies an observation reads its evidence run once for the observation, not once per output.
func TestProofApplicationVerifyReadsAreBounded(t *testing.T) {
	reads := func(n int) int {
		t.Helper()
		f, in := manyOutputFixture(t, n)
		prepareApplication(t, f, in)
		counter := new(readCounter)
		f.store.observer = counter
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), new(traceAccess).access(), in); err != nil {
			t.Fatalf("%d outputs: %v", n, err)
		}
		return counter.evidenceReads()
	}
	one, many := reads(1), reads(24)
	t.Logf("evidence reads in the write: %d for 1 output, %d for 24", one, many)
	if one == 0 {
		t.Fatal("the counter saw no evidence reads in the write")
	}
	if many != one {
		t.Fatalf("evidence reads grow with outputs: %d for 1 output, %d for 24", one, many)
	}
}

// outputPolicy records the output each authorization names, so a test can see that every output was checked.
type outputPolicy struct {
	traceAccess
	names []string
}

func (p *outputPolicy) AuthorizeProof(
	ctx context.Context,
	principal proof.Principal,
	scope *proofScope,
	out *proofOutput,
) error {
	if out != nil {
		p.names = append(p.names, out.Name)
	}
	return p.traceAccess.AuthorizeProof(ctx, principal, scope, out)
}

// Every output of a verified observation is authorized by name, and a tampered output fails the whole verification.
func TestProofApplicationChecksEveryOutput(t *testing.T) {
	f, in := manyOutputFixture(t, 6)
	e := prepareApplication(t, f, in)
	policy := new(outputPolicy)
	access := proof.Access{Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: policy}
	if _, err := f.store.ApplicationEvidence(t.Context(), access, in, in.Records[0]); err != nil {
		t.Fatal(err)
	}
	for _, out := range observationOutputs(e.Observation.GetObservation()) {
		if !slices.Contains(policy.names, out.Name) {
			t.Fatalf("output %s never authorized: %v", out.Name, policy.names)
		}
	}
	tampered := proofHash([]byte("report 5")) + ".json"
	if err := os.WriteFile(filepath.Join(f.store.proofReads.blobs, tampered), []byte("REPORTX 5"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ApplicationEvidence(
		t.Context(),
		new(traceAccess).access(),
		in,
		in.Records[0],
	); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("tampered last output accepted: %v", err)
	}
}

// A repeated output names one run, kind and name. The first copy is the one linkedOutput returns, and a copy whose
// digest differs from it is refused rather than verified against the first.
func TestLinkedOutputDuplicates(t *testing.T) {
	first := &proofOutput{Run: "r", Kind: "artifact", Name: "a.json", Sha256: "abc", Size: proto.Int64(3),
		Integrity: v1.ProofRecord_OUTCOME_SUCCEEDED}
	same := proto.CloneOf(first)
	other := proto.CloneOf(first)
	other.Sha256 = "def"
	obs := &v1.ProofRecord_Observation{
		Integrity: v1.ProofRecord_OUTCOME_SUCCEEDED,
		Outputs:   []*proofOutput{first, same},
	}
	if got, err := linkedOutput(obs, same); err != nil || got != first {
		t.Fatalf("identical duplicate: got %p %v, want first %p", got, err, first)
	}
	obs.Outputs = []*proofOutput{first, other}
	if _, err := linkedOutput(obs, other); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("differing duplicate accepted: %v", err)
	}
	// Verification links through the index of the observation's outputs. It must refuse the same copy.
	index := indexOutputs(observationOutputs(obs))
	if got, err := index.linked(obs, first); err != nil || got != first {
		t.Fatalf("indexed first copy: got %p %v, want %p", got, err, first)
	}
	if _, err := index.linked(obs, other); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatalf("indexed differing duplicate accepted: %v", err)
	}
}

// askPolicy is traceAccess that counts the output questions a write asks it, and those asked without the write's
// transaction. A policy consulted from a write must read through the writer, or it waits for a reader connection.
type askPolicy struct {
	traceAccess
	store   *Store
	outputs int
	unbound int
}

func (p *askPolicy) AuthorizeProof(
	ctx context.Context,
	principal proof.Principal,
	scope *proofScope,
	out *proofOutput,
) error {
	if out != nil {
		p.outputs++
	}
	if p.store.proofTx(ctx) == nil {
		p.unbound++
	}
	return p.traceAccess.AuthorizeProof(ctx, principal, scope, out)
}

// scopePolicy is askPolicy for a policy whose answer ignores the output, which the write may ask once for the scope.
type scopePolicy struct {
	askPolicy
	scopes int
}

func (p *scopePolicy) AuthorizeProofScope(ctx context.Context, principal proof.Principal, scope *proofScope) error {
	p.scopes++
	if p.store.proofTx(ctx) == nil {
		p.unbound++
	}
	return p.traceAccess.AuthorizeProof(ctx, principal, scope, nil)
}

// A write that verifies an observation asks a policy that ignores outputs about the observation's scope a fixed number of
// times, however many outputs it cites. Each output is still checked for its content.
func TestProofApplicationVerifyAuthorizesScopeOnce(t *testing.T) {
	asked := func(n int) *scopePolicy {
		t.Helper()
		f, in := manyOutputFixture(t, n)
		prepareApplication(t, f, in)
		policy := &scopePolicy{askPolicy: askPolicy{store: f.store}}
		access := proof.Access{Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: policy}
		if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); err != nil {
			t.Fatalf("%d outputs: %v", n, err)
		}
		return policy
	}
	one, many := asked(1), asked(24)
	t.Logf("scope questions in the write: %d for 1 output, %d for 24", one.scopes, many.scopes)
	if one.scopes == 0 || many.scopes != one.scopes {
		t.Fatalf(
			"scope asked %d times for 1 output and %d for 24, want the same nonzero count",
			one.scopes,
			many.scopes,
		)
	}
	if many.outputs != 0 {
		t.Fatalf("policy ignoring outputs was asked %d output questions for 24 outputs", many.outputs)
	}
	if one.unbound+many.unbound != 0 {
		t.Fatalf("policy asked outside the write's transaction: %d for 1 output, %d for 24", one.unbound, many.unbound)
	}
}

// Every output question a write verifies is asked through the write's transaction.
func TestProofApplicationVerifyBindsWriter(t *testing.T) {
	f, in := manyOutputFixture(t, 6)
	prepareApplication(t, f, in)
	policy := &askPolicy{store: f.store}
	access := proof.Access{Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: policy}
	if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); err != nil {
		t.Fatal(err)
	}
	if policy.outputs < 6 {
		t.Fatalf("outputs authorized: %d, want at least 6", policy.outputs)
	}
	if policy.unbound != 0 {
		t.Fatalf("%d authorizations ran outside the write's transaction", policy.unbound)
	}
}

// A strict application, its decision, result and review all refer to the
// same request, under one write fence. A later transaction has new authority.
func TestProofApplicationOncePerWrite(t *testing.T) {
	f, in := applicationFixture(t, false)
	e := prepareApplication(t, f, in)
	review := f.review(f.primary, e.Observation.Id, traceOK)
	review[0].GetRequest().GetReview().ApplicabilityId = in.Records[2].Id
	in.Records = append(in.Records, review...)
	counter := new(readCounter)
	f.store.observer = counter
	if _, err := f.store.AppendAuthorizedProofs(t.Context(), new(traceAccess).access(), in); err != nil {
		t.Fatal(err)
	}
	if got := counter.evidenceReads(); got != 2 {
		t.Errorf("got %d evidence reads, want one run and one artifact listing", got)
	}
	err := f.store.CheckProofApplication(t.Context(), (&traceAccess{denyBytes: true}).access(),
		"writer", "nextapplied", f.primary)
	if !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("later transaction with revoked access: %v", err)
	}
}

// A batch may reuse resolved inputs, never the first record's authorization.
type revokeOutput struct {
	traceAccess
	seen map[string]bool
}

func (p *revokeOutput) AuthorizeProof(
	ctx context.Context,
	who proof.Principal,
	scope *proofScope,
	out *proofOutput,
) error {
	if out != nil {
		if p.seen[out.Name] {
			return proof.ErrForbidden
		}
		p.seen[out.Name] = true
	}
	return p.traceAccess.AuthorizeProof(ctx, who, scope, out)
}

type revokeScope struct {
	traceAccess
	asked bool
}

func (p *revokeScope) AuthorizeProofScope(ctx context.Context, who proof.Principal, scope *proofScope) error {
	if p.asked {
		return proof.ErrForbidden
	}
	p.asked = true
	return p.AuthorizeProof(ctx, who, scope, nil)
}

func TestProofApplicationRechecksPolicyOnReuse(t *testing.T) {
	t.Run("per output", func(t *testing.T) {
		checkApplicationRevocation(t, &revokeOutput{seen: make(map[string]bool)})
	})
	t.Run("per scope", func(t *testing.T) {
		checkApplicationRevocation(t, new(revokeScope))
	})
}

func checkApplicationRevocation(t *testing.T, policy proof.Authorizer) {
	t.Helper()
	f, in := manyOutputFixture(t, 3)
	e := prepareApplication(t, f, in)
	review := f.review(f.primary, e.Observation.Id, traceOK)
	review[0].GetRequest().GetReview().ApplicabilityId = in.Records[2].Id
	in.Records = append(in.Records, review...)
	access := proof.Access{
		Principal:  proof.Principal{Kind: "session", ID: "reader"},
		Authorizer: policy,
	}
	if _, err := f.store.AppendAuthorizedProofs(t.Context(), access, in); !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("revoked output accepted on reuse: %v", err)
	}
	if _, err := f.store.AppendAuthorizedProofs(t.Context(), new(traceAccess).access(), in); err != nil {
		t.Fatalf("refused batch did not roll back: %v", err)
	}
}

func TestProofApplicationRechecksOutputlessScope(t *testing.T) {
	policy := new(traceAccess)
	req := new(v1.ProofRecord_Request)
	record := &proof.Record{
		Scope:   &proofScope{Repository: "repo", Change: "source"},
		Payload: &v1.ProofRecord_Observation_{Observation: new(v1.ProofRecord_Observation)},
	}
	graph := proofGraph{
		access: policy.access(),
		applications: map[*v1.ProofRecord_Request]proof.ApplicationEvidence{
			req: {Observation: record},
		},
	}
	if _, err := graph.applicationEvidence(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	policy.deny = "source"
	if _, err := graph.applicationEvidence(t.Context(), req); !errors.Is(err, proof.ErrForbidden) {
		t.Fatalf("revoked observation scope accepted on reuse: %v", err)
	}
}

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type traceAccess struct {
	deny      string
	denyBytes bool
}

func (policy *traceAccess) AuthorizeProof(
	_ context.Context,
	principal proof.Principal,
	scope *proofScope,
	out *proofOutput,
) error {
	if principal.Kind != "session" || scope.Change == policy.deny || scope.Repository == "" ||
		out != nil && policy.denyBytes {
		return proof.ErrForbidden
	}
	return nil
}

func (policy *traceAccess) access() proof.Access {
	return proof.Access{Principal: proof.Principal{Kind: "session", ID: "reader"}, Authorizer: policy}
}

func (f traceFixture) root() *v1.ProofsGetRequest {
	return &v1.ProofsGetRequest{Version: 1, Root: &v1.ProofsGetRequest_Change{Change: f.scope.Change}}
}

func (f traceFixture) read(t *testing.T, req *v1.ProofsGetRequest) *v1.ProofsGetResponse {
	t.Helper()
	page, err := f.store.ReadProofs(t.Context(), new(traceAccess).access(), req)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func (f traceFixture) detail(t *testing.T, id string) *proof.Record {
	t.Helper()
	req := f.root()
	req.Selector = &v1.ProofsGetRequest_RecordId{RecordId: id}
	return f.read(t, req).Records[0]
}

func (f traceFixture) neighbors(t *testing.T, id string, reverse bool) []*proof.Record {
	t.Helper()
	req := f.root()
	req.Selector = &v1.ProofsGetRequest_Links{Links: &v1.ProofsGetRequest_Neighborhood{RecordId: id, Reverse: reverse}}
	return f.read(t, req).Records
}

func (f traceFixture) deny(t *testing.T, access proof.Access, req *v1.ProofsGetRequest, want error) {
	t.Helper()
	if page, err := f.store.ReadProofs(t.Context(), access, req); !errors.Is(err, want) || page != nil {
		t.Fatalf("got %v %v; want %v", page, err, want)
	}
}

type poolPolicy struct {
	store   *Store
	members []string
	output  *proofOutput
	deny    bool
}

func (p *poolPolicy) AuthorizeProof(ctx context.Context, _ proof.Principal, scope *proofScope, out *proofOutput) error {
	design, err := p.store.ProofChangeDesign(ctx, scope)
	if err != nil {
		return err
	}
	if design != graphDesignID {
		return proof.ErrForbidden
	}
	p.members = append(p.members, scope.Change)
	if out != nil {
		p.output = out
		if p.deny {
			return proof.ErrForbidden
		}
	}
	return nil
}

// With the only connection held by the read, a second acquisition blocks durably.
// Cancel at quiescence and join the read even on that failure path.
func poolRead(t *testing.T, read func(context.Context) (*v1.ProofsGetResponse, error)) (*v1.ProofsGetResponse, error) {
	t.Helper()
	var page *v1.ProofsGetResponse
	var err error
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			page, err = read(ctx)
		}()
		synctest.Wait()
		cancel()
		<-done
	})
	return page, err
}

func TestProofAuthorizationPool(t *testing.T) {
	first, _ := traceStore(t)
	initial := first.append(t, first.submission("open", 0, first.definitions(t)...))
	physical := first.physical(t, "1", first.primary)
	first.append(t, first.submission("capture", initial.Sequence, physical...))
	first.store.read.SetMaxOpenConns(1)
	principal := proof.Principal{Kind: "session", ID: "reader"}
	t.Run("joint_root", func(t *testing.T) {
		policy := &poolPolicy{store: first.store}
		access := proof.Access{Principal: principal, Authorizer: policy}
		req := first.root()
		req.Root = &v1.ProofsGetRequest_Design{Design: graphDesignID}
		req.Requirement = "no-records" // Only the root can account for a member check.
		page, err := poolRead(t, func(ctx context.Context) (*v1.ProofsGetResponse, error) {
			return first.store.ReadProofs(ctx, access, req)
		})
		slices.Sort(policy.members)
		t.Logf("joint member checks: %v", policy.members)
		if err != nil || page.GetSnapshot() == "" || len(page.Records) != 0 ||
			!slices.Equal(policy.members, []string{graphSecondID, graphFirstID}) {
			t.Fatalf("joint root: %v, %v", page, err)
		}
	})
	linked := physical[1].GetObservation().GetMembers()[0].GetOutputs()[0]
	key := &proofOutput{Run: linked.Run, Kind: linked.Kind, Name: linked.Name}
	req := first.root()
	req.Selector = &v1.ProofsGetRequest_Artifact{
		Artifact: &v1.ProofsGetRequest_ArtifactSelector{ObservationId: physical[1].Id, Output: key},
	}
	for _, route := range []string{"artifact", "run_guard"} {
		t.Run(route, func(t *testing.T) {
			for _, deny := range []bool{false, true} {
				policy := &poolPolicy{store: first.store, deny: deny}
				access := proof.Access{Principal: principal, Authorizer: policy}
				page, err := poolRead(t, func(ctx context.Context) (*v1.ProofsGetResponse, error) {
					if route == "run_guard" {
						return nil, first.store.AuthorizeProofArtifact(ctx, access, key)
					}
					return first.store.ReadProofs(ctx, access, req)
				})
				t.Logf("%s output=%s allowed=%t bytes=%q err=%v",
					route, policy.output.GetName(), err == nil, page.GetArtifact(), err)
				if !proto.Equal(policy.output, linked) {
					t.Fatalf("policy checked %v, want %v", policy.output, linked)
				}
				if deny {
					if !errors.Is(err, proof.ErrForbidden) || page != nil {
						t.Fatalf("denied output: %v, %v", page, err)
					}
				} else if err != nil || route == "artifact" && string(page.GetArtifact()) != "test report" {
					t.Fatalf("authorized output: %v, %v", page, err)
				}
			}
		})
	}
}

func TestProofRecordReads(t *testing.T) {
	t.Run("historical_pages", func(t *testing.T) {
		first, _ := traceStore(t)
		initial := first.append(t, first.submission("open", 0, first.definitions(t)...))
		policy := new(traceAccess)
		req := first.root()
		req.PageSize = 2
		page := first.read(t, req)
		if len(page.Records) != 2 || page.Continuation == "" || page.Snapshot == "" ||
			page.Records[0].GetSummary() == nil {
			t.Fatal(page)
		}
		req.Snapshot, req.Continuation = page.Snapshot, page.Continuation
		stranger := policy.access()
		stranger.Principal.ID = "other"
		first.deny(t, stranger, req, proof.ErrStale)
		altered := proto.CloneOf(req)
		altered.Requirement = "R1"
		first.deny(t, policy.access(), altered, proof.ErrStale)
		altered = proto.CloneOf(req)
		altered.Continuation += "x"
		first.deny(t, policy.access(), altered, proof.ErrStale)
		policy.deny = graphFirstID
		first.deny(t, policy.access(), req, proof.ErrForbidden)
		policy.deny = ""
		first.append(t, first.submission("capture", initial.Sequence, first.physical(t, "1", first.primary)...))
		ids := []string{page.Records[0].Id, page.Records[1].Id}
		for req.Continuation != "" {
			page = first.read(t, req)
			for _, r := range page.Records {
				ids = append(ids, r.Id)
			}
			req.Continuation = page.Continuation
		}
		if !slices.Equal(ids, []string{"acloses", "adecl", "amanifest", "aopens", "aread", "awrite"}) {
			t.Fatal(ids)
		}
		req.Selector = &v1.ProofsGetRequest_RecordId{RecordId: "aobs1"}
		first.deny(t, policy.access(), req, proof.ErrNotFound)
		req.Snapshot = initial.Snapshot
		first.deny(t, policy.access(), req, proof.ErrNotFound)
		req.Snapshot = ""
		if first.read(t, req).Records[0].GetObservation() == nil {
			t.Fatal("missing current observation")
		}
		req.Root = &v1.ProofsGetRequest_Change{Change: graphSecondID}
		first.deny(t, policy.access(), req, proof.ErrNotFound)
		req.Root = &v1.ProofsGetRequest_Contract{
			Contract: &proofRevisionKey{Contract: graphContractID, Version: 1, Plan: 2},
		}
		first.deny(t, policy.access(), req, proof.ErrNotFound)
		req.Root = &v1.ProofsGetRequest_Design{Design: graphDesignID}
		req.Requirement = "R1"
		req.Selector = &v1.ProofsGetRequest_RecordId{RecordId: "acloses"}
		if unresolved := first.read(t, req).Records[0]; unresolved.State != v1.ProofRecord_OUTCOME_PENDING ||
			unresolved.GetExpectation().Witness != "closes" {
			t.Fatal(unresolved)
		}
	})
	t.Run("retained_authorization", func(t *testing.T) {
		first, _ := traceStore(t)
		initial := first.append(t, first.submission("open", 0, first.definitions(t)...))
		updated := decideGraph(t, first.store, compactGraphRevision())
		access := new(traceAccess).access()
		req := first.root()
		req.Selector = &v1.ProofsGetRequest_RecordId{RecordId: "amanifest"}
		first.deny(t, access, req, proof.ErrNotFound)
		req.Snapshot = initial.Snapshot
		if first.read(t, req).Records[0].Scope.Effective.Plan != 1 {
			t.Fatal("receipt lost original scope")
		}
		req.Snapshot = ""
		req.Root = &v1.ProofsGetRequest_Contract{
			Contract: &proofRevisionKey{Contract: graphContractID, Version: 1, Plan: 1},
		}
		if first.read(t, req).Records[0].Id != "amanifest" {
			t.Fatal("historical Plan not preserved")
		}
		manifest := first.definitions(t)[1]
		manifest.Id = "resolved"
		first.refuse(t, first.submission("obsolete", initial.Sequence, manifest))
		first.scope = proto.CloneOf(first.scope)
		first.scope.Effective.Plan = updated.Plan.Revision
		manifest.Scope = first.scope
		first.append(t, first.submission("retained", initial.Sequence, manifest))
		if scope := first.detail(
			t,
			"resolved",
		).Scope; scope.Authorized.Plan != 1 || scope.Original.Plan != 1 ||
			scope.Effective.Plan != 2 {
			t.Fatal(scope)
		}
	})
	t.Run("artifact_scope", func(t *testing.T) {
		first, second := traceStore(t)
		initial := first.append(t, first.submission("open", 0, first.definitions(t)...))
		physical := first.physical(t, "1", first.primary)
		pending := first.append(t, first.submission("attempt", initial.Sequence, physical[0]))
		key := &proofOutput{Run: "arun1", Kind: "artifact", Name: "out/store.json"}
		if err := first.store.AuthorizeProofArtifact(
			t.Context(),
			proof.Access{},
			key,
		); !errors.Is(
			err,
			proof.ErrForbidden,
		) {
			t.Fatal(err)
		}
		first.append(t, first.submission("observation", pending.Sequence, physical[1]))
		traceArtifacts(t, first, second)
	})
	t.Run("legacy_unknown", func(t *testing.T) {
		first, _ := traceStore(t)
		proofRun(t, first.store, "prior", graphFirstID, "T1", first.scope.Base, runItem())
		proofRun(t, first.store, "orphan", graphFirstID, "T404", first.scope.Base, runItem())
		page := first.read(t, first.root())
		var known, unknown *proof.Record
		for _, row := range page.Records {
			if row.GetSummary().Kind != "legacy_run" {
				continue
			}
			switch row.GetSummary().Title {
			case "prior T1 green R1":
				known = first.detail(t, row.Id)
			case "orphan T404 green ":
				unknown = first.detail(t, row.Id)
			}
		}
		if known.GetScope().GetEffective().GetPlan() != 1 || known.GetScope().GetOriginal() != nil ||
			known.GetState() != v1.ProofRecord_OUTCOME_UNKNOWN ||
			known.GetObservation() != nil {
			t.Fatal(known)
		}
		if unknown == nil || unknown.Scope.Effective != nil || unknown.Scope.Target != "" ||
			len(unknown.Uncertainties) == 0 {
			t.Fatal(unknown)
		}
		if err := first.store.AuthorizeProofArtifact(
			t.Context(),
			proof.Access{},
			&proofOutput{Run: "prior", Kind: "log"},
		); err != nil {
			t.Fatal(err)
		}
	})
}

func traceArtifacts(t *testing.T, first, second traceFixture) {
	t.Helper()
	policy := new(traceAccess)
	out := &proofOutput{Run: "arun1", Kind: "artifact", Name: "out/store.json"}
	req := first.root()
	req.Selector = &v1.ProofsGetRequest_Artifact{
		Artifact: &v1.ProofsGetRequest_ArtifactSelector{ObservationId: "aobs1", Output: out},
	}
	if data := first.read(t, req).Artifact; string(data) != "test report" {
		t.Fatal(string(data))
	}
	guard := func() error { return first.store.AuthorizeProofArtifact(t.Context(), policy.access(), out) }
	if err := guard(); err != nil {
		t.Fatal(err)
	}
	policy.denyBytes = true
	first.deny(t, policy.access(), req, proof.ErrForbidden)
	if err := guard(); !errors.Is(err, proof.ErrForbidden) {
		t.Fatal(err)
	}
	policy.denyBytes = false
	out.Name = "other"
	first.deny(t, policy.access(), req, proof.ErrForbidden)
	out.Name = ""
	out.Kind = "stderr"
	if err := guard(); !errors.Is(err, proof.ErrForbidden) {
		t.Fatal(err)
	}
	out.Kind = "artifact"
	out.Name = "out/store.json"
	other := second.append(t, second.submission("initial", 0, second.definitions(t)...))
	second.append(
		t,
		second.submission("share", other.Sequence, second.edge("shared", second.primary, "bread", "aobs1")),
	)
	policy.deny = graphFirstID
	link := second.root()
	link.Selector = &v1.ProofsGetRequest_LinkId{LinkId: "bshared"}
	second.deny(t, policy.access(), link, proof.ErrForbidden)
	policy.deny = graphSecondID
	reverse := first.root()
	reverse.Selector = &v1.ProofsGetRequest_Links{
		Links: &v1.ProofsGetRequest_Neighborhood{RecordId: "aobs1", Reverse: true},
	}
	first.deny(t, policy.access(), reverse, proof.ErrForbidden)
	file := filepath.Join(first.store.proofReads.blobs, proofHash([]byte("test report"))+".json")
	if err := os.WriteFile(file, []byte("bogus bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.deny(t, policy.access(), req, proof.ErrIntegrity)
	if err := guard(); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatal(err)
	}
}

func TestMixedDiagnosticOutput(t *testing.T) {
	t.Parallel()
	out := &proofOutput{
		Run:       "r",
		Kind:      "artifact",
		Name:      "stderr",
		Integrity: v1.ProofRecord_OUTCOME_SUCCEEDED,
		Sha256:    "abc",
		Size:      proto.Int64(3),
	}
	obs := &v1.ProofRecord_Observation{Integrity: v1.ProofRecord_OUTCOME_MIXED, Outputs: []*proofOutput{out}}
	if got, err := linkedOutput(obs, out); err != nil || got != out {
		t.Errorf("intact stderr denied: %v", err)
	}
	bad := proto.CloneOf(out)
	bad.Sha256 = "different"
	if _, err := linkedOutput(obs, bad); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatal(err)
	}
	out.Integrity = v1.ProofRecord_OUTCOME_MISSING
	if _, err := linkedOutput(obs, out); !errors.Is(err, proof.ErrIntegrity) {
		t.Fatal(err)
	}
}

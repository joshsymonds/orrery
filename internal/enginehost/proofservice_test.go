package enginehost

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Two real Changes under one Director. The index substitutes only for the graph and its output catalog;
// it uses the daemon's actual access callback for every scope, including the opposite end of a link.
type proofIndex struct {
	first, second *v1.ProofRecord_Scope
}

func (index proofIndex) ReadProofs(
	ctx context.Context, access proof.Access, req *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	if req.GetChange() != index.first.GetChange() || access.Authorizer == nil {
		return nil, proof.ErrInvalid
	}
	scope := index.first
	if req.GetRecordId() == "wrong-project" {
		scope = &v1.ProofRecord_Scope{Change: scope.Change, Design: scope.Design, Repository: index.second.Repository}
	}
	if err := access.Authorizer.AuthorizeProof(ctx, access.Principal, scope, nil); err != nil {
		return nil, fmt.Errorf("protected text: %w", err)
	}
	cursor := access.Principal.Kind + ":" + access.Principal.ID
	page := &v1.ProofsGetResponse{Version: proof.Version, Snapshot: "snapshot", Continuation: cursor}
	if req.GetContinuation() != "" {
		if req.GetContinuation() != cursor || req.GetSnapshot() != page.Snapshot {
			return nil, fmt.Errorf("protected text: %w", proof.ErrStale)
		}
		page.Continuation = ""
	}
	if req.GetRecordId() == "other" || req.GetLinks().GetReverse() {
		if err := access.Authorizer.AuthorizeProof(ctx, access.Principal, index.second, nil); err != nil {
			return nil, fmt.Errorf("protected text: %w", err)
		}
		page.Records = []*proof.Record{{Id: "other", Scope: index.second}}
	}
	if artifact := req.GetArtifact(); artifact != nil {
		if artifact.GetObservationId() != "obs" || artifact.GetOutput().GetRun() == "ordinary" {
			return nil, proof.ErrNotFound
		}
		if err := index.AuthorizeProofArtifact(ctx, access, artifact.GetOutput()); err != nil {
			return nil, err
		}
		page.Artifact = []byte("protected text")
	}
	return page, nil
}

func (index proofIndex) AuthorizeProofArtifact(
	ctx context.Context, access proof.Access, output *v1.ProofRecord_Output,
) error {
	scope := index.first
	switch output.GetRun() {
	case "ordinary":
		return nil
	case "second":
		scope = index.second
	case "first":
	case "stderr-only":
		if output.GetKind() != "stderr" || output.GetName() != "" {
			return proof.ErrForbidden
		}
		return access.Authorizer.AuthorizeProof(ctx, access.Principal, scope, output)
	case "offline":
		return proof.ErrUnavailable
	default:
		return proof.ErrForbidden
	}
	if output.GetKind() != "artifact" || output.GetName() != "result" {
		return fmt.Errorf("protected text: %w", proof.ErrForbidden)
	}
	return access.Authorizer.AuthorizeProof(ctx, access.Principal, scope, output)
}

type proofFixture struct {
	index    proofIndex
	store    *store.Store
	client   orreryv1connect.ProofsClient
	owner    orreryv1connect.ProofsClient
	evidence enginev1connect.EvidenceClient
	runner   *evidenceServiceFake
}

func newProofFixture(t *testing.T) proofFixture {
	t.Helper()
	delivery := newDeliveryFixture(t, false)
	if _, err := delivery.owner.Decide(t.Context(), connect.NewRequest(delivery.plan(t))); err != nil {
		t.Fatal(err)
	}
	changes := delivery.prepare(t).GetPlan().GetChanges()
	scope := func(change *v1.DeliveryChange) *v1.ProofRecord_Scope {
		return &v1.ProofRecord_Scope{Design: deliveryDesign, Change: change.GetId(), Repository: change.GetRepository()}
	}
	index := proofIndex{first: scope(changes[0]), second: scope(changes[1])}
	step := store.StepAdd{
		ID:        "writer",
		Role:      "implementer",
		Epic:      index.first.Change,
		Workspace: index.first.Repository,
	}
	label := step
	label.ID, label.Role = "label", ""
	if err := delivery.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: step.ID, Dir: step.Workspace, Kind: store.KindStep}, step,
		store.EngineAdd{ID: label.ID, Dir: label.Workspace, Kind: store.KindStep}, label,
	}, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	runner := &evidenceServiceFake{data: []byte("protected text")}
	handler := NewHandler(ServeConfig{Delivery: delivery.store, Proofs: index, Evidence: runner})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	owner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), publicPeerKey{}, true)))
	}))
	t.Cleanup(owner.Close)
	return proofFixture{
		index: index, store: delivery.store, runner: runner,
		client:   orreryv1connect.NewProofsClient(server.Client(), server.URL),
		owner:    orreryv1connect.NewProofsClient(owner.Client(), owner.URL),
		evidence: enginev1connect.NewEvidenceClient(server.Client(), server.URL),
	}
}

func (f proofFixture) request(session string) *connect.Request[v1.ProofsGetRequest] {
	query := connect.NewRequest(&v1.ProofsGetRequest{
		Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: f.index.first.Change},
	})
	if session != "" {
		query.Header().Set(protocol.HeaderSession, session)
	}
	return query
}

func requireProofRefusal(t *testing.T, err error, code connect.Code) {
	t.Helper()
	if connect.CodeOf(err) != code || strings.Contains(err.Error(), "protected text") {
		t.Fatalf("want sanitized %s, got %v", code, err)
	}
}

type proofBarrier struct {
	arrived chan<- struct{}
	policy  proof.Authorizer
	release <-chan struct{}
	root    *v1.ProofRecord_Scope
}

func (b *proofBarrier) AuthorizeProof(
	ctx context.Context, principal proof.Principal, scope *v1.ProofRecord_Scope, out *v1.ProofRecord_Output,
) error {
	if b.root == nil {
		b.root = scope
		b.arrived <- struct{}{}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.release:
		}
	}
	return b.policy.AuthorizeProof(ctx, principal, scope, out)
}

func exerciseProofPool(t *testing.T, service *proofService, access proof.Access, change *v1.DeliveryChange) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	release := make(chan struct{})
	var reads [4]struct {
		barrier proofBarrier
		page    *v1.ProofsGetResponse
		err     error
	}
	arrived := make(chan struct{}, len(reads))
	var workers sync.WaitGroup
	for i := range reads {
		read := &reads[i]
		read.barrier = proofBarrier{arrived: arrived, policy: access.Authorizer, release: release}
		workers.Go(func() {
			caller := proof.Access{Principal: access.Principal, Authorizer: &read.barrier}
			read.page, read.err = service.reads.ReadProofs(ctx, caller, &v1.ProofsGetRequest{
				Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: change.Id},
			})
		})
	}
	// All readers must hold their own transaction before any policy lookup runs.
	arrivals := 0
	for range reads {
		select {
		case <-arrived:
			arrivals++
		case <-ctx.Done():
			workers.Wait()
			t.Fatalf("only %d readers reached the policy barrier", arrivals)
		}
	}
	close(release)
	workers.Wait()
	valid := 0
	for i := range reads {
		read := &reads[i]
		root := read.barrier.root
		if read.err != nil || root.GetChange() != change.Id || root.GetRepository() != change.Repository ||
			root.GetDesign() != deliveryDesign || read.page.GetVersion() != proof.Version ||
			read.page.GetState() != v1.ProofRecord_OUTCOME_SUCCEEDED || read.page.GetSnapshot() == "" {
			t.Errorf("reader %d: scope=%v page=%v err=%v", i, root, read.page, read.err)
			continue
		}
		valid++
	}
	t.Logf("principal=%v barrier arrivals=%d valid pages with snapshots=%d", access.Principal, arrivals, valid)
	if arrivals != len(reads) || valid != len(reads) {
		t.Fatal("not all four readers reached policy and returned valid pages")
	}
}

func TestProofServicePool(t *testing.T) {
	delivery := newDeliveryFixture(t, false)
	if _, err := delivery.owner.Decide(t.Context(), connect.NewRequest(delivery.plan(t))); err != nil {
		t.Fatal(err)
	}
	change := delivery.prepare(t).GetPlan().GetChanges()[0]
	step := store.StepAdd{ID: "writer", Role: "implementer", Epic: change.Id, Workspace: change.Repository}
	if err := delivery.store.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: step.ID, Dir: step.Workspace, Kind: store.KindStep}, step,
	}, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	service := newProofService(ServeConfig{Delivery: delivery.store})
	for _, tc := range []struct{ name, session string }{
		{"owner", ""}, {"conversation", contractTestHeadless}, {"step", step.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			header := make(http.Header)
			if tc.session == "" {
				ctx = context.WithValue(ctx, publicPeerKey{}, true)
				header.Set(protocol.HeaderOwnerLogin, "reader")
				header.Set(clientinbox.HeaderDevice, "desk")
			} else {
				header.Set(protocol.HeaderSession, tc.session)
			}
			access, err := service.access(ctx, header)
			if err != nil {
				t.Fatal(err)
			}
			exerciseProofPool(t, service, access, change)
		})
	}
	t.Run("revoked", func(t *testing.T) {
		req := connect.NewRequest(&v1.ProofsGetRequest{
			Version: proof.Version, Root: &v1.ProofsGetRequest_Change{Change: change.Id},
		})
		headlessCaller(req.Header())
		ctx := t.Context()
		page, err := service.Get(ctx, req)
		if err != nil || page.Msg.GetSnapshot() == "" {
			t.Fatalf("before revocation: %v, %v", page, err)
		}
		req.Msg.Snapshot = page.Msg.Snapshot
		if err = delivery.store.ContinueDesign(ctx, deliveryDesign, contractTestPane, contractTestAt()); err != nil {
			t.Fatal(err)
		}
		page, err = service.Get(ctx, req)
		t.Logf("revoked session snapshot: page=%v refusal=%v", page, err)
		requireProofRefusal(t, err, connect.CodePermissionDenied)
		if page != nil {
			t.Fatal("revoked session received a page")
		}
	})
}

func TestProofSessionRead(t *testing.T) {
	f := newProofFixture(t)
	t.Run("authorized_page", func(t *testing.T) {
		req := f.request("writer")
		page, err := f.client.Get(t.Context(), req)
		if err != nil || page.Msg.Continuation != "session:writer" || page.Msg.Snapshot != "snapshot" {
			t.Fatalf("first page: %v %v", page, err)
		}
		req.Msg.Continuation, req.Msg.Snapshot = page.Msg.Continuation, page.Msg.Snapshot
		if next, nextErr := f.client.Get(t.Context(), req); nextErr != nil || next.Msg.Continuation != "" {
			t.Fatalf("next page: %v %v", next, nextErr)
		}
		headlessCaller(req.Header())
		_, err = f.client.Get(t.Context(), req)
		requireProofRefusal(t, err, connect.CodeAborted)
	})
	t.Run("forged_identity", f.testIdentity)
	t.Run("foreign_artifact", f.testOutputs)
	t.Run("legacy_route", f.testEvidence)
	t.Run("ordinary_run_requires_readable_index", func(t *testing.T) {
		service := newProofService(ServeConfig{Delivery: f.store})
		if err := service.authorizeRun(t.Context(), nil, "ordinary", "", false); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		requireProofRefusal(t, service.authorizeRun(ctx, nil, "ordinary", "", false), connect.CodeUnavailable)
	})
	t.Run("detail_and_reverse", func(t *testing.T) {
		req := f.request("writer")
		for _, id := range []string{"other", "wrong-project"} {
			req.Msg.Selector = &v1.ProofsGetRequest_RecordId{RecordId: id}
			_, err := f.client.Get(t.Context(), req)
			requireProofRefusal(t, err, connect.CodePermissionDenied)
		}
		req.Msg.Selector = &v1.ProofsGetRequest_Links{
			Links: &v1.ProofsGetRequest_Neighborhood{RecordId: "obs", Reverse: true},
		}
		_, err := f.client.Get(t.Context(), req)
		requireProofRefusal(t, err, connect.CodePermissionDenied)
		headlessCaller(req.Header())
		page, err := f.client.Get(t.Context(), req)
		if err != nil || len(page.Msg.Records) != 1 ||
			page.Msg.Records[0].GetScope().GetChange() != f.index.second.Change {
			t.Fatalf("Director reverse link: %v %v", page, err)
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		srv := httptest.NewServer(NewHandler(ServeConfig{}))
		t.Cleanup(srv.Close)
		_, err := orreryv1connect.NewProofsClient(srv.Client(), srv.URL).Get(t.Context(), f.request("writer"))
		requireProofRefusal(t, err, connect.CodeUnavailable)
		req := f.request("writer")
		req.Msg.Version++
		_, err = f.client.Get(t.Context(), req)
		requireProofRefusal(t, err, connect.CodeUnimplemented)
	})
	t.Run("revoked_and_tmux", f.testRevoke)
}

func (f proofFixture) testIdentity(t *testing.T) {
	for _, session := range []string{"", "unknown", "label", contractTestPane} {
		_, err := f.client.Get(t.Context(), f.request(session))
		requireProofRefusal(t, err, connect.CodePermissionDenied)
	}
	req := f.request("")
	req.Header().Set(protocol.HeaderOwnerLogin, "reader")
	req.Header().Set(clientinbox.HeaderDevice, "desk")
	_, err := f.client.Get(t.Context(), req)
	requireProofRefusal(t, err, connect.CodePermissionDenied)
	page, err := f.owner.Get(t.Context(), req)
	if err != nil || page.Msg.Continuation != "owner:reader" {
		t.Fatalf("verified public principal: %v %v", page, err)
	}
	req.Header().Set(protocol.HeaderOwnerLogin, "stranger")
	_, err = f.owner.Get(t.Context(), req)
	requireProofRefusal(t, err, connect.CodePermissionDenied)
	req.Header().Set(protocol.HeaderOwnerLogin, "reader")
	headlessCaller(req.Header())
	_, err = f.owner.Get(t.Context(), req)
	requireProofRefusal(t, err, connect.CodePermissionDenied)
}

func (f proofFixture) testRevoke(t *testing.T) {
	req := f.request(contractTestHeadless)
	page, err := f.client.Get(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.ContinueDesign(t.Context(), deliveryDesign, contractTestPane, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	req.Msg.Snapshot, req.Msg.Continuation = page.Msg.Snapshot, page.Msg.Continuation
	_, err = f.client.Get(t.Context(), req)
	requireProofRefusal(t, err, connect.CodePermissionDenied)
	pane := f.request("")
	pane.Header().Set(protocol.HeaderTmux, contractTestTmux+",1,0")
	pane.Header().Set(protocol.HeaderTmuxPane, "%7")
	if got, paneErr := f.client.Get(
		t.Context(),
		pane,
	); paneErr != nil ||
		got.Msg.Continuation != "session:"+contractTestPane {
		t.Fatalf("pane principal: %v %v", got, paneErr)
	}
	end := store.StepEnd{ID: "writer", End: "done"}
	if err = f.store.ApplyEngine(t.Context(), []store.EngineOp{end}, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	_, err = f.client.Get(t.Context(), f.request("writer"))
	requireProofRefusal(t, err, connect.CodePermissionDenied)
}

func (f proofFixture) testOutputs(t *testing.T) {
	req := f.request("writer")
	output := &v1.ProofRecord_Output{Kind: "artifact", Run: "first", Name: "result"}
	req.Msg.Selector = &v1.ProofsGetRequest_Artifact{Artifact: &v1.ProofsGetRequest_ArtifactSelector{
		ObservationId: "obs", Output: output,
	}}
	page, err := f.client.Get(t.Context(), req)
	if err != nil || string(page.Msg.Artifact) != "protected text" {
		t.Fatalf("permitted output: %v %v", page, err)
	}
	for _, tc := range []struct {
		run, kind, name string
		code            connect.Code
	}{
		{"second", "artifact", "result", connect.CodePermissionDenied},
		{"ordinary", "artifact", "result", connect.CodeNotFound},
		{"first", "log", "", connect.CodePermissionDenied},
		{"first", "stderr", "", connect.CodePermissionDenied},
		{"first", "stderr", "result", connect.CodeInvalidArgument},
	} {
		output.Run, output.Kind, output.Name = tc.run, tc.kind, tc.name
		_, err = f.client.Get(t.Context(), req)
		requireProofRefusal(t, err, tc.code)
	}
}

func (f proofFixture) testEvidence(t *testing.T) {
	for _, tc := range []struct {
		session, run, name string
		stderr             bool
		code               connect.Code
	}{
		{"writer", "second", "result", false, connect.CodePermissionDenied},
		{"writer", "first", "missing", false, connect.CodePermissionDenied},
		{"writer", "first", "", false, connect.CodePermissionDenied},
		{"writer", "first", "", true, connect.CodePermissionDenied},
		{"", "first", "result", false, connect.CodePermissionDenied},
		{"writer", "offline", "result", false, connect.CodeUnavailable},
		{"writer", "stderr-only", "", false, connect.CodePermissionDenied},
		{"writer", "first", "result", false, 0},
		{"writer", "stderr-only", "", true, 0},
		{"", "ordinary", "", true, 0},
	} {
		req := connect.NewRequest(&enginev1.GetEvidenceArtifactRequest{Run: tc.run, Name: tc.name, Stderr: tc.stderr})
		if tc.session != "" {
			req.Header().Set(protocol.HeaderSession, tc.session)
		}
		reply, err := f.evidence.GetEvidenceArtifact(t.Context(), req)
		if tc.code != 0 {
			requireProofRefusal(t, err, tc.code)
		} else if err != nil || string(reply.Msg.GetData()) != "protected text" {
			t.Fatalf("permitted legacy read: %v %v", reply, err)
		}
	}
	if calls := f.runner.recorded(); len(calls) != 3 || calls[0].method != "Artifact" ||
		calls[1].method != "StderrLog" || calls[2].method != "StderrLog" {
		t.Fatalf("only permitted bytes may reach evidence: %v", calls)
	}
}

// A write may ask proofService once for a scope in place of every output of an observation. That is safe only if its
// answer for the scope is the answer it gives for any one output.
func TestProofServiceScopeAnswerIgnoresOutput(t *testing.T) {
	f := newProofFixture(t)
	service := newProofService(ServeConfig{Delivery: f.store})
	var _ proof.ScopeAuthorizer = service
	out := &v1.ProofRecord_Output{Run: "run", Kind: "artifact", Name: "out.json"}
	for _, principal := range []proof.Principal{
		{Kind: store.MakerOwner, ID: "owner"},
		{Kind: "session", ID: "writer"},
		{Kind: "session", ID: "stranger"},
	} {
		scoped := service.AuthorizeProofScope(t.Context(), principal, f.index.first)
		perOutput := service.AuthorizeProof(t.Context(), principal, f.index.first, out)
		if (scoped == nil) != (perOutput == nil) {
			t.Fatalf("%s %s: scope answer %v, output answer %v", principal.Kind, principal.ID, scoped, perOutput)
		}
		if principal.Kind == store.MakerOwner && scoped != nil {
			t.Fatalf("owner refused its own scope: %v", scoped)
		}
	}
}

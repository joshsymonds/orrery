package store

import (
	"context"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestProofContextPages(t *testing.T) {
	f, foreign := traceStore(t)
	records := f.definitions(t)
	m := records[1].GetManifest()
	m.Dependencies = []*v1.ProofRecord_Input{
		{Name: "first", State: traceOK},
		{Name: "late", Identity: "v2", State: traceOK},
	}
	run := f.physical(t, "0", f.primary)
	run[1].GetObservation().Cost = nil
	records = append(records, run...)
	f.append(t, f.submission("context", 0, records...))
	req := f.root()
	req.PageSize = 1
	section := &v1.ProofsGetRequest_ContextSelector{Section: "dependencies"}
	req.Selector = &v1.ProofsGetRequest_Context{Context: section}
	first := f.read(t, req)
	req.Snapshot, req.Continuation = first.Snapshot, first.Continuation
	if req.Continuation == "" || !proto.Equal(f.read(t, req).Context.Entries[0].GetDependency(), m.Dependencies[1]) {
		t.Fatal(first)
	}
	f.deny(t, (&traceAccess{deny: f.scope.Change}).access(), req, proof.ErrForbidden)
	req.Root = foreign.root().Root
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
	req.Root = f.root().Root
	section.Section = "history"
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
	req.Continuation = ""
	history := f.read(t, req).Context.Entries[0].GetHistory()
	if history.ObservationId != run[1].Id || history.Cost != nil || history.Failure == "" ||
		history.GateVersion != f.pin.SHA256 {
		t.Fatal(history)
	}
	section.Section = "gates"
	gate := f.read(t, req).Context.Entries[0]
	if gate.Consumer.Scope.Base != f.scope.Base || gate.GetGate().Declaration.GitObject != f.pin.GitObject ||
		gate.GetGate().Version != f.pin.SHA256 {
		t.Fatal(gate)
	}
	section.Focus = gate.Key
	if !proto.Equal(f.read(t, req).Context.Entries[0], gate) {
		t.Fatal("focus drift")
	}
	section.Focus += "x"
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)

	other := foreign.append(t, foreign.submission("initial", 0, foreign.definitions(t)...))
	foreign.append(
		t,
		foreign.submission("share", other.Sequence, foreign.edge("shared", foreign.primary, "bread", run[1].Id)),
	)
	linked := foreign.root()
	linked.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "index"}}
	linked.PageSize = 1
	page := foreign.read(t, linked)
	linked.Snapshot, linked.Continuation = page.Snapshot, page.Continuation
	foreign.deny(t, (&traceAccess{deny: f.scope.Change}).access(), linked, proof.ErrForbidden)
	proofExec(t, f.store, "UPDATE epic_tasks SET attempt=2 WHERE epic=$1", f.scope.Change)
	section.Focus = ""
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
}

func TestSelectionInventoryLiveContext(t *testing.T) {
	f, auth, s, b := stageFixture(t)
	ctx := t.Context()
	s.Task, s.Slot, s.TaskVersion, s.Try = "", nil, 0, 0
	s.Node, s.Attempt, s.Round, s.Generation, s.Provisional = "merge", 2, 3, 4, true
	s.Candidate = "composition"
	f.scope.Candidate = s.Candidate
	proofExec(t, f.store, `INSERT INTO epic_node_runs(epic,path,id,node,kind,state,attempt,round,mark,revision)
 VALUES ($1,'merge','id','integrate','merge','running',2,3,4,$2)`, s.Change, s.Candidate)
	key, err := f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	records := fulfillmentSelection(t, f)[:3]
	records[1].GetExpectation().Consumer.Requirement = ""
	records[2].GetObligation().Claim = ""
	in := f.submission("selection", 0, records...)
	f.refuse(t, in)
	receipt, err := f.store.AppendStageProofs(ctx, auth, key, in)
	if err != nil {
		t.Fatal(err)
	}
	req := f.root()
	section := &v1.ProofsGetRequest_ContextSelector{Section: "gates"}
	req.Selector = &v1.ProofsGetRequest_Context{Context: section}
	page := f.read(t, req)
	if len(page.Context.Entries) == 0 || page.Context.Entries[0].Consumer.Scope.Candidate != s.Candidate {
		t.Fatal(page)
	}
	f.deny(t, (&traceAccess{deny: f.scope.Change}).access(), req, proof.ErrForbidden)
	section.Section = "comparisons"
	f.read(t, req)
	proofExec(t, f.store, "UPDATE epic_node_runs SET attempt=3 WHERE epic=$1", s.Change)
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
	// A newer live attempt should remain inspectable alongside the stale one.
	s.Attempt = 3
	s.Candidate = "replacement"
	f.scope.Candidate = s.Candidate
	f.prefix = "new-"
	proofExec(t, f.store, "UPDATE epic_node_runs SET revision=$1 WHERE epic=$2", s.Candidate, s.Change)
	key, err = f.store.PrepareStage(ctx, auth, s, b)
	if err != nil {
		t.Fatal(err)
	}
	records = fulfillmentSelection(t, f)[:3]
	records[1].GetExpectation().Consumer.Requirement = ""
	records[2].GetObligation().Claim = ""
	in = f.submission("new-selection", receipt.Sequence, records...)
	if _, err = f.store.AppendStageProofs(ctx, auth, key, in); err != nil {
		t.Fatal(err)
	}
	section.Section = "gates"
	page = f.read(t, req)
	entries := page.Context.Entries
	if len(entries) != 2 || entries[0].Availability != v1.ProofRecord_OUTCOME_UNAVAILABLE ||
		entries[0].GetGate() != nil ||
		entries[1].GetGate() == nil ||
		entries[1].Consumer.Scope.Candidate != s.Candidate {
		t.Fatalf("mixed attempts: %v", entries)
	}
	f.deny(t, (&traceAccess{deny: f.scope.Change}).access(), req, proof.ErrForbidden)
	section.Section = "comparisons"
	reader := new(countingProjectReader)
	access := reader.access()
	access.Authorizer = reader
	page, err = f.store.ReadProofs(ctx, access, req)
	if err != nil || reader.calls != 1 || len(page.Context.Entries) != 2 {
		t.Fatalf("comparisons: %v %v", err, page)
	}
}

type countingProjectReader struct {
	traceAccess
	calls int
}

func (r *countingProjectReader) ProofProject(
	_ context.Context,
	_ ChangeRow,
	_ *v1.ProofsGetResponse_Identity,
	section string,
) ([]*contextEntry, error) {
	if section != "comparisons" {
		return nil, proof.ErrInvalid
	}
	r.calls++
	return []*contextEntry{{Reason: "project"}}, nil
}

func TestInventoryProjectRead(t *testing.T) {
	f, _ := traceStore(t)
	f.append(t, f.submission("inventory", 0, f.definitions(t)...))
	req := f.root()
	req.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "comparisons"}}
	reader := new(countingProjectReader)
	access := reader.access()
	access.Authorizer = reader
	for i := 1; i <= 2; i++ {
		page, err := f.store.ReadProofs(t.Context(), access, req)
		if err != nil {
			t.Fatal(err)
		}
		entries := page.Context.Entries
		if reader.calls != i || len(entries) != 2 || entries[0].Consumer.ConsumerId == entries[1].Consumer.ConsumerId {
			t.Fatalf("read %d: %d project queries for %d consumers", i, reader.calls, len(entries))
		}
	}
}

func TestProofJudgeSnapshot(t *testing.T) {
	f, _ := traceStore(t)
	f.append(t, f.submission("inventory", 0, f.definitions(t)...))
	parent := new(traceAccess).access()
	judge := parent
	judge.Principal.ID = "judge"
	parent.PromptSession = judge.Principal.ID
	role, err := proof.BuildContext(t.Context(), f.store, parent, "judge", f.root())
	if err != nil {
		t.Fatal(err)
	}
	q := role.Query
	for _, section := range []string{"comparisons", "dependencies", "gates", "invalidation"} {
		q.GetContext().Section = section
		page, readErr := f.store.ReadProofs(t.Context(), judge, q)
		if readErr != nil || page.Snapshot != q.Snapshot {
			t.Fatalf("%s: %v", section, readErr)
		}
	}
	f.deny(t, new(traceAccess).access(), q, proof.ErrStale)
	judge.Authorizer = &traceAccess{deny: f.scope.Change}
	f.deny(t, judge, q, proof.ErrForbidden)
}

func TestHistorySurvivesReplacedTaskSlot(t *testing.T) {
	f, _ := traceStore(t)
	run := f.physical(t, "old", f.primary)
	f.append(t, f.submission("history", 0, append(f.definitions(t), run...)...))
	proofExec(t, f.store, "UPDATE epic_tasks SET attempt=2 WHERE epic=$1", f.scope.Change)
	req := f.root()
	req.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "history"}}
	entries := f.read(t, req).GetContext().GetEntries()
	if len(entries) != 1 || entries[0].GetHistory().GetCost() == nil ||
		entries[0].GetHistory().GetCost().UsdMicros == nil ||
		entries[0].GetConsumer().GetTaskTry() != 1 {
		t.Fatalf("lost the original attempt or its measured zero: %v", entries)
	}
	f.deny(t, (&traceAccess{deny: f.scope.Change}).access(), req, proof.ErrForbidden)
	req.GetContext().Section = "gates"
	f.deny(t, new(traceAccess).access(), req, proof.ErrStale)
}

// TestJudgeIndexContinuationFollowsGuide pins a judge to the index through the real store, follows the index
// continuation exactly as the guide states it, and rejects each change the guide forbids.
func TestJudgeIndexContinuationFollowsGuide(t *testing.T) {
	f, foreign := traceStore(t)
	f.append(t, f.submission("inventory", 0, f.definitions(t)...))
	foreign.append(t, foreign.submission("other", 0, foreign.definitions(t)...))
	access := new(traceAccess).access()
	access.PromptSession = "judge"
	role, err := proof.BuildContext(t.Context(), f.store, access, "proof judge", f.root())
	if err != nil {
		t.Fatal(err)
	}
	if role.Index.GetContinuation() == "" {
		t.Fatalf("the index holds one page, so there is no continuation to follow: %v", role.Index)
	}
	next := proto.CloneOf(role.Query)
	next.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "index"}}
	next.PageSize = 5
	next.Continuation = role.Index.Continuation
	page, err := f.store.ReadProofs(t.Context(), access, next)
	if err != nil || page.GetSnapshot() != role.Query.Snapshot || len(page.GetContext().GetEntries()) == 0 {
		t.Fatalf("following the continuation as the guide states failed: %v %v", page, err)
	}
	for _, size := range []uint32{0, 4, 6} {
		wrong := proto.CloneOf(next)
		wrong.PageSize = size
		f.deny(t, access, wrong, proof.ErrStale)
	}
	claims := proto.CloneOf(next)
	claims.GetContext().Section = "claims"
	f.deny(t, access, claims, proof.ErrStale)
	root := proto.CloneOf(next)
	root.Root = foreign.root().Root
	f.deny(t, access, root, proof.ErrStale)
	unpinned := proto.CloneOf(next)
	unpinned.Snapshot = ""
	f.deny(t, access, unpinned, proof.ErrInvalid)
}

// TestJudgeHistoryContinuationFollowsGuide pins a selection judge to the history of six attempts and follows the
// continuation of that page as the guide states it, rejecting each change the guide forbids.
func TestJudgeHistoryContinuationFollowsGuide(t *testing.T) {
	f, foreign := traceStore(t)
	seq := f.append(t, f.submission("defs", 0, f.definitions(t)...)).Sequence
	for i := range 6 {
		consumer := f.primary
		if i%2 == 1 {
			consumer = f.extra
		}
		seq = f.append(t, f.submission("h"+strconv.Itoa(i), seq, f.physical(t, strconv.Itoa(i), consumer)...)).Sequence
	}
	foreign.append(t, foreign.submission("other", 0, foreign.definitions(t)...))
	access := new(traceAccess).access()
	access.PromptSession = "judge"
	role, err := proof.BuildContext(t.Context(), f.store, access, "proof judge", f.root())
	if err != nil {
		t.Fatal(err)
	}
	first, err := role.Page(t.Context(), "history", "", "")
	if err != nil || first.GetContinuation() == "" {
		t.Fatalf("history holds one page, so there is no continuation to follow: %v %v", first, err)
	}
	next := proto.CloneOf(role.Query)
	next.Selector = &v1.ProofsGetRequest_Context{Context: &v1.ProofsGetRequest_ContextSelector{Section: "history"}}
	next.PageSize = 5
	next.Continuation = first.GetContinuation()
	page, err := f.store.ReadProofs(t.Context(), access, next)
	if err != nil || page.GetSnapshot() != role.Query.Snapshot || len(page.GetContext().GetEntries()) == 0 {
		t.Fatalf("following the history continuation as the guide states failed: %v %v", page, err)
	}
	for _, size := range []uint32{0, 4, 6} {
		wrong := proto.CloneOf(next)
		wrong.PageSize = size
		f.deny(t, access, wrong, proof.ErrStale)
	}
	gates := proto.CloneOf(next)
	gates.GetContext().Section = "gates"
	f.deny(t, access, gates, proof.ErrStale)
	root := proto.CloneOf(next)
	root.Root = foreign.root().Root
	f.deny(t, access, root, proof.ErrStale)
}

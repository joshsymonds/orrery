package store_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// The design and members the draft-edge tests build: draftedDesign holds firstDraft and secondDraft, both drafts, and
// proposedMember, a proposed contract.
const (
	draftedDesign  = "orrery-9c0d1e2/design-drafted"
	firstDraft     = "orrery-9c0d1e2/draft-first"
	secondDraft    = "orrery-9c0d1e2/draft-second"
	proposedMember = "orrery-9c0d1e2/contract-proposed"
)

// draftIn stores the draft id into design, written by contractWriter at at. An empty design joins none.
func draftIn(t *testing.T, s *store.Store, design, id string, at int64) {
	t.Helper()
	if err := s.DraftContract(t.Context(), store.ContractDraft{
		ID: id, Design: design, Repository: "/work/synthetic-repo", Title: "Draft " + id,
		Body: `{"id":"` + id + `"}`, Writer: contractWriter, Created: time.Unix(at, 0), Updated: time.Unix(at, 0),
	}); err != nil {
		t.Fatalf("DraftContract %s into %q: %v", id, design, err)
	}
}

// orderAfter records at at that contract starts after after in design, with reason.
func orderAfter(t *testing.T, s *store.Store, design, contract, after, reason string, at int64) {
	t.Helper()
	if err := s.AddDesignEdge(t.Context(), design, contract, after, reason, time.Unix(at, 0)); err != nil {
		t.Fatalf("AddDesignEdge %s after %s in %s: %v", contract, after, design, err)
	}
}

// edgesOf returns what each member of the design record starts after, its contracts and its drafts alike, by id. A
// member that starts after nothing has no entry.
func edgesOf(record store.DesignRecord) map[string][]store.DesignEdgeReason {
	edges := make(map[string][]store.DesignEdgeReason)
	for _, contract := range record.Contracts {
		if len(contract.StartsAfter) > 0 {
			edges[contract.ID] = contract.StartsAfter
		}
	}
	for _, draft := range record.Drafts {
		if len(draft.StartsAfter) > 0 {
			edges[draft.ID] = draft.StartsAfter
		}
	}
	return edges
}

// designEdges reads the design and returns its edges as edgesOf gives them.
func designEdges(t *testing.T, s *store.Store, design string) map[string][]store.DesignEdgeReason {
	t.Helper()
	record, err := s.Design(t.Context(), design)
	if err != nil {
		t.Fatalf("Design %s: %v", design, err)
	}
	return edgesOf(record)
}

// TestDesignEdgeJoinsDrafts asserts that AddDesignEdge records an edge with a draft on either side, from a draft to a
// draft and from a proposed contract to a draft, and that the design record and the Reader read each back on the
// member that starts after, a draft's on the draft with its After naming the same ids.
func TestDesignEdgeJoinsDrafts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openEpicCallStore(t)
	newDesign(t, s, draftedDesign)
	draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
	proposeInDesign(
		t, s, draftedDesign, proposedMember,
		designProposal("/work/synthetic-repo", "Proposed contract", contractProposedAt+10),
	)

	orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "it reads the first's table", contractProposedAt+20)
	orderAfter(t, s, draftedDesign, proposedMember, secondDraft, "", contractProposedAt+30)

	want := map[string][]store.DesignEdgeReason{
		secondDraft:    {{After: firstDraft, Reason: "it reads the first's table"}},
		proposedMember: {{After: secondDraft}},
	}
	got, err := s.Design(ctx, draftedDesign)
	if err != nil {
		t.Fatalf("Design: %v", err)
	}
	if edges := edgesOf(got); !reflect.DeepEqual(edges, want) {
		t.Fatalf("Design edges = %+v, want %+v", edges, want)
	}
	for _, draft := range got.Drafts {
		if draft.ID == secondDraft && !reflect.DeepEqual(draft.After, []string{firstDraft}) {
			t.Errorf("draft %s After = %v, want [%s]", secondDraft, draft.After, firstDraft)
		}
	}
	fromReader, err := store.NewReader(path).Design(ctx, draftedDesign)
	if err != nil {
		t.Fatalf("Reader.Design: %v", err)
	}
	if edges := edgesOf(fromReader); !reflect.DeepEqual(edges, want) {
		t.Fatalf("Reader.Design edges = %+v, want %+v", edges, want)
	}
}

// TestDesignEdgeOfDraftsRefused asserts the refusals AddDesignEdge still makes with a draft on a side: an edge that
// closes a cycle through drafts is ErrDesignCycle and names the cycle, a draft that joins no design is ErrDesignMember
// on either side, and a draft of another design is ErrDesignAcross. Each refused edge stores nothing.
func TestDesignEdgeOfDraftsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	const otherDesign, otherDraft = "orrery-9c0d1e2/design-other", "orrery-9c0d1e2/draft-other"
	const loneDraft = "orrery-9c0d1e2/draft-lone"
	newDesign(t, s, draftedDesign)
	newDesign(t, s, otherDesign)
	draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
	draftIn(t, s, otherDesign, otherDraft, contractProposedAt+10)
	draftIn(t, s, "", loneDraft, contractProposedAt+15)
	proposeInDesign(
		t, s, draftedDesign, proposedMember,
		designProposal("/work/synthetic-repo", "Proposed contract", contractProposedAt+20),
	)
	orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "", contractProposedAt+30)
	orderAfter(t, s, draftedDesign, proposedMember, secondDraft, "", contractProposedAt+40)
	at := time.Unix(contractProposedAt+50, 0)

	cycle := s.AddDesignEdge(ctx, draftedDesign, firstDraft, proposedMember, "", at)
	if !errors.Is(cycle, store.ErrDesignCycle) {
		t.Fatalf("AddDesignEdge closing a cycle through drafts = %v, want ErrDesignCycle", cycle)
	}
	path := strings.Join([]string{firstDraft, proposedMember, secondDraft, firstDraft}, " -> ")
	if !strings.Contains(cycle.Error(), path) {
		t.Errorf("cycle refusal %q does not name the path %q", cycle, path)
	}
	cases := []struct {
		name            string
		contract, after string
		want            error
	}{
		{"a draft starts after itself", firstDraft, firstDraft, store.ErrDesignCycle},
		{"a draft in no design starts after a draft", loneDraft, firstDraft, store.ErrDesignMember},
		{"a draft starts after a draft in no design", firstDraft, loneDraft, store.ErrDesignMember},
		{"a draft starts after a draft of another design", firstDraft, otherDraft, store.ErrDesignAcross},
		{"a draft of another design starts after a draft", otherDraft, firstDraft, store.ErrDesignMember},
	}
	for _, tc := range cases {
		err := s.AddDesignEdge(ctx, draftedDesign, tc.contract, tc.after, "", at)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	want := map[string][]store.DesignEdgeReason{
		secondDraft:    {{After: firstDraft}},
		proposedMember: {{After: secondDraft}},
	}
	if edges := designEdges(t, s, draftedDesign); !reflect.DeepEqual(edges, want) {
		t.Errorf("edges after the refusals = %+v, want %+v", edges, want)
	}
	if edges := designEdges(t, s, otherDesign); len(edges) != 0 {
		t.Errorf("edges of %s after the refusals = %+v, want none", otherDesign, edges)
	}
}

// TestDraftEdgesCarryToItsContract asserts that a draft proposed into its design keeps its edges on both sides, since
// the contract takes the draft's id: the edge it starts after, with its reason, is the contract's, and the edge that
// names it as a predecessor still names it.
func TestDraftEdgesCarryToItsContract(t *testing.T) {
	t.Parallel()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, draftedDesign)
	draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
	orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "it reads the first's table", contractProposedAt+10)
	want := map[string][]store.DesignEdgeReason{
		secondDraft: {{After: firstDraft, Reason: "it reads the first's table"}},
	}

	// The predecessor is proposed first: the draft that starts after it still names it.
	proposeInDesign(
		t, s, draftedDesign, firstDraft, designProposal("/work/synthetic-repo", "First", contractProposedAt+20),
	)
	if edges := designEdges(t, s, draftedDesign); !reflect.DeepEqual(edges, want) {
		t.Fatalf("edges once the predecessor is proposed = %+v, want %+v", edges, want)
	}

	proposeInDesign(
		t, s, draftedDesign, secondDraft, designProposal("/work/synthetic-repo", "Second", contractProposedAt+30),
	)
	record, err := s.Design(t.Context(), draftedDesign)
	if err != nil {
		t.Fatalf("Design: %v", err)
	}
	if len(record.Drafts) != 0 || len(record.Contracts) != 2 {
		t.Fatalf(
			"design holds %d drafts and %d contracts, want none and two",
			len(record.Drafts),
			len(record.Contracts),
		)
	}
	if edges := edgesOf(record); !reflect.DeepEqual(edges, want) {
		t.Fatalf("edges once both are proposed = %+v, want %+v", edges, want)
	}
	if after := record.Contracts[1].After; !reflect.DeepEqual(after, []string{firstDraft}) {
		t.Errorf("contract %s After = %v, want [%s]", secondDraft, after, firstDraft)
	}
}

// TestDraftEdgeRemoved asserts that RemoveDesignEdge deletes an edge between drafts, and refuses one that is not
// stored with ErrNoDesignEdge.
func TestDraftEdgeRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	newDesign(t, s, draftedDesign)
	draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
	orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "", contractProposedAt+10)
	maker := store.Maker{By: store.MakerConversation, Session: contractWriter}
	at := time.Unix(contractProposedAt+20, 0)

	if err := s.RemoveDesignEdge(ctx, draftedDesign, secondDraft, firstDraft, maker, at); err != nil {
		t.Fatalf("RemoveDesignEdge between drafts: %v", err)
	}
	if edges := designEdges(t, s, draftedDesign); len(edges) != 0 {
		t.Errorf("edges once removed = %+v, want none", edges)
	}
	if err := s.RemoveDesignEdge(ctx, draftedDesign, secondDraft, firstDraft, maker, at); !errors.Is(
		err, store.ErrNoDesignEdge,
	) {
		t.Errorf("RemoveDesignEdge of the removed edge = %v, want ErrNoDesignEdge", err)
	}
}

// TestDraftEdgesDeletedWhenItLeavesTheDesign asserts that a draft's edges, on both sides, are deleted in the write
// that takes it out of their design: a draft written again into another design or into none, and a draft proposed
// with no design. The edges of the members that stay are kept.
func TestDraftEdgesDeletedWhenItLeavesTheDesign(t *testing.T) {
	t.Parallel()
	const otherDesign, thirdDraft = "orrery-9c0d1e2/design-other", "orrery-9c0d1e2/draft-third"
	cases := []struct {
		name  string
		leave func(t *testing.T, s *store.Store)
	}{
		{"drafted again into another design", func(t *testing.T, s *store.Store) {
			t.Helper()
			draftIn(t, s, otherDesign, secondDraft, contractProposedAt+40)
		}},
		{"drafted again into no design", func(t *testing.T, s *store.Store) {
			t.Helper()
			draftIn(t, s, "", secondDraft, contractProposedAt+40)
		}},
		{"proposed with no design", func(t *testing.T, s *store.Store) {
			t.Helper()
			proposal := designProposal("/work/synthetic-repo", "Second", contractProposedAt+40)
			if err := s.ProposeContract(t.Context(), secondDraft, proposal); err != nil {
				t.Fatalf("ProposeContract %s: %v", secondDraft, err)
			}
		}},
		{"proposed into another design", func(t *testing.T, s *store.Store) {
			t.Helper()
			proposeInDesign(
				t, s, otherDesign, secondDraft,
				designProposal("/work/synthetic-repo", "Second", contractProposedAt+40),
			)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openEpicCallStore(t)
			newDesign(t, s, draftedDesign)
			newDesign(t, s, otherDesign)
			draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
			draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
			draftIn(t, s, draftedDesign, thirdDraft, contractProposedAt+10)
			orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "", contractProposedAt+20)
			orderAfter(t, s, draftedDesign, thirdDraft, secondDraft, "", contractProposedAt+25)
			orderAfter(t, s, draftedDesign, thirdDraft, firstDraft, "", contractProposedAt+30)

			tc.leave(t, s)

			want := map[string][]store.DesignEdgeReason{thirdDraft: {{After: firstDraft}}}
			if edges := designEdges(t, s, draftedDesign); !reflect.DeepEqual(edges, want) {
				t.Errorf("edges of the design it left = %+v, want %+v", edges, want)
			}
			if edges := designEdges(t, s, otherDesign); len(edges) != 0 {
				t.Errorf("edges of the other design = %+v, want none", edges)
			}
		})
	}
}

// TestDraftRewrittenInItsDesignKeepsItsEdges asserts that writing a draft again into the same design, as each
// contract_draft of a draft under revision does, keeps its edges on both sides.
func TestDraftRewrittenInItsDesignKeepsItsEdges(t *testing.T) {
	t.Parallel()
	s, _ := openEpicCallStore(t)
	const thirdDraft = "orrery-9c0d1e2/draft-third"
	newDesign(t, s, draftedDesign)
	draftIn(t, s, draftedDesign, firstDraft, contractProposedAt)
	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+5)
	draftIn(t, s, draftedDesign, thirdDraft, contractProposedAt+10)
	orderAfter(t, s, draftedDesign, secondDraft, firstDraft, "why", contractProposedAt+20)
	orderAfter(t, s, draftedDesign, thirdDraft, secondDraft, "", contractProposedAt+25)

	draftIn(t, s, draftedDesign, secondDraft, contractProposedAt+40)

	want := map[string][]store.DesignEdgeReason{
		secondDraft: {{After: firstDraft, Reason: "why"}},
		thirdDraft:  {{After: secondDraft}},
	}
	if edges := designEdges(t, s, draftedDesign); !reflect.DeepEqual(edges, want) {
		t.Errorf("edges once the draft is written again = %+v, want %+v", edges, want)
	}
}

// TestDesignHeldEpicWaitsOnADraftPredecessor asserts that a contract accepted after a predecessor that is still a
// draft has its epic stored held, that HeldEpics reads the predecessor as a draft since the draft was first written,
// with no epic, which has stopped short of shipping, and that once the draft is proposed the held epic reads it by
// its contract's state and still has no shipped predecessor.
func TestDesignHeldEpicWaitsOnADraftPredecessor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openEpicCallStore(t)
	const predecessor = "orrery-7a8b9c0/draft-predecessor"
	newDesign(t, s, heldDesign)
	draftIn(t, s, heldDesign, predecessor, contractProposedAt)
	// The draft is written again later: it reads as a draft since it was first written.
	draftIn(t, s, heldDesign, predecessor, contractProposedAt+5)
	proposeAcceptInDesign(t, s, heldContract, "Held contract", contractProposedAt+20)
	orderAfter(t, s, heldDesign, heldContract, predecessor, "", contractProposedAt+40)

	if err := s.CreateContractEpic(ctx, contractEpicRow(heldContract, contractProposedAt+60), 1); err != nil {
		t.Fatalf("CreateContractEpic: %v", err)
	}
	row, err := s.Epic(ctx, heldContract)
	if err != nil {
		t.Fatalf("Epic %s: %v", heldContract, err)
	}
	if row.Phase != store.PhaseHeld {
		t.Fatalf("epic phase after a draft predecessor = %q, want %q", row.Phase, store.PhaseHeld)
	}
	wantDraft := store.HeldPredecessor{
		Contract: predecessor, ContractState: store.ContractDraftState, StateAt: time.Unix(contractProposedAt, 0),
	}
	if got := heldPredecessors(t, s); !reflect.DeepEqual(got, []store.HeldPredecessor{wantDraft}) {
		t.Fatalf("predecessors while it is a draft = %+v, want %+v", got, wantDraft)
	}
	if !store.PredecessorStoppedShort(wantDraft) {
		t.Errorf("a draft predecessor reads as under way, want stopped short: it has no epic")
	}

	proposeInDesign(
		t, s, heldDesign, predecessor, designProposal("/work/synthetic-repo", "Predecessor", contractProposedAt+80),
	)
	wantProposed := store.HeldPredecessor{
		Contract: predecessor, ContractState: store.ContractProposed, StateAt: time.Unix(contractProposedAt+80, 0),
	}
	if got := heldPredecessors(t, s); !reflect.DeepEqual(got, []store.HeldPredecessor{wantProposed}) {
		t.Fatalf("predecessors once it is proposed = %+v, want %+v", got, wantProposed)
	}
	record, err := s.Design(ctx, heldDesign)
	if err != nil {
		t.Fatalf("Design: %v", err)
	}
	if record.State != "held: a predecessor stopped short" {
		t.Errorf("design state = %q, want the held phrase", record.State)
	}
}

// heldPredecessors returns the predecessors of the one held epic the store holds.
func heldPredecessors(t *testing.T, s *store.Store) []store.HeldPredecessor {
	t.Helper()
	held, err := s.HeldEpics(t.Context())
	if err != nil {
		t.Fatalf("HeldEpics: %v", err)
	}
	if len(held) != 1 {
		t.Fatalf("held epics = %+v, want one", held)
	}
	return held[0].Predecessors
}

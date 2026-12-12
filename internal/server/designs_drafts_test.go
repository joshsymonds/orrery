package server_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store"
)

// The ids of the drafts the draft tests write in the design of two. Alpha and gamma are drafted at the same time and
// beta later, so the drafts are served alpha, gamma, beta: by created, then by id.
const (
	draftAlphaID = "synthetic-repo/alpha"
	draftBetaID  = "synthetic-repo/beta"
	draftGammaID = "synthetic-repo/gamma"
)

// draftTestBody returns the stored body of a draft with id titled title at care: the EpicContract in protobuf JSON that
// the contract stage writes.
func draftTestBody(t *testing.T, id, title, care string) string {
	t.Helper()
	encoded, err := protojson.Marshal(contractTestBody(id, title, care))
	if err != nil {
		t.Fatalf("Marshal body of draft %s: %v", id, err)
	}
	return string(encoded)
}

// seedDraft stores draft as a draft of the design of two in st.
func seedDraft(t *testing.T, st *store.Store, draft store.ContractDraft) {
	t.Helper()
	if err := st.DraftContract(t.Context(), draft); err != nil {
		t.Fatalf("DraftContract %s: %v", draft.ID, err)
	}
}

// checkDesignServed checks that Designs.List and Designs.Get of the client serve want, as the only design.
func checkDesignServed(t *testing.T, client orreryv1connect.DesignsClient, want *orreryv1.Design) {
	t.Helper()
	list, err := client.List(t.Context(), connect.NewRequest(&orreryv1.DesignsListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	wantList := &orreryv1.DesignsListResponse{Designs: []*orreryv1.Design{want}}
	if !proto.Equal(list.Msg, wantList) {
		t.Fatalf("List = %v, want %v", list.Msg, wantList)
	}
	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designTwoID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	wantGet := &orreryv1.DesignsGetResponse{Design: want}
	if !proto.Equal(get.Msg, wantGet) {
		t.Fatalf("Get = %v, want %v", get.Msg, wantGet)
	}
}

// TestDesignDraftsServedListAndGet checks that a design's drafts are served by List and Get in the design's drafts,
// each with its body, words and care, after the design's contracts and in created then id order. The contracts hold
// no draft, and a draft carries no start-order position.
func TestDesignDraftsServedListAndGet(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignOfTwo(t, st)
	beta := store.ContractDraft{
		ID: draftBetaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic beta",
		Body: draftTestBody(t, draftBetaID, "Synthetic beta", "severe"), Words: "Synthetic beta words.",
		Writer: designSession, Created: time.Unix(designTime+60, 0), Updated: time.Unix(designTime+90, 0),
	}
	gamma := store.ContractDraft{
		ID: draftGammaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic gamma",
		Body: draftTestBody(t, draftGammaID, "Synthetic gamma", "limited"), Words: "Synthetic gamma words.",
		Writer: designSession, Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+30, 0),
	}
	alpha := store.ContractDraft{
		ID: draftAlphaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic alpha",
		Body: draftTestBody(t, draftAlphaID, "Synthetic alpha", "serious"), Words: "Synthetic alpha words.",
		Writer: designSession, Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+40, 0),
	}
	for _, draft := range []store.ContractDraft{beta, gamma, alpha} {
		seedDraft(t, st, draft)
	}
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))

	want := wantDesignOfTwo()
	want.Drafts = []*orreryv1.DesignDraft{
		{
			Id: draftAlphaID, Title: "Synthetic alpha", Repository: "/synthetic/repo", Care: "serious",
			Body: alpha.Body, Words: "Synthetic alpha words.", Writer: designSession,
			Created: designTime + 30, Updated: designTime + 40,
		},
		{
			Id: draftGammaID, Title: "Synthetic gamma", Repository: "/synthetic/repo", Care: "limited",
			Body: gamma.Body, Words: "Synthetic gamma words.", Writer: designSession,
			Created: designTime + 30, Updated: designTime + 30,
		},
		{
			Id: draftBetaID, Title: "Synthetic beta", Repository: "/synthetic/repo", Care: "severe",
			Body: beta.Body, Words: "Synthetic beta words.", Writer: designSession,
			Created: designTime + 60, Updated: designTime + 90,
		},
	}
	checkDesignServed(t, client, want)
}

// TestDesignDraftsServedProposedUnderSameID checks that proposing a draft under its own id removes it from the design's
// drafts and adds the proposed contract at its position after the design's contracts.
func TestDesignDraftsServedProposedUnderSameID(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignOfTwo(t, st)
	alpha := store.ContractDraft{
		ID: draftAlphaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic alpha",
		Body: draftTestBody(t, draftAlphaID, "Synthetic alpha", "serious"), Words: "Synthetic alpha words.",
		Writer: designSession, Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+30, 0),
	}
	seedDraft(t, st, alpha)
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))

	drafted := wantDesignOfTwo()
	drafted.Drafts = []*orreryv1.DesignDraft{{
		Id: draftAlphaID, Title: "Synthetic alpha", Repository: "/synthetic/repo", Care: "serious",
		Body: alpha.Body, Words: "Synthetic alpha words.", Writer: designSession,
		Created: designTime + 30, Updated: designTime + 30,
	}}
	checkDesignServed(t, client, drafted)

	proposal := contractTestVersion(t, contractTestBody(draftAlphaID, "Synthetic alpha", "serious"), 1,
		designSession, "Synthetic proposal.", designTime+120, nil)
	if err := st.ProposeContractInDesign(t.Context(), designTwoID, draftAlphaID, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign draft: %v", err)
	}
	proposed := wantDesignOfTwo()
	proposed.State = "drafting: 0 of 3 accepted"
	proposed.Contracts = append(proposed.Contracts, &orreryv1.DesignContract{
		Id: draftAlphaID, Title: "Synthetic alpha", Repository: "/synthetic/repo", State: "proposed", Position: 3,
	})
	checkDesignServed(t, client, proposed)
}

// TestDesignDraftsServedCareOfUnreadableBody checks that a draft whose body does not decode is served with care "" and
// its body as stored, that a body with a field the EpicContract does not have still gives its care, and that neither
// fails the design's List.
func TestDesignDraftsServedCareOfUnreadableBody(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignOfTwo(t, st)
	unreadable := store.ContractDraft{
		ID: draftAlphaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic alpha",
		Body: "not an EpicContract", Words: "Synthetic alpha words.", Writer: designSession,
		Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+30, 0),
	}
	unknownField := store.ContractDraft{
		ID: draftGammaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic gamma",
		Body:  `{"id":"synthetic-repo/gamma","care":"limited","unknownField":"synthetic"}`,
		Words: "Synthetic gamma words.", Writer: designSession,
		Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+30, 0),
	}
	seedDraft(t, st, unreadable)
	seedDraft(t, st, unknownField)
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))

	want := wantDesignOfTwo()
	want.Drafts = []*orreryv1.DesignDraft{
		{
			Id: draftAlphaID, Title: "Synthetic alpha", Repository: "/synthetic/repo", Care: "",
			Body: "not an EpicContract", Words: "Synthetic alpha words.", Writer: designSession,
			Created: designTime + 30, Updated: designTime + 30,
		},
		{
			Id: draftGammaID, Title: "Synthetic gamma", Repository: "/synthetic/repo", Care: "limited",
			Body: unknownField.Body, Words: "Synthetic gamma words.", Writer: designSession,
			Created: designTime + 30, Updated: designTime + 30,
		},
	}
	checkDesignServed(t, client, want)
}

// TestDesignDraftsServedWithWhatTheyStartAfter checks that List and Get serve a draft with the contracts and drafts it
// starts after, each with its reason, and serve a proposed contract that starts after a draft with that draft's id.
func TestDesignDraftsServedWithWhatTheyStartAfter(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedDesignOfTwo(t, st)
	alpha := store.ContractDraft{
		ID: draftAlphaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic alpha",
		Body: draftTestBody(t, draftAlphaID, "Synthetic alpha", "serious"), Words: "Synthetic alpha words.",
		Writer: designSession, Created: time.Unix(designTime+30, 0), Updated: time.Unix(designTime+30, 0),
	}
	beta := store.ContractDraft{
		ID: draftBetaID, Design: designTwoID, Repository: "/synthetic/repo", Title: "Synthetic beta",
		Body: draftTestBody(t, draftBetaID, "Synthetic beta", "severe"), Words: "Synthetic beta words.",
		Writer: designSession, Created: time.Unix(designTime+60, 0), Updated: time.Unix(designTime+60, 0),
	}
	seedDraft(t, st, alpha)
	seedDraft(t, st, beta)
	edges := []struct{ contract, after, reason string }{
		{draftAlphaID, designFirstID, "Synthetic reason one."},
		{draftBetaID, draftAlphaID, ""},
		{designSecondID, draftBetaID, "Synthetic reason two."},
	}
	for i, edge := range edges {
		if err := st.AddDesignEdge(
			t.Context(), designTwoID, edge.contract, edge.after, edge.reason, time.Unix(designTime+90+int64(i), 0),
		); err != nil {
			t.Fatalf("AddDesignEdge %s after %s: %v", edge.contract, edge.after, err)
		}
	}
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))

	want := wantDesignOfTwo()
	want.Contracts[1].After = []string{designFirstID, draftBetaID}
	want.Contracts[1].StartsAfter = []*orreryv1.DesignStartAfter{
		{After: designFirstID}, {After: draftBetaID, Reason: "Synthetic reason two."},
	}
	want.Drafts = []*orreryv1.DesignDraft{
		{
			Id: draftAlphaID, Title: "Synthetic alpha", Repository: "/synthetic/repo", Care: "serious",
			Body: alpha.Body, Words: "Synthetic alpha words.", Writer: designSession,
			Created: designTime + 30, Updated: designTime + 30,
			After:       []string{designFirstID},
			StartsAfter: []*orreryv1.DesignStartAfter{{After: designFirstID, Reason: "Synthetic reason one."}},
		},
		{
			Id: draftBetaID, Title: "Synthetic beta", Repository: "/synthetic/repo", Care: "severe",
			Body: beta.Body, Words: "Synthetic beta words.", Writer: designSession,
			Created: designTime + 60, Updated: designTime + 60,
			After:       []string{draftAlphaID},
			StartsAfter: []*orreryv1.DesignStartAfter{{After: draftAlphaID}},
		},
	}
	checkDesignServed(t, client, want)
}

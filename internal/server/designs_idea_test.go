package server_test

import (
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The idea the idea test stores on the design of two: its text, the unix seconds of its two owner messages, the
// sessions row that wrote it and the unix seconds it was written.
const (
	designIdeaText    = "Synthetic ask, as the Director judges it."
	designIdeaSession = "synthetic-idea-writer"
	designIdeaFirst   = 1_700_000_100
	designIdeaSecond  = 1_700_000_250
	designIdeaAt      = 1_700_000_300
)

// wantDesignIdea checks that design serves the idea the idea test stores: its text, its messages' unix seconds, its
// writer and the unix seconds it was written. It fails the test on any other value.
func wantDesignIdea(t *testing.T, design *orreryv1.Design) {
	t.Helper()
	if design.GetIdea() != designIdeaText {
		t.Errorf("idea of %s = %q, want %q", design.GetId(), design.GetIdea(), designIdeaText)
	}
	if want := []int64{designIdeaFirst, designIdeaSecond}; !slices.Equal(design.GetIdeaMessages(), want) {
		t.Errorf("idea messages of %s = %v, want %v", design.GetId(), design.GetIdeaMessages(), want)
	}
	if design.GetIdeaWriter() != designIdeaSession {
		t.Errorf("idea writer of %s = %q, want %q", design.GetId(), design.GetIdeaWriter(), designIdeaSession)
	}
	if design.GetIdeaTime() != designIdeaAt {
		t.Errorf("idea time of %s = %d, want %d", design.GetId(), design.GetIdeaTime(), designIdeaAt)
	}
}

// TestDesignIdeaStoredGetServesIdea checks that Designs.Get and Designs.List serve a design's idea, the unix seconds of
// its messages, the session that wrote it and the time it was written, as the store holds them.
func TestDesignIdeaStoredGetServesIdea(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	if err := st.CreateDesign(t.Context(), store.Design{
		ID: designTwoID, Title: designTwoTitle, Conversation: designSession, Created: time.Unix(designTime, 0),
		Idea: store.DesignIdea{
			Text:     designIdeaText,
			Messages: []time.Time{time.Unix(designIdeaFirst, 0), time.Unix(designIdeaSecond, 0)},
			Writer:   designIdeaSession,
			At:       time.Unix(designIdeaAt, 0),
		},
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	client := designsClient(t, contractsHandler(t, store.NewReader(path), nil))

	get, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.DesignsGetRequest{Id: designTwoID}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	wantDesignIdea(t, get.Msg.GetDesign())

	list, err := client.List(t.Context(), connect.NewRequest(&orreryv1.DesignsListRequest{}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list.Msg.GetDesigns()) != 1 {
		t.Fatalf("List = %d designs, want the one design of two", len(list.Msg.GetDesigns()))
	}
	wantDesignIdea(t, list.Msg.GetDesigns()[0])
}

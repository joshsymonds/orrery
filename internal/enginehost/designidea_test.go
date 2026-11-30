package enginehost

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The unix seconds the idea tests use: two owner messages, and the time a later idea is written, which the fake clock
// of a replacing service reads.
const (
	designIdeaFirstMessage  int64 = 1700005100
	designIdeaSecondMessage int64 = 1700005200
	designIdeaLater         int64 = 1700009000
)

// designIdeaWriter is the sessions row id of the second headless session the idea tests write an idea from.
const designIdeaWriter = "engine-2"

// setIdeaRequest returns the SetDesignIdea request that gives design id the idea text and the messages at the unix
// seconds given, from the headless session.
func setIdeaRequest(id, text string, messages ...int64) *connect.Request[v1.SetDesignIdeaRequest] {
	req := connect.NewRequest(&v1.SetDesignIdeaRequest{Design: id, Idea: text, Messages: messages})
	headlessCaller(req.Header())
	return req
}

// designIdeaService returns the Designs service over st, whose clock reads now.
func designIdeaService(st *store.Store, now func() time.Time) *designService {
	return &designService{designs: &Designs{Store: st, Now: now}}
}

// wantIdea checks that the store holds want as the idea of design id. It fails the test on error.
func wantIdea(t *testing.T, st *store.Store, id string, want store.DesignIdea) {
	t.Helper()
	record, err := st.Design(t.Context(), id)
	if err != nil {
		t.Fatalf("Design %s: %v", id, err)
	}
	if !reflect.DeepEqual(record.Idea, want) {
		t.Errorf("idea of %s = %+v, want %+v", id, record.Idea, want)
	}
}

// TestDesignIdeaStoredCreateRefusesBlank checks that CreateDesign refuses a blank idea as InvalidArgument, naming the
// idea, and that a refused design is stored nowhere.
func TestDesignIdeaStoredCreateRefusesBlank(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)

	for _, idea := range []string{"", "  "} {
		req := connect.NewRequest(&v1.CreateDesignRequest{Id: "design-blank-idea", Title: "Design one", Idea: idea})
		headlessCaller(req.Header())
		_, err := server.designs.CreateDesign(t.Context(), req)
		wantContractRefusal(t, err, connect.CodeInvalidArgument, "idea: empty")
	}
	if _, err := st.Design(t.Context(), "design-blank-idea"); !errors.Is(err, store.ErrNoDesign) {
		t.Errorf("Design after the refused creates: %v, want ErrNoDesign", err)
	}
}

// TestDesignIdeaStoredCreateStoresIdea checks that CreateDesign stores the request's idea, the times of its messages,
// the headless session as its writer and the clock's time.
func TestDesignIdeaStoredCreateStoresIdea(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)

	req := connect.NewRequest(&v1.CreateDesignRequest{
		Id: "design-idea", Title: "Design one", Idea: "Synthetic ask.",
		Messages: []int64{designIdeaFirstMessage, designIdeaSecondMessage},
	})
	headlessCaller(req.Header())
	if _, err := server.designs.CreateDesign(t.Context(), req); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	wantIdea(t, st, "design-idea", store.DesignIdea{
		Text:     "Synthetic ask.",
		Messages: []time.Time{time.Unix(designIdeaFirstMessage, 0), time.Unix(designIdeaSecondMessage, 0)},
		Writer:   contractTestHeadless,
		At:       designTestAt(),
	})
}

// TestDesignIdeaStoredSetReplacesIdea checks that SetDesignIdea replaces a design's idea, its messages, its writer and
// its time with the request's, and that the writer is the session that made the call.
func TestDesignIdeaStoredSetReplacesIdea(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, "design-idea", "Design one")
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: designIdeaWriter, Dir: "/work/engine-two"},
	}, designTestAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	req := setIdeaRequest("design-idea", "Synthetic revised ask.", designIdeaSecondMessage)
	req.Header().Set(protocol.HeaderSession, designIdeaWriter)
	later := designIdeaService(st, func() time.Time { return time.Unix(designIdeaLater, 0) })
	reply, err := later.SetDesignIdea(t.Context(), req)
	if err != nil {
		t.Fatalf("SetDesignIdea: %v", err)
	}
	if got := reply.Msg.GetDesign().GetId(); got != "design-idea" {
		t.Errorf("SetDesignIdea reply design = %q, want design-idea", got)
	}
	wantIdea(t, st, "design-idea", store.DesignIdea{
		Text:     "Synthetic revised ask.",
		Messages: []time.Time{time.Unix(designIdeaSecondMessage, 0)},
		Writer:   designIdeaWriter,
		At:       time.Unix(designIdeaLater, 0),
	})
}

// TestDesignIdeaStoredSetOnEarlierDesign checks that SetDesignIdea sets the idea of a design created before the idea
// was stored, which holds the zero idea.
func TestDesignIdeaStoredSetOnEarlierDesign(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	if err := st.CreateDesign(t.Context(), store.Design{
		ID: "design-earlier", Title: "Design earlier", Conversation: contractTestHeadless, Created: designTestAt(),
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	wantIdea(t, st, "design-earlier", store.DesignIdea{})

	reply, err := server.designs.SetDesignIdea(t.Context(), setIdeaRequest(
		"design-earlier", "Synthetic ask.", designIdeaFirstMessage,
	))
	if err != nil {
		t.Fatalf("SetDesignIdea: %v", err)
	}
	if got := reply.Msg.GetDesign().GetId(); got != "design-earlier" {
		t.Errorf("SetDesignIdea reply design = %q, want design-earlier", got)
	}
	wantIdea(t, st, "design-earlier", store.DesignIdea{
		Text:     "Synthetic ask.",
		Messages: []time.Time{time.Unix(designIdeaFirstMessage, 0)},
		Writer:   contractTestHeadless,
		At:       designTestAt(),
	})
}

// TestDesignIdeaStoredSetWritesLog checks that SetDesignIdea appends an 'idea written' line to the design's log, made by
// the conversation of the caller's session, with the idea as its words and the fake clock's time.
func TestDesignIdeaStoredSetWritesLog(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, "design-log", "Design one")

	if _, err := server.designs.SetDesignIdea(t.Context(), setIdeaRequest(
		"design-log", "Synthetic ask.", designIdeaFirstMessage,
	)); err != nil {
		t.Fatalf("SetDesignIdea: %v", err)
	}
	wantDesignLog(t, st, "design-log", []store.DesignLogLine{
		{
			Design: "design-log", Seq: 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "created", IDs: []string{"design-log"}, Words: designTestIdea,
		},
		{
			Design: "design-log", Seq: 2, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
			Session: contractTestHeadless, What: "idea written", IDs: []string{"design-log"}, Words: "Synthetic ask.",
		},
	})
}

// TestDesignIdeaStoredSetRefuses checks that SetDesignIdea refuses a blank idea as InvalidArgument, naming the idea, and
// a design no one holds as not found, and that the refused idea is stored nowhere.
func TestDesignIdeaStoredSetRefuses(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, "design-held", "Design one")

	_, err := server.designs.SetDesignIdea(t.Context(), setIdeaRequest("design-held", " ", designIdeaFirstMessage))
	wantContractRefusal(t, err, connect.CodeInvalidArgument, "idea: empty")

	_, err = server.designs.SetDesignIdea(t.Context(), setIdeaRequest("design-missing", "Synthetic ask."))
	wantContractRefusal(t, err, connect.CodeNotFound, "design not found")
	if _, err = st.Design(t.Context(), "design-missing"); !errors.Is(err, store.ErrNoDesign) {
		t.Errorf("Design design-missing after the refusal: %v, want ErrNoDesign", err)
	}

	wantIdea(t, st, "design-held", store.DesignIdea{
		Text:   designTestIdea,
		Writer: contractTestHeadless,
		At:     designTestAt(),
	})
}

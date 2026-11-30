package enginehost

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// designLifeEvents returns the engine_design events of session in the store at path, oldest first.
func designLifeEvents(t *testing.T, path, session string) []store.EngineEvent {
	t.Helper()
	var events []store.EngineEvent
	for _, event := range historyOf(t, path, session).Events {
		if event.Kind == store.EventEngineDesign {
			events = append(events, event)
		}
	}
	return events
}

// wantDesignLifeEvent checks that the engine_design events of session in the store at path are before plus one event,
// stamped at at, whose payload is want. It fails the test on any other count.
func wantDesignLifeEvent(
	t *testing.T, path, session string, before []store.EngineEvent, want *orreryv1.EngineDesign, at int64,
) {
	t.Helper()
	after := designLifeEvents(t, path, session)
	if len(after) != len(before)+1 {
		t.Fatalf("engine_design events of %s = %d, want %d", session, len(after), len(before)+1)
	}
	event := after[len(after)-1]
	if event.At != at {
		t.Errorf("engine_design event at %d, want the line's time %d", event.At, at)
	}
	var got orreryv1.EngineDesign
	if err := protojson.Unmarshal([]byte(event.Payload), &got); err != nil {
		t.Fatalf("decode engine_design payload %s: %v", event.Payload, err)
	}
	if !proto.Equal(&got, want) {
		t.Errorf("engine_design payload = %v, want %v", &got, want)
	}
}

// TestDesignLifeLoggedCreateLogsCreated checks that CreateDesign appends a 'created' line to the new design's log, made
// by the conversation of the caller's session, with the idea as its words and the clock's time, and that the line
// raises one engine_design event to that conversation.
func TestDesignLifeLoggedCreateLogsCreated(t *testing.T) {
	t.Parallel()
	st, path := paneCallerStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	before := designLifeEvents(t, path, contractTestHeadless)

	createDesign(t, server.designs, "design-life", "Design life")

	line := store.DesignLogLine{
		Design: "design-life", Seq: 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
		Session: contractTestHeadless, What: "created", IDs: []string{"design-life"}, Words: designTestIdea,
	}
	wantDesignLog(t, st, "design-life", []store.DesignLogLine{line})
	wantDesignLifeEvent(t, path, contractTestHeadless, before, &orreryv1.EngineDesign{
		Design: "design-life", What: "created", Ids: []string{"design-life"}, Words: designTestIdea,
		Maker: &orreryv1.RecordMaker{Kind: store.LogMakerConversation}, Session: contractTestHeadless,
	}, line.At)
}

// TestDesignLifeLoggedOrderLogsOrdered checks that OrderDesign appends one 'ordered' line naming the contract and then
// each contract it starts after, in request order, made by the conversation of the caller's session with no words, and
// that the line raises one engine_design event to that conversation. An order with no after stores no edge and logs
// nothing.
func TestDesignLifeLoggedOrderLogsOrdered(t *testing.T) {
	t.Parallel()
	st, path := paneCallerStore(t)
	seedContractSessions(t, st)
	server := startDesignServer(t, st)
	createDesign(t, server.designs, "design-life", "Design life")
	const (
		first  = "synthetic-repo-3d4e5f6/life-first"
		second = "synthetic-repo-4e5f6a7/life-second"
		third  = "synthetic-repo-5f6a7b8/life-third"
	)
	storeDesignTestContract(t, st, "design-life", first)
	storeDesignTestContract(t, st, "design-life", second)
	storeDesignTestContract(t, st, "design-life", third)
	created := store.DesignLogLine{
		Design: "design-life", Seq: 1, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
		Session: contractTestHeadless, What: "created", IDs: []string{"design-life"}, Words: designTestIdea,
	}
	before := designLifeEvents(t, path, contractTestHeadless)

	req := connect.NewRequest(&v1.OrderDesignRequest{
		Design: "design-life", Contract: third, After: []string{first, second},
	})
	headlessCaller(req.Header())
	if _, err := server.designs.OrderDesign(t.Context(), req); err != nil {
		t.Fatalf("OrderDesign: %v", err)
	}

	ordered := store.DesignLogLine{
		Design: "design-life", Seq: 2, At: designTestAt().Unix(), Maker: store.LogMakerConversation,
		Session: contractTestHeadless, What: "ordered", IDs: []string{third, first, second},
	}
	wantDesignLog(t, st, "design-life", []store.DesignLogLine{created, ordered})
	wantDesignLifeEvent(t, path, contractTestHeadless, before, &orreryv1.EngineDesign{
		Design: "design-life", What: "ordered", Ids: []string{third, first, second},
		Maker: &orreryv1.RecordMaker{Kind: store.LogMakerConversation}, Session: contractTestHeadless,
	}, ordered.At)

	empty := connect.NewRequest(&v1.OrderDesignRequest{Design: "design-life", Contract: first})
	headlessCaller(empty.Header())
	if _, err := server.designs.OrderDesign(t.Context(), empty); err != nil {
		t.Fatalf("OrderDesign with no after: %v", err)
	}
	wantDesignLog(t, st, "design-life", []store.DesignLogLine{created, ordered})
}

// failingDesignAppendStore is a design store whose design log appends all fail.
type failingDesignAppendStore struct{ *store.Store }

// AppendDesignLog fails with a fixed error and stores nothing.
func (failingDesignAppendStore) AppendDesignLog(context.Context, store.DesignLogLine) error {
	return errors.New("synthetic append failure")
}

// TestDesignLifeLoggedAppendFailureAnswersInternal checks that CreateDesign and OrderDesign answer internal when their
// design log append fails, as the store's other failed writes are answered.
func TestDesignLifeLoggedAppendFailureAnswersInternal(t *testing.T) {
	t.Parallel()
	st, _ := paneCallerStore(t)
	seedContractSessions(t, st)
	server := &designService{designs: &Designs{Store: failingDesignAppendStore{st}, Now: designTestAt}}

	_, err := server.CreateDesign(t.Context(), designCreate("design-fail", "Design fail"))
	if code := connect.CodeOf(err); err == nil || code != connect.CodeInternal {
		t.Fatalf("CreateDesign with a failed log append: error %v (code %v), want code %v",
			err, code, connect.CodeInternal)
	}

	const (
		first  = "synthetic-repo-6a7b8c9/fail-first"
		second = "synthetic-repo-7b8c9d0/fail-second"
	)
	storeDesignTestContract(t, st, "design-fail", first)
	storeDesignTestContract(t, st, "design-fail", second)
	order := connect.NewRequest(&v1.OrderDesignRequest{Design: "design-fail", Contract: second, After: []string{first}})
	headlessCaller(order.Header())
	_, err = server.OrderDesign(t.Context(), order)
	if code := connect.CodeOf(err); err == nil || code != connect.CodeInternal {
		t.Fatalf("OrderDesign with a failed log append: error %v (code %v), want code %v",
			err, code, connect.CodeInternal)
	}
}

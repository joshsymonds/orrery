package server

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientsend"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestJoinedShipper(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	defer closeStore(t, s)
	a, b, virtual := protocol.ServiceID("a"), protocol.ServiceID("b"), protocol.ServiceID("virtual")
	ctx := t.Context()
	for i, id := range []string{"one", "two"} {
		msg := store.ClientMessage{
			ID:        id,
			Device:    "device",
			DeviceSeq: int64(i + 1),
			Kind:      store.ServiceSay,
			Target:    clientsend.SessionTarget(virtual),
			Body:      []byte(`{"say":{"text":"continue"}}`),
			Received:  sessionFeedAt,
			State:     "sent",
			StateAt:   sessionFeedAt,
		}
		if _, _, err := s.StoreClientMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	sessionFeedApply(
		t,
		s,
		sessionFeedAt,
		store.EngineAdd{ID: b, Kind: store.KindService, State: "idle"},
		store.EnginePrompt{ID: b, PromptID: "one", Text: "first", Sender: store.PromptSenderOwner, OwnerVerified: true},
		store.EngineAdd{ID: a, Kind: store.KindService, State: "idle"},
		store.EnginePrompt{
			ID:            a,
			PromptID:      "two",
			Text:          "second",
			Sender:        store.PromptSenderOwner,
			OwnerVerified: true,
		},
		store.ServiceReply{ID: b, Message: "one", Text: "third"},
	)
	p := &scriptedProjection{wantID: a, response: &enginev1.ProjectResponse{Threads: []*v1.HeadlessSession{{Id: a}}}}
	w := sessionWatch{id: a, reader: store.NewReader(path), threads: p, now: time.Now, limit: 2}
	step := func(w *sessionWatch) *v1.SessionsWatchConversationResponse {
		t.Helper()
		m, changed, err := w.step(ctx)
		if err != nil || !changed {
			t.Fatalf("step %v changed %v: %v", m, changed, err)
		}
		return m
	}
	before := step(&w)
	if before.Seq != 4 || len(before.Items) != 1 {
		t.Fatal(before)
	}
	p.response.HistoryIds = []string{a, b, virtual}
	joined := step(&w)
	if !joined.Reset_ || joined.Seq != 5 || joined.Oldest != 4 || joined.State.GetOrigin() != "first" ||
		len(joined.Items) != 2 ||
		joined.Items[0].Message != "two" ||
		joined.Items[1].Text != "third" {
		t.Fatal(joined)
	}
	server := sessionsServer{reader: w.reader, threads: p}
	older, err := server.Older(
		ctx,
		connect.NewRequest(&v1.SessionsOlderRequest{Id: a, Before: joined.Oldest, Limit: 1}),
	)
	if err != nil || older.Msg.More || older.Msg.Oldest != 2 || len(older.Msg.Items) != 1 ||
		older.Msg.Items[0].Message != "one" {
		t.Fatal(older, err)
	}
	sessionFeedApply(t, s, sessionFeedAt, store.ServiceReply{ID: a, Message: "two", Text: "fourth"})
	live := step(&w)
	if live.Reset_ || live.Seq != 6 || len(live.Items) != 1 || live.Items[0].Text != "fourth" {
		t.Fatal(live)
	}
	for _, id := range []string{a, virtual} {
		p.wantID = id
		p.response.Threads[0].Id = id
		resumed := step(&sessionWatch{id: id, reader: w.reader, threads: p, now: time.Now, limit: 4, after: before.Seq})
		if !resumed.Reset_ || resumed.Transcript != id || resumed.Seq != 6 || resumed.Oldest != 2 ||
			len(resumed.Items) != 4 ||
			resumed.Items[0].Message != "one" {
			t.Fatal(resumed)
		}
	}
}

func TestJoinedShipperFeed(t *testing.T) {
	t.Parallel()
	a, b := protocol.ServiceID("a"), protocol.ServiceID("b")
	p := &scriptedProjection{
		wantID:   a,
		response: &enginev1.ProjectResponse{Threads: []*v1.HeadlessSession{{Id: a}}, HistoryIds: []string{a, b}},
	}
	rig := sessionFeedWithThreads(t, p)
	st := sessionFeedOpen(t, rig, a)
	if m := sessionFeedNext(t, st); !m.Reset_ || m.Seq != 0 {
		t.Fatal(m)
	}
	call := <-rig.changes.calls
	sessionFeedApply(
		t,
		rig.store,
		sessionFeedAt,
		store.EngineAdd{ID: b, Kind: store.KindService, State: "idle"},
		store.ServiceReply{ID: b, Message: "reply", Text: "from b"},
	)
	call.msgs <- sessionFeedChange(2, b)
	select {
	case m := <-st.msgs:
		if m == nil || m.Reset_ || m.Seq != 2 || len(m.Items) != 1 || m.Items[0].Text != "from b" {
			t.Fatal(m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no delta from joined member")
	}
}

func TestJoinedShipperOrdinaryID(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	defer closeStore(t, s)
	a, b := protocol.ServiceID("ordinary"), protocol.ServiceID("shipper")
	scheduler := protocol.ServiceID("scheduler")
	sessionFeedApply(t, s, sessionFeedAt,
		store.EngineAdd{ID: a, State: "idle"},
		store.EnginePrompt{ID: a, Text: "ordinary", Sender: store.PromptSenderOwner},
		store.EngineAdd{ID: b, Kind: store.KindService, State: "idle"},
		store.ServiceReply{ID: b, Message: "reply", Text: "shipper"},
		store.EngineAdd{ID: scheduler, Kind: store.KindService, State: "idle"},
		store.ServiceReply{ID: scheduler, Message: "schedule", Text: "scheduler"})
	for _, tc := range []struct{ id, text string }{{a, "ordinary"}, {b, "shipper"}, {scheduler, "scheduler"}} {
		p := &scriptedProjection{
			wantID: tc.id,
			response: &enginev1.ProjectResponse{
				Threads:    []*v1.HeadlessSession{{Id: tc.id}},
				HistoryIds: []string{a, b},
			},
		}
		w := sessionWatch{id: tc.id, reader: store.NewReader(path), threads: p, now: time.Now, limit: 10}
		m, _, err := w.step(t.Context())
		if err != nil || len(m.Items) != 1 || m.Items[0].Text != tc.text {
			t.Fatal(m, err)
		}
	}
}

// Only the requested member existed at the held cursor. Interleaved writes
// beyond it must resume incrementally, even across database page boundaries.
func TestJoinedShipperPages(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	defer closeStore(t, s)
	a, b := protocol.ServiceID("a"), protocol.ServiceID("b")
	ids := []string{a, b}
	ops := make([]store.EngineOp, 0, len(ids)+eventPageSize+2)
	ops = append(ops,
		store.EngineAdd{ID: a, Kind: store.KindService, State: "idle"},
		store.EngineAdd{ID: b, Kind: store.KindService, State: "idle"},
	)
	for i := range eventPageSize + 2 {
		text := strconv.Itoa(i)
		ops = append(ops, store.ServiceReply{ID: ids[i%2], Message: text, Text: text})
	}
	sessionFeedApply(t, s, sessionFeedAt, ops...)
	p := &scriptedProjection{
		wantID:   a,
		response: &enginev1.ProjectResponse{Threads: []*v1.HeadlessSession{{Id: a}}, HistoryIds: ids},
	}
	w := sessionWatch{id: a, reader: store.NewReader(path), threads: p, now: time.Now, limit: 1, after: 1}
	m, _, err := w.step(t.Context())
	if err != nil || m.Reset_ || len(m.Items) != eventPageSize+2 || m.Seq != int64(len(ops)) {
		t.Fatal(m, err)
	}
	items, oldest, more, err := w.older(t.Context(), m.Seq+1, eventPageSize+1)
	if err != nil || !more || oldest != 4 || len(items) != eventPageSize+1 {
		t.Fatal(items, oldest, more, err)
	}
	for i, item := range m.Items {
		if item.Text != strconv.Itoa(i) || i > 0 && items[i-1].Text != item.Text {
			t.Fatalf("order at %d: %v", i, item)
		}
	}
}

func TestShipperWatchIsolation(t *testing.T) {
	t.Parallel()
	a, b := protocol.ServiceID("a"), protocol.ServiceID("b")
	p := &scriptedProjection{wantID: a, response: &enginev1.ProjectResponse{Threads: []*v1.HeadlessSession{{Id: a}}}}
	rig := sessionFeedWithThreads(t, p)
	sessionFeedAddSession(t, rig.store, sessionFeedS, "/other")
	sessionFeedNext(t, sessionFeedOpen(t, rig, a))
	sessionFeedNext(t, sessionFeedOpen(t, rig, sessionFeedS))
	sessionFeedAwaitSteps(rig)
	call := <-rig.changes.calls
	for _, id := range []string{protocol.ServiceID("scheduler"), b} {
		call.msgs <- sessionFeedChange(1, id)
		call.msgs <- sessionFeedChange(1, sessionFeedS)
		if got := <-rig.reads.steps; got != sessionFeedS {
			t.Fatalf("%s woke watch for %s", id, got)
		}
	}
}

package server_test

import (
	"maps"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// notNowQuestion is the question the pane tests put off. notNowChanged is the time the pane first asks it, and
// notNowChanged+1 is a later ask of the same words.
const (
	notNowQuestion = "synthetic not-now question?"
	notNowChanged  = 1794301000
)

// notNowHandler builds the guarded handler that admits allowedLogin, routes to tmux, and reads the store through
// reader. Its change feed is the feed of s when s is not nil (see storeFeed). Its clock is eventAt, so the headless
// retention window covers the rows the tests write.
func notNowHandler(t *testing.T, tmux *tmuxctl.Client, reader *store.Reader, s *store.Store) http.Handler {
	t.Helper()
	handler, err := server.New(server.Config{
		HostName:              notNowHost,
		Logins:                []string{allowedLogin},
		Tmux:                  tmux,
		Push:                  newPushStore(t),
		Sessions:              reader,
		Changes:               storeFeed(t, s),
		Now:                   func() time.Time { return time.Unix(eventAt, 0) },
		ConversationKeepalive: convKeepalive,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// askRequest appends the permission request requestID to eventEngine and sets the session waiting on it.
func askRequest(t *testing.T, s *store.Store, requestID string) {
	t.Helper()
	applyEngineOps(t, s,
		store.EngineRequest{
			ID: eventEngine, Kind: "permission", RequestID: requestID, ToolUseID: "toolu-" + requestID,
			ToolName: "Write", Subtype: "can_use_tool", Input: `{"path":"/x"}`,
		},
		store.EngineSet{ID: eventEngine, Changes: store.EngineChanges{
			State: optional("waiting"), Question: optional("Write?"),
		}},
	)
}

// seedWaitingRequest writes the headless session eventEngine and has it wait on the permission request req-1.
func seedWaitingRequest(t *testing.T, s *store.Store) {
	t.Helper()
	applyEngineOps(t, s, store.EngineAdd{ID: eventEngine, Dir: "/a", State: "idle"})
	askRequest(t, s, "req-1")
}

// notNowHost is the controller's orrery name in the not-now tests, the host each of its own panes names.
const notNowHost = "box"

// notNowPut marks the question of kind in session on host as put off at eventAt.
func notNowPut(t *testing.T, s *store.Store, kind, host, session, question string) {
	t.Helper()
	if err := s.PutOffQuestion(t.Context(), kind, host, session, question, time.Unix(eventAt, 0)); err != nil {
		t.Fatalf("PutOffQuestion: %v", err)
	}
}

// notNowBringBack clears the put-off mark on the question of kind in session on host.
func notNowBringBack(t *testing.T, s *store.Store, kind, host, session, question string) {
	t.Helper()
	if err := s.BringBackQuestion(t.Context(), kind, host, session, question); err != nil {
		t.Fatalf("BringBackQuestion: %v", err)
	}
}

// listedPutOff lists the headless sessions through client and returns the put_off of eventEngine, which must be the
// only session listed.
func listedPutOff(t *testing.T, client orreryv1connect.SessionsClient) bool {
	t.Helper()
	got, err := client.ListHeadless(t.Context(), connect.NewRequest(&orreryv1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatalf("ListHeadless: %v", err)
	}
	sessions := got.Msg.GetSessions()
	if len(sessions) != 1 || sessions[0].GetId() != eventEngine {
		t.Fatalf("ListHeadless: got %v, want only session %s", sessions, eventEngine)
	}
	return sessions[0].GetPutOff()
}

// listedPanePutOff lists the panes through client and returns the put_off of the pane with id pane.
func listedPanePutOff(t *testing.T, client orreryv1connect.PanesClient, pane string) bool {
	t.Helper()
	got, err := client.List(t.Context(), connect.NewRequest(&orreryv1.PanesListRequest{}))
	if err != nil {
		t.Fatalf("Panes.List: %v", err)
	}
	for _, listed := range got.Msg.GetPanes() {
		if listed.GetId() == pane {
			return listed.GetPutOff()
		}
	}
	t.Fatalf("Panes.List: pane %s is not listed", pane)
	return false
}

// setPaneWaiting sets pane to wait on notNowQuestion, asked at changed.
func setPaneWaiting(t *testing.T, tmux *tmuxctl.Client, pane string, changed int64) {
	t.Helper()
	options := map[string]string{
		protocol.OptionState:    string(protocol.StateWaiting),
		protocol.OptionQuestion: notNowQuestion,
		protocol.OptionChanged:  strconv.FormatInt(changed, 10),
	}
	for name, value := range options {
		if err := tmux.SetPaneOption(t.Context(), pane, name, value); err != nil {
			t.Fatalf("SetPaneOption(%s, %s): %v", pane, name, err)
		}
	}
}

// paneNotNowKey is the question key of notNowQuestion asked at notNowChanged, which a pane mark names.
func paneNotNowKey() string {
	return store.PaneQuestionKey(protocol.QuestionHash(notNowQuestion), notNowChanged)
}

// waitingRequestState is the state of eventEngine waiting on the open request req-1, with put_off set to putOff on the
// session and on the request.
func waitingRequestState(putOff bool) *orreryv1.ConversationState {
	session := engineSession("waiting")
	session.Question = "Write?"
	session.PutOff = putOff
	return &orreryv1.ConversationState{
		Session: session,
		Request: &orreryv1.OpenRequest{
			Id: "req-1", Kind: "permission", Question: "Write", Options: []string{"allow", "deny"}, PutOff: putOff,
		},
	}
}

// TestNotNowHeadlessRowReadsPutOffUntilBringBack marks the open request of a waiting headless session. Its row reads
// put_off until the mark is brought back.
func TestNotNowHeadlessRowReadsPutOffUntilBringBack(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	seedWaitingRequest(t, s)
	notNowPut(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	client := sessionsWatchClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil))

	if !listedPutOff(t, client) {
		t.Fatalf("ListHeadless: the marked request reads put_off false, want true")
	}
	notNowBringBack(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	if listedPutOff(t, client) {
		t.Fatalf("ListHeadless: the brought-back request reads put_off true, want false")
	}
}

// TestNotNowNewHeadlessRequestIsNotPutOff marks the request req-1 of a waiting headless session, then has the session
// ask req-2. The row reads put_off while req-1 is open, and not once req-2, a new question, is open.
func TestNotNowNewHeadlessRequestIsNotPutOff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	seedWaitingRequest(t, s)
	notNowPut(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	client := sessionsWatchClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil))
	if !listedPutOff(t, client) {
		t.Fatalf("ListHeadless: the marked request reads put_off false, want true before req-2 asks")
	}

	askRequest(t, s, "req-2")
	if listedPutOff(t, client) {
		t.Fatalf("ListHeadless: the new request req-2 reads put_off true, want false")
	}
}

// TestNotNowConversationRequestReadsPutOff watches the conversation of a waiting headless session whose open request is
// marked. The state carries put_off on the session and on the request. After the mark is brought back, a later delta
// carries both false.
func TestNotNowConversationRequestReadsPutOff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	seedWaitingRequest(t, s)
	notNowPut(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	client := sessionsWatchClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), s))

	stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 0))
	wantStreamMessage(t, stream.next(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        3,
		Reset_:     true,
		State:      waitingRequestState(true),
	})

	notNowBringBack(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	wantStreamMessage(t, stream.nextDelta(t), &orreryv1.SessionsWatchConversationResponse{
		Transcript: eventEngine,
		Seq:        3,
		State:      waitingRequestState(false),
	})
}

// notNowPane is the id of the pane the not-now pane tests list, as its host's report stores it.
const notNowPane = "%7"

// notNowPaneReport returns the report of host that lists pane in state, asking notNowQuestion at changed.
func notNowPaneReport(host, pane, state string, changed int64) storedReport {
	return storedReport{host: host, heard: time.Unix(eventAt, 0), heartbeat: &fleetv1.Heartbeat{
		Panes: []*fleetv1.HostPane{{Pane: &orreryv1.Pane{
			Id: pane, State: state, Question: notNowQuestion,
			QuestionHash: protocol.QuestionHash(notNowQuestion), Changed: changed,
		}}},
	}}
}

// TestNotNowPaneRowReadsPutOffUntilBringBack marks the question of a waiting pane. Its row reads put_off until the mark
// is brought back.
func TestNotNowPaneRowReadsPutOffUntilBringBack(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWaiting), notNowChanged))
	notNowPut(t, s, store.PutOffPane, notNowHost, notNowPane, paneNotNowKey())
	client := panesClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil))

	if !listedPanePutOff(t, client, notNowPane) {
		t.Fatalf("Panes.List: the marked question reads put_off false, want true")
	}
	notNowBringBack(t, s, store.PutOffPane, notNowHost, notNowPane, paneNotNowKey())
	if listedPanePutOff(t, client, notNowPane) {
		t.Fatalf("Panes.List: the brought-back question reads put_off true, want false")
	}
}

// TestNotNowPaneMarkOnAnotherHostIsNotThisPanes marks the question of pane id %N on another host. This controller's own
// pane with that id and question reads put_off false, since pane ids repeat across hosts.
func TestNotNowPaneMarkOnAnotherHostIsNotThisPanes(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWaiting), notNowChanged))
	notNowPut(t, s, store.PutOffPane, "elsewhere", notNowPane, paneNotNowKey())
	client := panesClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil))

	if listedPanePutOff(t, client, notNowPane) {
		t.Fatalf("Panes.List: a mark on another host's %s reads put_off true here, want false", notNowPane)
	}
}

// TestNotNowPaneAskingAgainIsNotPutOff marks the question of a waiting pane, then has the pane wait again on the same
// words at a later changed time. The new ask reads put_off false.
func TestNotNowPaneAskingAgainIsNotPutOff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWaiting), notNowChanged))
	notNowPut(t, s, store.PutOffPane, notNowHost, notNowPane, paneNotNowKey())
	client := panesClient(t, notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil))
	if !listedPanePutOff(t, client, notNowPane) {
		t.Fatalf("Panes.List: the marked question reads put_off false, want true before the pane asks again")
	}

	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWaiting), notNowChanged+1))
	if listedPanePutOff(t, client, notNowPane) {
		t.Fatalf("Panes.List: the pane asking again reads put_off true, want false")
	}
}

// TestNotNowMarkOnClosedQuestionIsInert marks the open question of a headless session and of a pane. Once the session
// and the pane stop waiting, both rows read put_off false, though the marks are still stored.
func TestNotNowMarkOnClosedQuestionIsInert(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	seedWaitingRequest(t, s)
	notNowPut(t, s, store.PutOffHeadless, "", eventEngine, "req-1")
	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWaiting), notNowChanged))
	notNowPut(t, s, store.PutOffPane, notNowHost, notNowPane, paneNotNowKey())
	handler := notNowHandler(t, newTmuxClient(t), store.NewReader(path), nil)
	sessions := sessionsWatchClient(t, handler)
	panes := panesClient(t, handler)
	if !listedPutOff(t, sessions) || !listedPanePutOff(t, panes, notNowPane) {
		t.Fatalf("the marked questions read put_off false, want true while they are open")
	}

	applyEngineOps(t, s, store.EngineSet{ID: eventEngine, Changes: store.EngineChanges{State: optional("idle")}})
	saveReport(t, s, notNowPaneReport(notNowHost, notNowPane, string(protocol.StateWorking), notNowChanged))
	if listedPutOff(t, sessions) {
		t.Fatalf("ListHeadless: the session no longer waiting reads put_off true, want false")
	}
	if listedPanePutOff(t, panes, notNowPane) {
		t.Fatalf("Panes.List: the pane no longer waiting reads put_off true, want false")
	}
}

// TestNotNowAgentPaneReadsPutOffFromTheControllersStore marks, in the controller's store, the question that a pane on
// routingHost asks. The pane is listed from the report routingHost stored there, and the controller reads its put_off
// from the store: Panes.List lists it put off under its host, and the first delta of its relayed conversation, which
// routingHost's host loop streams through Hosts.Watch, carries the pane with its host and put_off. A pane with the same
// id on the controller reads put_off false, since the mark names the other host.
func TestNotNowAgentPaneReadsPutOffFromTheControllersStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	a := newTmuxServer(t)
	b := newTmuxServer(t)
	startSession(t, a, "waiter", longCommand)
	startSession(t, b, "waiter", longCommand)
	ownPane := paneID(t, a, "waiter")
	pane := paneID(t, b, "waiter")
	if ownPane != pane {
		t.Fatalf("the first panes of the two servers are %s and %s, want one id", ownPane, pane)
	}
	setRoutedOptions(t, b, pane, map[string]string{
		protocol.OptionTranscript: writeNewestTranscript(t, routedPrompt("b asks")),
	})
	setPaneWaiting(t, b, pane, notNowChanged)
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, notNowPaneReport(routingController, ownPane, string(protocol.StateWaiting), notNowChanged))
	saveReport(t, s, storedReport{host: routingHost, heard: time.Unix(reportUnix, 0), heartbeat: &fleetv1.Heartbeat{
		Panes: []*fleetv1.HostPane{{Pane: &orreryv1.Pane{
			Id: pane, State: string(protocol.StateWaiting), Question: notNowQuestion,
			QuestionHash: protocol.QuestionHash(notNowQuestion), Changed: notNowChanged,
		}}},
	}})
	notNowPut(t, s, store.PutOffPane, routingHost, pane, paneNotNowKey())
	rig := newPaneWorkRig(t)
	rig.startHost(t, b)
	rig.awaitTake(t)
	client := routingClient(t, a, server.Config{
		Hosts:    []string{routingHost},
		Fleet:    rig.fleet,
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})

	listed, err := client.List(ctx, connect.NewRequest(&orreryv1.PanesListRequest{}))
	if err != nil {
		t.Fatalf("Panes.List: %v", err)
	}
	putOff := map[string]bool{}
	for _, row := range listed.Msg.GetPanes() {
		if row.GetId() == pane {
			putOff[row.GetHost()] = row.GetPutOff()
		}
	}
	if want := map[string]bool{routingController: false, routingHost: true}; !maps.Equal(putOff, want) {
		t.Fatalf("Panes.List put_off of %s by host = %v, want %v", pane, putOff, want)
	}

	stream, err := client.WatchConversation(ctx, connect.NewRequest(&orreryv1.WatchConversationRequest{
		Pane: pane, Host: routingHost,
	}))
	if err != nil {
		t.Fatalf("WatchConversation of %s on %s: %v", pane, routingHost, err)
	}
	t.Cleanup(func() {
		if closeErr := stream.Close(); closeErr != nil {
			t.Errorf("close the stream: %v", closeErr)
		}
	})
	if !stream.Receive() {
		t.Fatalf("WatchConversation of %s on %s receives no delta: %v", pane, routingHost, stream.Err())
	}
	if got := stream.Msg().GetState().GetPane(); got.GetHost() != routingHost || !got.GetPutOff() {
		t.Fatalf("pane of the first delta = host %q put_off %v, want host %q put off", got.GetHost(), got.GetPutOff(),
			routingHost)
	}
}

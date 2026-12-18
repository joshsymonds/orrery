package fleetctl_test

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// messageResult is one call of Config.PaneResult.
type messageResult struct {
	host   string
	id     int64
	result *fleetv1.Result
}

// messageRig is a store file that holds the client messages of a test, with the Keepers over it. Each Keeper a test starts
// reports its PaneResult calls on results, and its Undelivered calls on undelivered.
type messageRig struct {
	path        string
	store       *store.Store
	results     chan messageResult
	undelivered chan undelivery
}

// newMessageRig returns a messageRig over a new store, which the test closes when it ends.
func newMessageRig(t *testing.T) *messageRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return &messageRig{
		path:        path,
		store:       st,
		results:     make(chan messageResult, 16),
		undelivered: make(chan undelivery, 16),
	}
}

// newKeeper returns a Keeper over the rig's store with the rig's hooks. A test calls it again to start a new controller over
// the same store.
func (r *messageRig) newKeeper() *fleetctl.Keeper {
	return fleetctl.New(fleetctl.Config{
		Store:  r.store,
		Now:    inboxNow,
		Logger: slog.New(slog.DiscardHandler),
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			r.undelivered <- undelivery{host: host, work: work, result: result}
		},
		PaneResult: func(host string, id int64, result *fleetv1.Result) {
			r.results <- messageResult{host: host, id: id, result: result}
		},
	})
}

// rawDB opens a connection of its own to the store at path, which the test closes when it ends.
func rawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store connection: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store connection: %v", err)
		}
	})
	return db
}

// addMessage stores a client message with the id message, from the phone at device sequence seq, with no work, as the client
// inbox stores a message it receives.
func (r *messageRig) addMessage(t *testing.T, message string, seq int64) {
	t.Helper()
	if _, err := pgtest.ExecContext(t.Context(), rawDB(t, r.path),
		`INSERT INTO client_messages (id, device, device_seq, kind, target, body, received, state, state_at)
		 VALUES ($1, 'phone', $2, 'pane', '%1', $3, $4, 'received', $5)`,
		message, seq, []byte("body"), inboxNow().Unix(), inboxNow().Unix(),
	); err != nil {
		t.Fatalf("insert client message %s: %v", message, err)
	}
}

// storedWork returns the work of the client message message, which names an inbox item, and whether it names one.
func (r *messageRig) storedWork(t *testing.T, message string) (int64, bool) {
	t.Helper()
	var work sql.NullInt64
	db := rawDB(t, r.path)
	if err := db.QueryRow("SELECT work FROM client_messages WHERE id = $1", message).Scan(&work); err != nil {
		t.Fatalf("read work of message %s: %v", message, err)
	}
	return work.Int64, work.Valid
}

// checkWork fails the test unless the client message message names the inbox item id as its work.
func (r *messageRig) checkWork(t *testing.T, message string, id int64) {
	t.Helper()
	if work, set := r.storedWork(t, message); !set || work != id {
		t.Fatalf("work of message %s = %d (set %v), want item %d", message, work, set, id)
	}
}

// itemIDs returns the ids of the items of kind in paneHost's inbox, settled or not, in id order.
func (r *messageRig) itemIDs(t *testing.T, kind fleetv1.WorkKind) []int64 {
	t.Helper()
	items, err := r.store.InboxItemsOfKind(t.Context(), paneHost, kind)
	if err != nil {
		t.Fatalf("InboxItemsOfKind %s: %v", kind, err)
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// sendMessage sends work for message from the phone to paneHost through keeper. It returns the item the message names and
// whether host holds an open Take, and fails the test on an error.
func sendMessage(t *testing.T, keeper *fleetctl.Keeper, message string, work *fleetv1.Work) (int64, bool) {
	t.Helper()
	id, open, err := keeper.SendMessage(t.Context(), message, "phone", paneHost, work)
	if err != nil {
		t.Fatalf("SendMessage of %s: %v", message, err)
	}
	return id, open
}

// sendKeysWork returns the Work of sending keys to a pane, without an id. The keys are sent only while the pane shows the
// question Proceed?.
func sendKeysWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_SendKeys{SendKeys: &orreryv1.SendKeysRequest{
		Pane: "%1", Keys: []string{"y", "Enter"}, ExpectQuestion: proto.String("Proceed?"),
	}}}
}

// itemText returns the id of an inbox item as a Work or a Result names it.
func itemText(id int64) string {
	return strconv.FormatInt(id, 10)
}

// takeMessageResult returns the one call of Config.PaneResult that the test expects, and fails the test when there is none.
// The hook runs before the Report that caused it returns, so the call is already on its channel.
func takeMessageResult(t *testing.T, rig *messageRig) messageResult {
	t.Helper()
	select {
	case got := <-rig.results:
		return got
	default:
	}
	t.Fatal("PaneResult was not called")
	return messageResult{}
}

// noMessageResult fails the test when Config.PaneResult was called with a result the test has not taken.
func noMessageResult(t *testing.T, rig *messageRig) {
	t.Helper()
	select {
	case got := <-rig.results:
		t.Fatalf("PaneResult was called with item %d, want no call", got.id)
	default:
	}
}

// takeMessageUndelivery returns the one call of Config.Undelivered that the test expects, and fails the test when there is none.
func takeMessageUndelivery(t *testing.T, rig *messageRig) undelivery {
	t.Helper()
	select {
	case got := <-rig.undelivered:
		return got
	default:
	}
	t.Fatal("Undelivered was not called")
	return undelivery{}
}

// noMessageUndelivery fails the test when Config.Undelivered was called with a send the test has not taken.
func noMessageUndelivery(t *testing.T, rig *messageRig) {
	t.Helper()
	select {
	case got := <-rig.undelivered:
		t.Fatalf("Undelivered was called with %v, want no call", got)
	default:
	}
}

// TestPaneSendOnceByID checks that a pane message's send, a send_text or a send_keys, queues one host Work however often the
// message is sent: before its Result, after it, and through a new Keeper over the same store. Each send answers with the item
// the message names, and the message's client_messages row names that item too.
func TestPaneSendOnceByID(t *testing.T) {
	t.Parallel()
	rig := newMessageRig(t)
	rig.addMessage(t, "text-1", 1)
	rig.addMessage(t, "keys-1", 2)
	keeper := rig.newKeeper()

	textID, open := sendMessage(t, keeper, "text-1", sendTextWork("hello"))
	if open {
		t.Fatal("SendMessage with no open Take reports one, want none")
	}
	keysID, _ := sendMessage(t, keeper, "keys-1", sendKeysWork())
	rig.checkWork(t, "text-1", textID)
	rig.checkWork(t, "keys-1", keysID)

	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeErr := runTake(takeCtx, keeper)
	if got := <-works; !proto.Equal(got, withID(sendTextWork("hello"), itemText(textID))) {
		t.Fatalf("Take sent %v first, want the text message under item %d", got, textID)
	}
	if got := <-works; !proto.Equal(got, withID(sendKeysWork(), itemText(keysID))) {
		t.Fatalf("Take sent %v second, want the keys message under item %d", got, keysID)
	}
	if !keeper.OpenTake(paneHost) {
		t.Fatal("OpenTake with a Take running = false, want true")
	}

	// Before its Result, each message sent again names the same item, and reports the open Take.
	if again, open := sendMessage(t, keeper, "text-1", sendTextWork("hello")); again != textID || !open {
		t.Fatalf("text-1 sent again = item %d, open %v, want item %d with the Take open", again, open, textID)
	}
	if again, open := sendMessage(t, keeper, "keys-1", sendKeysWork()); again != keysID || !open {
		t.Fatalf("keys-1 sent again = item %d, open %v, want item %d with the Take open", again, open, keysID)
	}

	ok := &fleetv1.Result{Id: itemText(textID), Ok: true}
	reportFrom(t, keeper, reportOf(ok))
	if got := takeMessageResult(t, rig); got.host != paneHost || got.id != textID || !proto.Equal(got.result, ok) {
		t.Fatalf("PaneResult(%s, %d, %v), want the ok Result of item %d", got.host, got.id, got.result, textID)
	}
	endTake(t, cancelTake, takeErr)

	// After its Result, the text message is sent again and names the same item.
	if again, _ := sendMessage(t, keeper, "text-1", sendTextWork("hello")); again != textID {
		t.Fatalf("text-1 sent after its Result = item %d, want item %d", again, textID)
	}

	// Through a new Keeper over the same store, the keys message, still unanswered, names the same item.
	restarted := rig.newKeeper()
	if again, open := sendMessage(t, restarted, "keys-1", sendKeysWork()); again != keysID || open {
		t.Fatalf("keys-1 sent through a restarted Keeper = item %d, open %v, want item %d with no open Take",
			again, open, keysID)
	}
	if again, _ := sendMessage(t, restarted, "text-1", sendTextWork("hello")); again != textID {
		t.Fatalf("text-1 sent through a restarted Keeper = item %d, want item %d", again, textID)
	}

	if ids := rig.itemIDs(t, fleetv1.WorkKind_WORK_KIND_SEND_TEXT); !slices.Equal(ids, []int64{textID}) {
		t.Fatalf("send_text items = %v, want the one item %d", ids, textID)
	}
	if ids := rig.itemIDs(t, fleetv1.WorkKind_WORK_KIND_SEND_KEYS); !slices.Equal(ids, []int64{keysID}) {
		t.Fatalf("send_keys items = %v, want the one item %d", ids, keysID)
	}
	rig.checkWork(t, "text-1", textID)
	rig.checkWork(t, "keys-1", keysID)
}

// TestPaneMessageSettled checks that the Result of a pane message's work reaches Config.PaneResult with the item's id, whether
// the controller that queued it is still running or has restarted since. An ok Result and a failed one each reach it before
// and after a restart, and the failed one also reaches Config.Undelivered. A host with no open Take reads as not connected.
func TestPaneMessageSettled(t *testing.T) {
	t.Parallel()
	rig := newMessageRig(t)
	first := rig.newKeeper()
	if first.OpenTake(paneHost) {
		t.Fatal("OpenTake of a host with no Take = true, want false")
	}

	rig.addMessage(t, "text-ok", 1)
	rig.addMessage(t, "keys-refused", 2)
	okID, _ := sendMessage(t, first, "text-ok", sendTextWork("hi"))
	refusedID, _ := sendMessage(t, first, "keys-refused", sendKeysWork())

	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeErr := runTake(takeCtx, first)
	if got := <-works; !proto.Equal(got, withID(sendTextWork("hi"), itemText(okID))) {
		t.Fatalf("Take sent %v first, want the text message under item %d", got, okID)
	}
	if got := <-works; !proto.Equal(got, withID(sendKeysWork(), itemText(refusedID))) {
		t.Fatalf("Take sent %v second, want the keys message under item %d", got, refusedID)
	}
	if !first.OpenTake(paneHost) {
		t.Fatal("OpenTake with a Take running = false, want true")
	}

	ok := &fleetv1.Result{Id: itemText(okID), Ok: true}
	reportFrom(t, first, reportOf(ok))
	if got := takeMessageResult(t, rig); got.host != paneHost || got.id != okID || !proto.Equal(got.result, ok) {
		t.Fatalf("PaneResult(%s, %d, %v), want the ok Result of item %d", got.host, got.id, got.result, okID)
	}
	noMessageUndelivery(t, rig)

	refused := failedResult(itemText(refusedID))
	reportFrom(t, first, reportOf(refused))
	refusedHook := takeMessageResult(t, rig)
	if refusedHook.host != paneHost || refusedHook.id != refusedID || !proto.Equal(refusedHook.result, refused) {
		t.Fatalf("PaneResult(%s, %d, %v), want the failed Result of item %d",
			refusedHook.host, refusedHook.id, refusedHook.result, refusedID)
	}
	if got := takeMessageUndelivery(t, rig); !proto.Equal(got.work, withID(sendKeysWork(), itemText(refusedID))) ||
		!proto.Equal(got.result, refused) {
		t.Fatalf("Undelivered(%v, %v), want the failed keys message", got.work, got.result)
	}
	endTake(t, cancelTake, takeErr)
	if first.OpenTake(paneHost) {
		t.Fatal("OpenTake after the Take ended = true, want false")
	}

	// Two more messages are queued while no Take is open, and the controller restarts before either is answered.
	rig.addMessage(t, "text-after", 3)
	rig.addMessage(t, "keys-after", 4)
	afterText, _ := sendMessage(t, first, "text-after", sendTextWork("again"))
	afterKeys, _ := sendMessage(t, first, "keys-after", sendKeysWork())

	second := rig.newKeeper()
	if err := second.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{itemText(afterText), itemText(afterKeys)}) {
		t.Fatalf("unsettled after CancelOrphans = %v, want both messages' items: a message is no orphan", ids)
	}
	restartCtx, cancelRestart := context.WithCancel(t.Context())
	restarted, restartErr := runTake(restartCtx, second)
	if got := <-restarted; !proto.Equal(got, withID(sendTextWork("again"), itemText(afterText))) {
		t.Fatalf("restarted Take sent %v first, want the text message under item %d", got, afterText)
	}
	if got := <-restarted; !proto.Equal(got, withID(sendKeysWork(), itemText(afterKeys))) {
		t.Fatalf("restarted Take sent %v second, want the keys message under item %d", got, afterKeys)
	}

	afterOK := &fleetv1.Result{Id: itemText(afterText), Ok: true}
	reportFrom(t, second, reportOf(afterOK))
	afterOKHook := takeMessageResult(t, rig)
	if afterOKHook.host != paneHost || afterOKHook.id != afterText || !proto.Equal(afterOKHook.result, afterOK) {
		t.Fatalf("after the restart PaneResult(%s, %d, %v), want the ok Result of item %d",
			afterOKHook.host, afterOKHook.id, afterOKHook.result, afterText)
	}
	noMessageUndelivery(t, rig)

	afterRefused := failedResult(itemText(afterKeys))
	reportFrom(t, second, reportOf(afterRefused))
	afterRefusedHook := takeMessageResult(t, rig)
	if afterRefusedHook.host != paneHost || afterRefusedHook.id != afterKeys ||
		!proto.Equal(afterRefusedHook.result, afterRefused) {
		t.Fatalf("after the restart PaneResult(%s, %d, %v), want the failed Result of item %d",
			afterRefusedHook.host, afterRefusedHook.id, afterRefusedHook.result, afterKeys)
	}
	if got := takeMessageUndelivery(t, rig); !proto.Equal(got.work, withID(sendKeysWork(), itemText(afterKeys))) ||
		!proto.Equal(got.result, afterRefused) {
		t.Fatalf("after the restart Undelivered(%v, %v), want the failed keys message", got.work, got.result)
	}
	noMessageResult(t, rig)
	endTake(t, cancelRestart, restartErr)
}

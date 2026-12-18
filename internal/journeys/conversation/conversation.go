// Package conversation freezes one owner conversation through Orrery's public Connect services, as the registered
// journey device sees it. The session starts through Control.Start. The device sends its message through Inbox.Send,
// takes the settled receipt from Inbox.Take, reads the reply from Sessions.WatchConversation and acknowledges both
// cursors through Inbox.Ack. The dropped-stream case closes the device mid-conversation, reconnects, replays the same
// message and resumes both streams from the device's cursors.
//
// The actor records every call and stream item as a device event. Required and Checks judge those events alone, so
// the same fixture and actors pass or fail by what the system delivered.
package conversation

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// The script of the conversation, as Run plays it. The device starts SessionID through Control.Start with
// harness claude, the fixture's repository as its directory and Ready as its first prompt. It opens a take and
// a watch after 0, and waits until the watch shows a reply after Ready and the session no longer working. Then
// it sends Prompt as the say of message MessageID, device_seq 1, prompt id MessageID. The fixture's executable
// peer plays the model:
//
//   - a turn whose prompt contains Ready answers ReadyReply;
//   - a turn whose prompt contains Prompt answers Reply. In the dropped-stream case the peer first waits for the
//     device's resumed mark, rec.Await(ctx, Resumed), so the reply lands after the reconnect and reaches the device
//     only on its resumed watch.
//
// In the dropped-stream case the device waits until its watch shows the message's prompt. It closes its client,
// opens a new one as DeviceID, sends the message again unchanged, reopens the take and the watch after its
// cursors and marks them resumed. In both cases it then waits until the watch shows a reply after the message's
// prompt and the session no longer working, and until it has taken the message's receipt. It stops both
// streams, acks through its cursors, and reads a snapshot of the conversation from a fresh watch.
//
// A misdelivery case answers Prompt with any other text. Its verdict fails CheckReply alone.
const (
	// SessionID is the headless session the device starts and talks to.
	SessionID = "c0ffee00c0ffee00c0ffee00c0ffee00"
	// DeviceID is the device the fixture registered. The device reconnects as it.
	DeviceID = "journey-device"
	// Ready is the session's first prompt, which Control.Start requires.
	Ready = "Journey conversation: say that you are ready."
	// ReadyReply is the peer's answer to Ready.
	ReadyReply = "Ready."
	// MessageID is the id the device mints for its message, and replays unchanged.
	MessageID = "journey-conversation-message"
	// Prompt is the text of the device's message.
	Prompt = "Journey conversation: name the planet after Saturn."
	// Reply is the peer's answer to Prompt.
	Reply = "Uranus."
)

// The checks of the verdict. Each reads only the device's events.
const (
	// CheckStarted holds when the device started the session once.
	CheckStarted = "started"
	// CheckSent holds when the device sent the message once, or in the dropped-stream case twice and identically,
	// each attempt answered with a receipt of MessageID that has not failed.
	CheckSent = "sent"
	// CheckReceipt holds when the device took exactly one receipt of MessageID, delivered, and none of another
	// message.
	CheckReceipt = "receipt"
	// CheckMessage holds when the snapshot of the conversation holds exactly one prompt of the message: Prompt,
	// with prompt id MessageID.
	CheckMessage = "user-message"
	// CheckReply holds when the snapshot holds exactly one reply after the message's first prompt, and it is Reply.
	CheckReply = "reply"
	// CheckDelivery holds when the device's live watches read the message's prompt once and one reply after it, all
	// of SessionID, with no stream going back in seq.
	CheckDelivery = "delivery"
	// CheckAck holds when the device acked once, after it took the receipt and read the reply: through the last
	// inbox item it had taken, and SessionID's conversation at the seq of the last delta it had read.
	CheckAck = "ack"
	// CheckReplay holds, in the dropped-stream case, when the device dropped and reconnected once, sent the message
	// before the drop and replayed it after the reconnect, and the snapshot shows one effect.
	CheckReplay = "replay"
	// CheckResume holds, in the dropped-stream case, when the device reopened one watch and one take after the
	// reconnect, each after the cursor it had read to before the drop, marked them resumed, and the resumed watch
	// carried the reply with no reset while the resumed take sent nothing at or before its cursor.
	CheckResume = "resume"
)

// The device's events. Every one has Source "device", one of these names, and Data holding the JSON of the type
// named. A call records phase "start" before it and "end" after it, the end caused by the start. A call that fails
// ends with Outcome "failed". A watch or take that ends before the device stops it records a failed end too.
//
//	start      Protocol  start, end           Control.Start of SessionID
//	watch      Protocol  start      opened    a live Sessions.WatchConversation opened after a cursor
//	delta      Protocol  receive        delta     one response of a live watch, caused by its watch start
//	take       Protocol  start      opened    an Inbox.Take opened after a cursor
//	item       Protocol  receive        taken     one item of a take, caused by its take start; keepalives are left out
//	send       Protocol  start, end sent      an Inbox.Send of the message, Attempt counting from 1; the end has
//	                                          the receipt
//	drop       Recovery  end                  the device closed its client and both streams ended
//	reconnect  Recovery  end                  the device opened a new client as DeviceID
//	resumed    Barrier   end                  both streams reopened after the reconnect (see Resumed)
//	ack        Protocol  start, end acked     the device's Inbox.Ack; the start has what it acks
//	snapshot   Protocol  end        delta     the first response of a fresh watch after 0, read after the ack
//
// The verdict reads no event of another source.
const (
	source        = "device"
	nameStart     = "start"
	nameWatch     = "watch"
	nameDelta     = "delta"
	nameTake      = "take"
	nameItem      = "item"
	nameSend      = "send"
	nameDrop      = "drop"
	nameReconnect = "reconnect"
	nameResumed   = "resumed"
	nameAck       = "ack"
	nameSnapshot  = "snapshot"
)

// The phases and outcome of the device's events, and the conversation item kinds the verdict reads.
const (
	phaseStart    = "start"
	phaseEnd      = "end"
	phaseReceive  = "receive"
	outcomeFailed = "failed"
	kindPrompt    = "prompt"
	kindReply     = "reply"
)

const (
	// harness is the harness the session starts on, which the fixture's Claude stream-json peer plays.
	harness = "claude"
	// sendAttempts and dropAttempts are how many times the device sends the message without a drop and with one.
	sendAttempts, dropAttempts = 1, 2
	// composed is the unix second the device stamps on its message: a fixed synthetic instant, so a replay carries the
	// message unchanged.
	composed = 1_700_000_000
	// snapshotLimit is the most items the snapshot's reset carries, the most Sessions.WatchConversation allows.
	snapshotLimit = 100
)

var (
	// errEnded is the failure of a stream that ended cleanly before the device stopped it.
	errEnded = errors.New("the stream ended")
	// errFailed is the failure of a message whose receipt failed.
	errFailed = errors.New("the message's receipt failed")
)

// opened is the cursor a watch or take was opened after.
type opened struct {
	After int64 `json:"after"`
}

// delta is one SessionsWatchConversationResponse as the device read it. State is the session's state when the
// response carries the conversation state, and empty otherwise.
type delta struct {
	Transcript string `json:"transcript"`
	Seq        int64  `json:"seq"`
	Reset      bool   `json:"reset"`
	Items      []item `json:"items,omitempty"`
	State      string `json:"state,omitempty"`
}

// item is one conversation item of a delta.
type item struct {
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	PromptID string `json:"promptId,omitempty"`
}

// taken is one inbox item the device took. Receipt is set for a receipt item.
type taken struct {
	Seq     int64    `json:"seq"`
	Receipt *receipt `json:"receipt,omitempty"`
}

// receipt is a MessageReceipt: the message's id and its ReceiptState by name.
type receipt struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// sent is the message an Inbox.Send carried. Receipt is the receipt the call answered, set on the end only.
type sent struct {
	ID        string   `json:"id"`
	DeviceSeq int64    `json:"deviceSeq"`
	Composed  int64    `json:"composed"`
	Session   string   `json:"session"`
	Text      string   `json:"text"`
	PromptID  string   `json:"promptId"`
	Receipt   *receipt `json:"receipt,omitempty"`
}

// acked is what an Inbox.Ack acknowledged: the inbox through a seq, and one conversation at a seq.
type acked struct {
	Through    int64  `json:"through"`
	Session    string `json:"session"`
	Transcript string `json:"transcript"`
	Seq        int64  `json:"seq"`
}

// position is the seq a delta or a taken item carries.
type position struct {
	Seq int64 `json:"seq"`
}

// Resumed reports whether e is the device's mark that it reconnected, replayed the message and reopened both streams
// after its cursors. The peer of the dropped-stream case holds Reply until it.
func Resumed(e journeys.Event) bool {
	return e.Source == source && e.Kind == journeys.Barrier && e.Name == nameResumed
}

// Required names the checks of the happy case, and in the dropped-stream case also the replay and the resume.
func Required(drop bool) []string {
	names := []string{CheckStarted, CheckSent, CheckReceipt, CheckMessage, CheckReply, CheckDelivery, CheckAck}
	if drop {
		names = append(names, CheckReplay, CheckResume)
	}
	return names
}

// Checks judges the device's events, and answers every check Required names, in its order.
func Checks(events []journeys.Event, drop bool) []journeys.Check {
	mine := make([]journeys.Event, 0, len(events))
	for _, e := range events {
		if e.Source == source {
			mine = append(mine, e)
		}
	}
	judges := map[string]func([]journeys.Event, bool) bool{
		CheckStarted:  judgeStarted,
		CheckSent:     judgeSent,
		CheckReceipt:  judgeReceipt,
		CheckMessage:  judgeMessage,
		CheckReply:    judgeReply,
		CheckDelivery: judgeDelivery,
		CheckAck:      judgeAck,
		CheckReplay:   judgeReplay,
		CheckResume:   judgeResume,
	}
	required := Required(drop)
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name, Pass: judges[name](mine, drop)})
	}
	return checks
}

// judgeStarted is CheckStarted.
func judgeStarted(evs []journeys.Event, _ bool) bool {
	done, ok := ends(evs, nameStart)
	return ok && len(done) == 1
}

// judgeSent is CheckSent.
func judgeSent(evs []journeys.Event, drop bool) bool {
	done, ok := ends(evs, nameSend)
	want := sendAttempts
	if drop {
		want = dropAttempts
	}
	if !ok || len(done) != want {
		return false
	}
	var first sent
	for n, at := range done {
		s, decoded := decode[sent](evs[at])
		if !decoded || evs[at].Attempt != strconv.Itoa(n+1) || !answered(s.Receipt) {
			return false
		}
		s.Receipt = nil
		if n == 0 {
			first = s
		}
		// Every attempt carries the script's message, stamped as the first attempt was.
		script := message()
		script.Composed = first.Composed
		if s != script {
			return false
		}
	}
	return true
}

// message is the device's message as the script sends it.
func message() sent {
	return sent{
		ID: MessageID, DeviceSeq: 1, Composed: composed, Session: SessionID, Text: Prompt, PromptID: MessageID,
	}
}

// answered reports whether r is a receipt of the message that has not failed.
func answered(r *receipt) bool {
	return r != nil && r.ID == MessageID && (r.State == orreryv1.ReceiptState_RECEIPT_STATE_SENT.String() ||
		r.State == orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED.String())
}

// judgeReceipt is CheckReceipt.
func judgeReceipt(evs []journeys.Event, _ bool) bool {
	delivered := orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED.String()
	count := 0
	for _, e := range evs {
		if !named(nameItem, phaseReceive)(e) {
			continue
		}
		t, ok := decode[taken](e)
		switch {
		case !ok:
			return false
		case t.Receipt == nil:
			continue
		case t.Receipt.ID != MessageID || t.Receipt.State != delivered:
			return false
		}
		count++
	}
	return count == 1
}

// judgeMessage is CheckMessage.
func judgeMessage(evs []journeys.Event, _ bool) bool {
	items, ok := snapshot(evs)
	recorded := prompts(items)
	return ok && len(recorded) == 1 && recorded[0].Text == Prompt
}

// judgeReply is CheckReply.
func judgeReply(evs []journeys.Event, _ bool) bool {
	return Received(evs, Reply)
}

// Received checks the actual snapshot against a specific answer, including a planted wrong answer.
func Received(evs []journeys.Event, want string) bool {
	items, ok := snapshot(evs)
	answers := replies(items)
	return ok && len(answers) == 1 && answers[0].Text == want
}

// judgeDelivery is CheckDelivery.
func judgeDelivery(evs []journeys.Event, _ bool) bool {
	last := make(map[string]int64)
	var items []item
	for _, e := range evs {
		if !named(nameDelta, phaseReceive)(e) {
			continue
		}
		d, ok := decode[delta](e)
		prev, seen := last[e.Cause]
		if !ok || d.Transcript != SessionID || (seen && d.Seq < prev) {
			return false
		}
		last[e.Cause] = d.Seq
		items = append(items, d.Items...)
	}
	return len(prompts(items)) == 1 && len(replies(items)) == 1
}

// judgeAck is CheckAck.
func judgeAck(evs []journeys.Event, _ bool) bool {
	starts := indices(evs, named(nameAck, phaseStart))
	done, ok := ends(evs, nameAck)
	if len(starts) != 1 || !ok || len(done) != 1 || evs[done[0]].Cause != evs[starts[0]].ID {
		return false
	}
	got, decoded := decode[acked](evs[starts[0]])
	before := evs[:starts[0]]
	read, readOK := live(before)
	want := acked{
		Through: cursor(before, nameItem), Session: SessionID, Transcript: SessionID, Seq: cursor(before, nameDelta),
	}
	return decoded && readOK && got == want && tookReceipt(before) && len(replies(read)) > 0
}

// judgeReplay is CheckReplay.
func judgeReplay(evs []journeys.Event, _ bool) bool {
	dropAt, reconnectAt, ok := reconnection(evs)
	if !ok {
		return false
	}
	done, ok := ends(evs, nameSend)
	before := slices.ContainsFunc(done, func(at int) bool { return at < dropAt })
	after := slices.ContainsFunc(done, func(at int) bool { return at > reconnectAt })
	items, snapped := snapshot(evs)
	return ok && before && after && snapped && len(prompts(items)) == 1
}

// judgeResume is CheckResume.
func judgeResume(evs []journeys.Event, _ bool) bool {
	dropAt, reconnectAt, ok := reconnection(evs)
	if !ok {
		return false
	}
	before, after := evs[:dropAt], evs[reconnectAt+1:]
	takeAfter := cursor(before, nameItem)
	take, takeOK := reopened(after, nameTake, takeAfter)
	watch, watchOK := reopened(after, nameWatch, cursor(before, nameDelta))
	if !takeOK || !watchOK {
		return false
	}
	marks := indices(after, Resumed)
	return len(marks) == 1 && marks[0] > take && marks[0] > watch &&
		resumedWatch(after, after[watch].ID) && resumedTake(after, after[take].ID, takeAfter)
}

// reconnection returns the index of the device's one drop and of its one reconnect after it.
func reconnection(evs []journeys.Event) (dropAt, reconnectAt int, ok bool) {
	drops := indices(evs, recovery(nameDrop))
	reconnects := indices(evs, recovery(nameReconnect))
	if len(drops) != 1 || len(reconnects) != 1 || drops[0] > reconnects[0] {
		return 0, 0, false
	}
	return drops[0], reconnects[0], true
}

// reopened returns the index of the one start of stream name in evs, and whether it opened after the cursor after.
func reopened(evs []journeys.Event, name string, after int64) (int, bool) {
	at := indices(evs, named(name, phaseStart))
	if len(at) != 1 {
		return 0, false
	}
	o, ok := decode[opened](evs[at[0]])
	return at[0], ok && o.After == after
}

// resumedWatch reports whether the watch whose start is id carried a reply and no reset.
func resumedWatch(evs []journeys.Event, id string) bool {
	replied := false
	for _, e := range evs {
		if !named(nameDelta, phaseReceive)(e) || e.Cause != id {
			continue
		}
		d, ok := decode[delta](e)
		if !ok || d.Reset {
			return false
		}
		replied = replied || slices.ContainsFunc(d.Items, func(it item) bool { return it.Kind == kindReply })
	}
	return replied
}

// resumedTake reports whether the take whose start is id sent only items after the cursor after.
func resumedTake(evs []journeys.Event, id string, after int64) bool {
	for _, e := range evs {
		if !named(nameItem, phaseReceive)(e) || e.Cause != id {
			continue
		}
		if t, ok := decode[taken](e); !ok || t.Seq <= after {
			return false
		}
	}
	return true
}

// tookReceipt reports whether evs hold an item that is a receipt of the message.
func tookReceipt(evs []journeys.Event) bool {
	return slices.ContainsFunc(evs, func(e journeys.Event) bool {
		if !named(nameItem, phaseReceive)(e) {
			return false
		}
		t, ok := decode[taken](e)
		return ok && t.Receipt != nil && t.Receipt.ID == MessageID
	})
}

// cursor returns the seq of the last delta or item, by name, in evs: 0 when there is none, and -1 when its data is
// unreadable.
func cursor(evs []journeys.Event, name string) int64 {
	at := indices(evs, named(name, phaseReceive))
	if len(at) == 0 {
		return 0
	}
	p, ok := decode[position](evs[at[len(at)-1]])
	if !ok {
		return -1
	}
	return p.Seq
}

// live returns the items of the live watches' deltas in evs, in order, and false when a delta is unreadable.
func live(evs []journeys.Event) ([]item, bool) {
	var items []item
	for _, e := range evs {
		if !named(nameDelta, phaseReceive)(e) {
			continue
		}
		d, ok := decode[delta](e)
		if !ok {
			return nil, false
		}
		items = append(items, d.Items...)
	}
	return items, true
}

// snapshot returns the items of the device's one snapshot, and false unless it is a reset of SessionID.
func snapshot(evs []journeys.Event) ([]item, bool) {
	at := indices(evs, named(nameSnapshot, phaseEnd))
	if len(at) != 1 {
		return nil, false
	}
	d, ok := decode[delta](evs[at[0]])
	return d.Items, ok && d.Reset && d.Transcript == SessionID
}

// prompts returns the message's prompt items among items.
func prompts(items []item) []item {
	var found []item
	for _, it := range items {
		if isMessage(it) {
			found = append(found, it)
		}
	}
	return found
}

// replies returns the reply items after the message's first prompt among items.
func replies(items []item) []item {
	at := slices.IndexFunc(items, isMessage)
	if at < 0 {
		return nil
	}
	var found []item
	for _, it := range items[at+1:] {
		if it.Kind == kindReply {
			found = append(found, it)
		}
	}
	return found
}

// isMessage reports whether it is a prompt of the message.
func isMessage(it item) bool {
	return it.Kind == kindPrompt && it.PromptID == MessageID
}

// isReady reports whether it is the session's first prompt.
func isReady(it item) bool {
	return it.Kind == kindPrompt && strings.Contains(it.Text, Ready)
}

// ends returns the indices of the ends of call name in evs, and false when one of them failed.
func ends(evs []journeys.Event, name string) ([]int, bool) {
	var at []int
	for i, e := range evs {
		if !named(name, phaseEnd)(e) {
			continue
		}
		if e.Outcome == outcomeFailed {
			return nil, false
		}
		at = append(at, i)
	}
	return at, true
}

// indices returns the indices of the events of evs that match.
func indices(evs []journeys.Event, match func(journeys.Event) bool) []int {
	var at []int
	for i, e := range evs {
		if match(e) {
			at = append(at, i)
		}
	}
	return at
}

// named matches the events of name in phase.
func named(name, phase string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == name && e.Phase == phase }
}

// recovery matches the recovery marks of name.
func recovery(name string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Kind == journeys.Recovery && e.Name == name }
}

// decode reads the data of e as a T, and false when it is not one.
func decode[T any](e journeys.Event) (T, bool) {
	var v T
	if err := json.Unmarshal(e.Data, &v); err != nil {
		return v, false
	}
	return v, true
}

// Run plays the device of the script above through client, the registered DeviceID of the serve at url, with repo as
// the session's directory. With drop set it closes client once the session has recorded the message and reconnects
// through url. It records each call and stream item on rec as Checks reads them, and returns the first call or stream
// that failed, or the first wait that ctx ended. Whether the system delivered the conversation is the verdict's to
// judge. Run closes the client it reconnects with, and leaves client open unless it drops it.
func Run(ctx context.Context, client *device.Client, url, repo string, rec journeys.Recorder, drop bool) error {
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	a := &actor{rec: rec, fail: fail, client: client}
	defer a.halt()
	if err := a.converse(ctx, url, repo, drop); err != nil {
		// A stream that failed ends every wait with its failure as the cause.
		return errors.Join(err, context.Cause(ctx))
	}
	return nil
}

// actor is the device as Run plays it: the client it talks through and its live streams. fail ends Run's waits with
// the failure of a stream.
type actor struct {
	rec         journeys.Recorder
	fail        context.CancelCauseFunc
	client      *device.Client
	reconnected bool
	live        *streams
}

// streams is one take and one watch the device opened, with the cursors it has read them to. A stream writes its own
// cursor; the device reads both once stop has returned.
type streams struct {
	wg       sync.WaitGroup
	stopping atomic.Bool
	cancel   context.CancelFunc
	take     int64
	watch    int64
}

// stop ends both streams: end, when set, ends them as the device's own act, and the streams' context ends them
// otherwise. It returns once both have stopped.
func (s *streams) stop(end func()) {
	s.stopping.Store(true)
	if end != nil {
		end()
	}
	s.cancel()
	s.wg.Wait()
}

// converse plays the script.
func (a *actor) converse(ctx context.Context, url, repo string, drop bool) error {
	if err := a.start(ctx, repo); err != nil {
		return err
	}
	if err := a.open(ctx, 0, 0); err != nil {
		return err
	}
	if err := a.await(ctx, "the end of the ready turn", turnEnds(isReady)); err != nil {
		return err
	}
	if err := a.send(ctx, sendAttempts); err != nil {
		return err
	}
	if drop {
		if err := a.reconnect(ctx, url); err != nil {
			return err
		}
	}
	if err := a.await(ctx, "the end of the message's turn", turnEnds(isMessage)); err != nil {
		return err
	}
	if err := a.awaitReceipt(ctx); err != nil {
		return err
	}
	a.live.stop(nil)
	if err := a.ack(ctx); err != nil {
		return err
	}
	return a.snapshot(ctx)
}

// halt stops the live streams, and closes the client Run reconnected with.
func (a *actor) halt() {
	if a.live != nil {
		a.live.stop(nil)
	}
	if a.reconnected {
		a.client.Close()
	}
}

// start starts SessionID in repo with Ready.
func (a *actor) start(ctx context.Context, repo string) error {
	begun, err := a.begin(nameStart, "", nil)
	if err != nil {
		return err
	}
	res, err := a.client.Control.Start(ctx, connect.NewRequest(&orreryv1.StartRequest{
		Id: SessionID, Dir: repo, Prompt: Ready, Harness: harness, Model: "fixture-claude",
	}))
	if err == nil && res.Msg.GetId() != SessionID {
		err = fmt.Errorf("started session %q, want %s", res.Msg.GetId(), SessionID)
	}
	return a.finish(begun, nil, err)
}

// send sends the message as attempt, answered with its receipt. A failed receipt fails the call.
func (a *actor) send(ctx context.Context, attempt int) error {
	msg := message()
	begun, err := a.begin(nameSend, strconv.Itoa(attempt), msg)
	if err != nil {
		return err
	}
	say := &orreryv1.SayRequest{Id: msg.Session, Text: msg.Text, PromptId: msg.PromptID}
	res, err := a.client.Inbox.Send(ctx, connect.NewRequest(&orreryv1.InboxSendRequest{
		Message: &orreryv1.ClientMessage{
			Id: msg.ID, DeviceSeq: msg.DeviceSeq, Composed: msg.Composed, Body: &orreryv1.ClientMessage_Say{Say: say},
		},
	}))
	if err != nil {
		return a.finish(begun, nil, err)
	}
	got := res.Msg.GetReceipt()
	msg.Receipt = &receipt{ID: got.GetId(), State: got.GetState().String()}
	if got.GetState() == orreryv1.ReceiptState_RECEIPT_STATE_FAILED {
		err = errFailed
	}
	return a.finish(begun, msg, err)
}

// reconnect drops the device once its watch shows the message's prompt: it closes the client, which ends both
// streams, opens a new client as DeviceID, replays the message, reopens both streams after their cursors and marks
// them resumed.
func (a *actor) reconnect(ctx context.Context, url string) error {
	if err := a.await(ctx, "the message's prompt", shows(isMessage)); err != nil {
		return err
	}
	a.live.stop(a.client.Close)
	a.mark(journeys.Recovery, nameDrop)
	next, err := device.New(url, DeviceID)
	if err != nil {
		return fmt.Errorf("reconnect as %s: %w", DeviceID, err)
	}
	a.client, a.reconnected = next, true
	a.mark(journeys.Recovery, nameReconnect)
	if sendErr := a.send(ctx, dropAttempts); sendErr != nil {
		return sendErr
	}
	if openErr := a.open(ctx, a.live.take, a.live.watch); openErr != nil {
		return openErr
	}
	a.mark(journeys.Barrier, nameResumed)
	return nil
}

// awaitReceipt waits until the device has taken the message's receipt. A failed receipt fails the wait.
func (a *actor) awaitReceipt(ctx context.Context) error {
	var got *receipt
	err := a.await(ctx, "the message's receipt", func(e journeys.Event) bool {
		t, ok := deviceEvent[taken](e, nameItem)
		if ok && t.Receipt != nil && t.Receipt.ID == MessageID {
			got = t.Receipt
		}
		return got != nil
	})
	if err != nil {
		return err
	}
	if got.State == orreryv1.ReceiptState_RECEIPT_STATE_FAILED.String() {
		return fmt.Errorf("take the receipt of %s: %w", MessageID, errFailed)
	}
	return nil
}

// ack acks the inbox and SessionID's conversation through the cursors of the stopped streams.
func (a *actor) ack(ctx context.Context) error {
	in := acked{Through: a.live.take, Session: SessionID, Transcript: SessionID, Seq: a.live.watch}
	begun, err := a.begin(nameAck, "", in)
	if err != nil {
		return err
	}
	_, err = a.client.Inbox.Ack(ctx, connect.NewRequest(&orreryv1.InboxAckRequest{
		Through:       in.Through,
		Conversations: []*orreryv1.ConversationAck{{Session: in.Session, Transcript: in.Transcript, Seq: in.Seq}},
	}))
	return a.finish(begun, nil, err)
}

// snapshot reads the first response of a fresh watch after 0, and ends the watch.
func (a *actor) snapshot(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := a.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&orreryv1.SessionsWatchConversationRequest{Id: SessionID, Limit: snapshotLimit},
	))
	if err != nil {
		return fmt.Errorf("open the snapshot watch: %w", err)
	}
	var msg *orreryv1.SessionsWatchConversationResponse
	if stream.Receive() {
		msg = stream.Msg()
	}
	cancel()
	// Once the snapshot is read, the stream ends with the cancellation the device asked for, which is no failure.
	ended := errors.Join(stream.Err(), stream.Close())
	if msg == nil {
		return fmt.Errorf("read the snapshot: %w", cmp.Or(ended, errEnded))
	}
	_, err = a.emit(journeys.Event{Kind: journeys.Protocol, Name: nameSnapshot, Phase: phaseEnd}, deltaOf(msg))
	return err
}

// open opens a take after the inbox cursor take and a watch of SessionID after the conversation cursor watch, as the
// device's live streams.
func (a *actor) open(ctx context.Context, take, watch int64) error {
	ctx, cancel := context.WithCancel(ctx)
	s := &streams{cancel: cancel, take: take, watch: watch}
	a.live = s
	takeStart, err := a.begin(nameTake, "", opened{After: take})
	if err != nil {
		return err
	}
	taking, err := a.client.Inbox.Take(ctx, connect.NewRequest(&orreryv1.InboxTakeRequest{After: take}))
	if err != nil {
		return a.finish(takeStart, nil, err)
	}
	s.wg.Add(1)
	go pump(a, s, takeStart, taking, func(msg *orreryv1.InboxTakeResponse) error {
		return a.took(s, takeStart, msg)
	})
	watchStart, err := a.begin(nameWatch, "", opened{After: watch})
	if err != nil {
		return err
	}
	watching, err := a.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&orreryv1.SessionsWatchConversationRequest{Id: SessionID, After: watch},
	))
	if err != nil {
		return a.finish(watchStart, nil, err)
	}
	s.wg.Add(1)
	go pump(a, s, watchStart, watching, func(msg *orreryv1.SessionsWatchConversationResponse) error {
		return a.read(s, watchStart, msg)
	})
	return nil
}

// took records one item of the take whose start is begun and moves the take's cursor to it. A keepalive records
// nothing.
func (a *actor) took(s *streams, begun journeys.Event, msg *orreryv1.InboxTakeResponse) error {
	if msg.GetNone() {
		return nil
	}
	t := taken{Seq: msg.GetSeq()}
	if r := msg.GetReceipt(); r != nil {
		t.Receipt = &receipt{ID: r.GetId(), State: r.GetState().String()}
	}
	e := journeys.Event{Kind: journeys.Protocol, Name: nameItem, Phase: phaseReceive, Cause: begun.ID}
	if _, err := a.emit(e, t); err != nil {
		return err
	}
	s.take = t.Seq
	return nil
}

// read records one response of the watch whose start is begun and moves the watch's cursor to it.
func (a *actor) read(s *streams, begun journeys.Event, msg *orreryv1.SessionsWatchConversationResponse) error {
	e := journeys.Event{Kind: journeys.Protocol, Name: nameDelta, Phase: phaseReceive, Cause: begun.ID}
	if _, err := a.emit(e, deltaOf(msg)); err != nil {
		return err
	}
	s.watch = msg.GetSeq()
	return nil
}

// pump records each response of stream until it ends. A stream that ends before the device stops it, or whose
// response cannot be recorded, records a failed end caused by begun and fails Run.
func pump[T any](
	a *actor, s *streams, begun journeys.Event, stream *connect.ServerStreamForClient[T], record func(*T) error,
) {
	defer s.wg.Done()
	var recorded error
	for recorded == nil && stream.Receive() {
		recorded = record(stream.Msg())
	}
	// A stream the device stops ends with the cancellation or close it asked for, which is no failure.
	ended := errors.Join(recorded, stream.Err(), stream.Close())
	if recorded == nil && s.stopping.Load() {
		if err := a.finish(begun, nil, nil); err != nil {
			a.fail(err)
		}
		return
	}
	a.fail(a.finish(begun, nil, cmp.Or(ended, errEnded)))
}

// await waits until an event of rec matches, as what.
func (a *actor) await(ctx context.Context, what string, match func(journeys.Event) bool) error {
	if _, err := a.rec.Await(ctx, match); err != nil {
		return fmt.Errorf("await %s: %w", what, err)
	}
	return nil
}

// begin records the start of call name with in as its data.
func (a *actor) begin(name, attempt string, in any) (journeys.Event, error) {
	return a.emit(journeys.Event{Kind: journeys.Protocol, Name: name, Phase: phaseStart, Attempt: attempt}, in)
}

// finish records the end of the call begun started, with out as its data, failed when failed is set, and returns
// failed.
func (a *actor) finish(begun journeys.Event, out any, failed error) error {
	end := journeys.Event{
		Kind: begun.Kind, Name: begun.Name, Phase: phaseEnd, Attempt: begun.Attempt, Cause: begun.ID,
	}
	if failed != nil {
		end.Outcome = outcomeFailed
	}
	if _, err := a.emit(end, out); err != nil {
		return errors.Join(failed, err)
	}
	if failed != nil {
		return fmt.Errorf("%s: %w", begun.Name, failed)
	}
	return nil
}

// mark records a device event with no data.
func (a *actor) mark(kind journeys.Kind, name string) {
	a.rec.Emit(journeys.Event{Source: source, Kind: kind, Name: name, Phase: phaseEnd})
}

// emit records e from the device, with the JSON of data as its Data when data is set.
func (a *actor) emit(e journeys.Event, data any) (journeys.Event, error) {
	e.Source = source
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return journeys.Event{}, fmt.Errorf("encode the data of %s: %w", e.Name, err)
		}
		e.Data = raw
	}
	return a.rec.Emit(e), nil
}

// turnEnds returns a matcher, for one Await, of the device's delta by which the turn of a prompt that begins matches
// has ended: a reply has followed that prompt, and the session's last reported state is not working.
func turnEnds(begins func(item) bool) func(journeys.Event) bool {
	begun, replied, state := false, false, ""
	return func(e journeys.Event) bool {
		d, ok := deviceEvent[delta](e, nameDelta)
		if !ok {
			return false
		}
		for _, it := range d.Items {
			replied = replied || (begun && it.Kind == kindReply)
			begun = begun || begins(it)
		}
		state = cmp.Or(d.State, state)
		return replied && state != "" && state != string(protocol.StateWorking)
	}
}

// shows matches the device's delta that holds an item that match matches.
func shows(match func(item) bool) func(journeys.Event) bool {
	return func(e journeys.Event) bool {
		d, ok := deviceEvent[delta](e, nameDelta)
		return ok && slices.ContainsFunc(d.Items, match)
	}
}

// deviceEvent reads e as a T when it is the device's stream event name.
func deviceEvent[T any](e journeys.Event, name string) (T, bool) {
	if e.Source != source || !named(name, phaseReceive)(e) {
		var zero T
		return zero, false
	}
	return decode[T](e)
}

// deltaOf is msg as the device records it.
func deltaOf(msg *orreryv1.SessionsWatchConversationResponse) delta {
	items := make([]item, 0, len(msg.GetItems()))
	for _, it := range msg.GetItems() {
		items = append(items, item{Kind: it.GetKind(), Text: it.GetText(), PromptID: it.GetPromptId()})
	}
	return delta{
		Transcript: msg.GetTranscript(),
		Seq:        msg.GetSeq(),
		Reset:      msg.GetReset_(),
		Items:      items,
		State:      msg.GetState().GetSession().GetState(),
	}
}

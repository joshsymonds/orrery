package conversation

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// misdelivered is a reply the peer of a misdelivery case gives in place of Reply.
const misdelivered = "Neptune."

// trace records a device's events in order, as the actor emits them to its recorder.
type trace struct {
	t      *testing.T
	events []journeys.Event
}

// emit records e from the device, with data as its JSON Data when data is not nil, and returns it.
func (tr *trace) emit(e journeys.Event, data any) journeys.Event {
	tr.t.Helper()
	e.Seq = uint64(len(tr.events) + 1)
	e.ID = fmt.Sprintf("device-%d", e.Seq)
	e.Source = source
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			tr.t.Fatalf("encode the data of %s: %v", e.Name, err)
		}
		e.Data = raw
	}
	tr.events = append(tr.events, e)
	return e
}

// call records a successful call: its start with in, and its end with out.
func (tr *trace) call(name, attempt string, in, out any) {
	tr.t.Helper()
	start := tr.emit(journeys.Event{Kind: journeys.Protocol, Name: name, Phase: "start", Attempt: attempt}, in)
	end := journeys.Event{Kind: journeys.Protocol, Name: name, Phase: "end", Attempt: attempt, Cause: start.ID}
	tr.emit(end, out)
}

// open records a watch or take opened after a cursor and returns its id, which its items name as their cause.
func (tr *trace) open(name string, after int64) string {
	tr.t.Helper()
	return tr.emit(journeys.Event{Kind: journeys.Protocol, Name: name, Phase: "start"}, opened{After: after}).ID
}

// delta records one response of the live watch.
func (tr *trace) delta(watch string, seq int64, reset bool, items ...item) {
	tr.t.Helper()
	tr.emit(journeys.Event{Kind: journeys.Protocol, Name: nameDelta, Phase: "receive", Cause: watch},
		delta{Transcript: SessionID, Seq: seq, Reset: reset, Items: items})
}

// item records one inbox item of take: an alert when r is nil, a receipt otherwise.
func (tr *trace) item(take string, seq int64, r *receipt) {
	tr.t.Helper()
	tr.emit(journeys.Event{Kind: journeys.Protocol, Name: nameItem, Phase: "receive", Cause: take},
		taken{Seq: seq, Receipt: r})
}

// send records one attempt of the message, answered with a receipt in state.
func (tr *trace) send(attempt int, state orreryv1.ReceiptState) {
	tr.t.Helper()
	msg := sent{
		ID: MessageID, DeviceSeq: 1, Composed: 1_700_000_000, Session: SessionID, Text: Prompt, PromptID: MessageID,
	}
	answered := msg
	answered.Receipt = &receipt{ID: MessageID, State: state.String()}
	tr.call(nameSend, strconv.Itoa(attempt), msg, answered)
}

// mark records an event with no data.
func (tr *trace) mark(kind journeys.Kind, name string) {
	tr.t.Helper()
	tr.emit(journeys.Event{Kind: kind, Name: name, Phase: "end"}, nil)
}

// variant is what one case changes in the conversation the device observes. Its zero value is the conversation the
// agreement asks for.
type variant struct {
	replies  []string                // the reply items after the message's prompt; nil is one Reply
	extra    int                     // further prompt items of the message the session recorded
	recorded string                  // the text the session recorded for the message; empty is Prompt
	receipts []orreryv1.ReceiptState // the message's receipt items taken; nil is one delivered receipt
	noStart  bool                    // the session start is missing
	noSnap   bool                    // the snapshot is missing
	ackEarly bool                    // the device acks before it reads the reply
	ack      func(*acked)            // changes what the device acks

	// The dropped-stream case only.
	noReplay    bool  // the device does not replay the message
	replayEarly bool  // the replay goes before the drop
	replyEarly  bool  // the reply reaches the device before the drop
	resetResume bool  // the resumed watch starts with a reset
	noResumed   bool  // the device never marks the streams resumed
	watchSkew   int64 // added to the cursor the resumed watch opens after
	takeSkew    int64 // added to the cursor the resumed take opens after
}

// ready is the start of the conversation: the Ready prompt and its answer.
func ready() []item {
	return []item{{Kind: "prompt", Text: Ready}, {Kind: "reply", Text: ReadyReply}}
}

// effects is the message's prompt as the session recorded it, followed by v.extra further copies of it.
func (v variant) effects() []item {
	text := v.recorded
	if text == "" {
		text = Prompt
	}
	prompts := make([]item, 0, 1+v.extra)
	for range 1 + v.extra {
		prompts = append(prompts, item{Kind: "prompt", Text: text, PromptID: MessageID})
	}
	return prompts
}

// answers is the reply items after the message's prompt.
func (v variant) answers() []item {
	texts := v.replies
	if texts == nil {
		texts = []string{Reply}
	}
	replies := make([]item, 0, len(texts))
	for _, text := range texts {
		replies = append(replies, item{Kind: "reply", Text: text})
	}
	return replies
}

// takeReceipts records the message's receipt items on take after seq, and returns the seq of the last item.
func (tr *trace) takeReceipts(take string, seq int64, v variant) int64 {
	tr.t.Helper()
	states := v.receipts
	if states == nil {
		states = []orreryv1.ReceiptState{orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED}
	}
	for _, state := range states {
		seq++
		tr.item(take, seq, &receipt{ID: MessageID, State: state.String()})
	}
	return seq
}

// ack records the device's ack through the inbox seq through and the conversation's seq, as v changes it.
func (tr *trace) ack(v variant, through, seq int64) {
	tr.t.Helper()
	a := acked{Through: through, Session: SessionID, Transcript: SessionID, Seq: seq}
	if v.ack != nil {
		v.ack(&a)
	}
	tr.call(nameAck, "", a, nil)
}

// snapshot records the fresh watch's reset at seq: the whole conversation.
func (tr *trace) snapshot(v variant, seq int64) {
	tr.t.Helper()
	if v.noSnap {
		return
	}
	items := slices.Concat(ready(), v.effects(), v.answers())
	tr.emit(journeys.Event{Kind: journeys.Protocol, Name: nameSnapshot, Phase: "end"},
		delta{Transcript: SessionID, Seq: seq, Reset: true, Items: items})
}

// happy is the device's events of a conversation with no drop.
func happy(t *testing.T, v variant) []journeys.Event {
	t.Helper()
	tr := &trace{t: t}
	if !v.noStart {
		tr.call(nameStart, "", nil, nil)
	}
	watch := tr.open(nameWatch, 0)
	take := tr.open(nameTake, 0)
	tr.delta(watch, 2, true, ready()...)
	tr.send(1, orreryv1.ReceiptState_RECEIPT_STATE_SENT)
	tr.delta(watch, 4, false, v.effects()...)
	through := tr.takeReceipts(take, 0, v)
	last := int64(4)
	if v.ackEarly {
		tr.ack(v, through, last)
	}
	if replies := v.answers(); len(replies) > 0 {
		tr.delta(watch, 6, false, replies...)
		last = 6
	}
	if !v.ackEarly {
		tr.ack(v, through, last)
	}
	tr.snapshot(v, last)
	return tr.events
}

// dropped is the device's events of a conversation whose device drops after the session recorded the message, and
// resumes. Before the drop the device has taken one alert, so its take cursor is 1, and read to seq 4. Further copies
// of the message's prompt arrive after the reconnect, as a replay that carried the message again would record them.
func dropped(t *testing.T, v variant) []journeys.Event {
	t.Helper()
	tr := &trace{t: t}
	if !v.noStart {
		tr.call(nameStart, "", nil, nil)
	}
	watch := tr.open(nameWatch, 0)
	take := tr.open(nameTake, 0)
	tr.delta(watch, 2, true, ready()...)
	tr.item(take, 1, nil)
	tr.send(1, orreryv1.ReceiptState_RECEIPT_STATE_SENT)
	tr.delta(watch, 4, false, v.effects()[:1]...)
	watchCursor, takeCursor := int64(4), int64(1)
	if v.replyEarly {
		tr.delta(watch, 6, false, v.answers()...)
		watchCursor = 6
	}
	if v.replayEarly {
		tr.send(2, orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED)
	}
	tr.mark(journeys.Recovery, nameDrop)
	tr.mark(journeys.Recovery, nameReconnect)
	if !v.replayEarly && !v.noReplay {
		tr.send(2, orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED)
	}
	resumedTake := tr.open(nameTake, takeCursor+v.takeSkew)
	resumedWatch := tr.open(nameWatch, watchCursor+v.watchSkew)
	if !v.noResumed {
		tr.mark(journeys.Barrier, nameResumed)
	}
	if v.takeSkew < 0 {
		// A take opened behind the cursor is sent the alert the device had taken again.
		tr.item(resumedTake, 1, nil)
	}
	through := tr.takeReceipts(resumedTake, takeCursor, v)
	if v.resetResume {
		tr.delta(resumedWatch, watchCursor, true)
	}
	last := watchCursor
	resumed := v.effects()[1:]
	if !v.replyEarly {
		resumed = append(resumed, v.answers()...)
	}
	if len(resumed) > 0 {
		tr.delta(resumedWatch, 6, false, resumed...)
		last = 6
	}
	tr.ack(v, through, last)
	tr.snapshot(v, last)
	return tr.events
}

// failing names the checks that did not pass, in order.
func failing(checks []journeys.Check) []string {
	var names []string
	for _, c := range checks {
		if !c.Pass {
			names = append(names, c.Name)
		}
	}
	return names
}

// TestChecksJudgeWhatTheDeviceObserved varies one observation of the conversation at a time. Each variation fails
// exactly the checks that cover it, and the verdict always answers every required check, in order.
func TestChecksJudgeWhatTheDeviceObserved(t *testing.T) {
	t.Parallel()
	noReceipt := []orreryv1.ReceiptState{}
	failedReceipt := []orreryv1.ReceiptState{orreryv1.ReceiptState_RECEIPT_STATE_FAILED}
	twoReceipts := []orreryv1.ReceiptState{
		orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED, orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED,
	}
	for _, tc := range []struct {
		name  string
		drop  bool
		build func(*testing.T, variant) []journeys.Event
		v     variant
		fail  []string
	}{
		{name: "conversation", build: happy},
		{
			name: "missing reply", build: happy, v: variant{replies: []string{}},
			fail: []string{CheckReply, CheckDelivery, CheckAck},
		},
		{
			name: "duplicated reply", build: happy, v: variant{replies: []string{Reply, Reply}},
			fail: []string{CheckReply, CheckDelivery},
		},
		{
			name: "misdelivered reply", build: happy, v: variant{replies: []string{misdelivered}},
			fail: []string{CheckReply},
		},
		{
			name: "duplicated effect", build: happy, v: variant{extra: 1},
			fail: []string{CheckMessage, CheckDelivery},
		},
		{
			name: "altered message", build: happy, v: variant{recorded: "Journey conversation: name a moon."},
			fail: []string{CheckMessage},
		},
		{
			name: "missing receipt", build: happy, v: variant{receipts: noReceipt},
			fail: []string{CheckReceipt, CheckAck},
		},
		{name: "failed receipt", build: happy, v: variant{receipts: failedReceipt}, fail: []string{CheckReceipt}},
		{name: "duplicated receipt", build: happy, v: variant{receipts: twoReceipts}, fail: []string{CheckReceipt}},
		{name: "missing start", build: happy, v: variant{noStart: true}, fail: []string{CheckStarted}},
		{name: "missing snapshot", build: happy, v: variant{noSnap: true}, fail: []string{CheckMessage, CheckReply}},
		{
			name: "ack behind the inbox cursor", build: happy, v: variant{ack: func(a *acked) { a.Through-- }},
			fail: []string{CheckAck},
		},
		{
			name: "ack behind the conversation cursor", build: happy, v: variant{ack: func(a *acked) { a.Seq-- }},
			fail: []string{CheckAck},
		},
		{
			name: "ack of another conversation", build: happy,
			v:    variant{ack: func(a *acked) { a.Transcript = "f00df00df00df00df00df00df00df00d" }},
			fail: []string{CheckAck},
		},
		{name: "ack before the reply", build: happy, v: variant{ackEarly: true}, fail: []string{CheckAck}},
		{name: "drop where none was expected", build: dropped, fail: []string{CheckSent}},
		{name: "dropped conversation", drop: true, build: dropped},
		{
			name: "misdelivered reply after a drop", drop: true, build: dropped,
			v: variant{replies: []string{misdelivered}}, fail: []string{CheckReply},
		},
		{
			name: "replay duplicates the effect", drop: true, build: dropped, v: variant{extra: 1},
			fail: []string{CheckMessage, CheckDelivery, CheckReplay},
		},
		{
			name: "missing replay", drop: true, build: dropped, v: variant{noReplay: true},
			fail: []string{CheckSent, CheckReplay},
		},
		{
			name: "replay before the drop", drop: true, build: dropped, v: variant{replayEarly: true},
			fail: []string{CheckReplay},
		},
		{
			name: "watch resumed past the cursor", drop: true, build: dropped, v: variant{watchSkew: 1},
			fail: []string{CheckResume},
		},
		{
			name: "take resumed behind the cursor", drop: true, build: dropped, v: variant{takeSkew: -1},
			fail: []string{CheckResume},
		},
		{
			name: "reply before the drop", drop: true, build: dropped, v: variant{replyEarly: true},
			fail: []string{CheckResume},
		},
		{
			name: "resumed watch resets", drop: true, build: dropped, v: variant{resetResume: true},
			fail: []string{CheckResume},
		},
		{
			name: "missing resumed barrier", drop: true, build: dropped, v: variant{noResumed: true},
			fail: []string{CheckResume},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Checks(tc.build(t, tc.v), tc.drop)
			names := make([]string, 0, len(got))
			for _, c := range got {
				names = append(names, c.Name)
			}
			if want := Required(tc.drop); !slices.Equal(names, want) {
				t.Fatalf("checks = %v, want exactly %v", names, want)
			}
			if failed := failing(got); !slices.Equal(failed, tc.fail) {
				t.Errorf("failing checks = %v, want %v", failed, tc.fail)
			}
		})
	}
}

// TestVerdictAcceptsTheAgreedConversation passes the shared verdict on both cases' conversations, and fails it on a
// run that observed nothing.
func TestVerdictAcceptsTheAgreedConversation(t *testing.T) {
	t.Parallel()
	for _, drop := range []bool{false, true} {
		build := happy
		if drop {
			build = dropped
		}
		if err := journeys.Verify(Required(drop), Checks(build(t, variant{}), drop)); err != nil {
			t.Errorf("drop %v: %v", drop, err)
		}
	}
	if err := journeys.Verify(Required(false), Checks(nil, false)); err == nil {
		t.Error("the verdict passed a run that observed nothing")
	}
}

// TestChecksReadOnlyTheDevice keeps the verdict independent of the other actors: the same events recorded by another
// source, such as a peer that reuses the device's names, change nothing.
func TestChecksReadOnlyTheDevice(t *testing.T) {
	t.Parallel()
	base := happy(t, variant{})
	mixed := make([]journeys.Event, 0, 2*len(base))
	for i, e := range base {
		copied := e
		copied.Source = "peer"
		copied.ID = fmt.Sprintf("peer-%d", i+1)
		mixed = append(mixed, e, copied)
	}
	if failed := failing(Checks(mixed, false)); len(failed) != 0 {
		t.Errorf("failing checks = %v, want none: another source's events were judged", failed)
	}
}

// TestResumedMarksOnlyTheDeviceBarrier is the predicate the dropped-stream peer awaits: the device's resumed barrier,
// and no event that only shares its name.
func TestResumedMarksOnlyTheDeviceBarrier(t *testing.T) {
	t.Parallel()
	mark := journeys.Event{Source: source, Kind: journeys.Barrier, Name: nameResumed, Phase: "end"}
	if !Resumed(mark) {
		t.Fatalf("Resumed(%+v) = false, want the device's mark", mark)
	}
	for name, e := range map[string]journeys.Event{
		"another source": {Source: "peer", Kind: journeys.Barrier, Name: nameResumed, Phase: "end"},
		"another kind":   {Source: source, Kind: journeys.Recovery, Name: nameResumed, Phase: "end"},
		"another name":   {Source: source, Kind: journeys.Barrier, Name: nameReconnect, Phase: "end"},
	} {
		if Resumed(e) {
			t.Errorf("%s: Resumed(%+v) = true", name, e)
		}
	}
}

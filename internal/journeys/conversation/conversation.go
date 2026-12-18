// Package conversation freezes one owner conversation through Orrery's public Connect services, as the registered
// journey device sees it. The session starts through Control.Start. The device sends its message through Inbox.Send,
// takes the settled receipt from Inbox.Take, reads the reply from Sessions.WatchConversation and acknowledges both
// cursors through Inbox.Ack. The dropped-stream case closes the device mid-conversation, reconnects, replays the same
// message and resumes both streams from the device's cursors.
//
// The actor records every call and stream item as a device event. Required and Checks judge those events alone, so
// the same fixture and actors pass or fail by what the system delivered.
package conversation

import "github.com/joshsymonds/orrery/internal/journeys"

// The script of the conversation. The device starts SessionID through Control.Start with harness claude, the
// fixture's repository as its directory and Ready as its first prompt, then sends Prompt as the say of message
// MessageID, device_seq 1. The fixture's executable peer plays the model:
//
//   - a turn whose prompt contains Ready answers ReadyReply;
//   - a turn whose prompt contains Prompt answers Reply. In the dropped-stream case the peer first waits for the
//     device's resumed mark, rec.Await(ctx, Resumed), so the reply lands after the reconnect and reaches the device
//     only on its resumed watch.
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
// ends with Outcome "failed".
//
//	start      Protocol  start, end           Control.Start of SessionID
//	watch      Protocol  start      opened    a live Sessions.WatchConversation opened after a cursor
//	delta      Protocol  end        delta     one response of a live watch, caused by its watch start
//	take       Protocol  start      opened    an Inbox.Take opened after a cursor
//	item       Protocol  end        taken     one item of a take, caused by its take start; keepalives are left out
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

// opened is the cursor a watch or take was opened after.
type opened struct {
	After int64 `json:"after"`
}

// delta is one SessionsWatchConversationResponse as the device read it.
type delta struct {
	Transcript string `json:"transcript"`
	Seq        int64  `json:"seq"`
	Reset      bool   `json:"reset"`
	Items      []item `json:"items,omitempty"`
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

// Checks judges the device's events. The verdict is not written yet, so every required check fails.
func Checks(_ []journeys.Event, drop bool) []journeys.Check {
	required := Required(drop)
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}

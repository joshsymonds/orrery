// Package restart freezes R7's controller restart: a message sent through the public inbox while startup adoption is
// pending, after the session's holder has rotated its spool, reaches the same surviving process exactly once.
//
// Run, given a fresh world and the registered device DeviceID, starts SessionID through Control.Start with harness
// claude, model fixture-claude, the world's repository as its directory and First as its prompt. The peer answers
// First with one reply, ReplyOne followed by padding that carries the turn's output past one holder spool segment
// (holder.DefaultSegmentBytes). Run waits until the session's holder directory under the world's private HOME, found
// through holder.HoldersDir and holder.SessionDir, no longer holds its first segment, and records its listing. It
// stops the node, then the daemon, and restarts the daemon. Before the node returns, so adoption is still pending, it
// sends Second as message MessageID through Inbox.Send and expects a queued receipt. It restarts the node, takes the
// message's receipts through Inbox.Take until one is delivered, replays the identical message, and reads the
// conversation from 0 once. The peer answers Second with ReplyTwo. Run waits only on events and streams, never on
// a timer or a repeated poll.
//
// Checks judges three sources and nothing else: the actor's own events, the fixture's process events for the daemon
// and the node, and the peer's director process and prompts. A peer event of a short role (title, headline, closure)
// is not the session's process and is left out.
package restart

import "github.com/joshsymonds/orrery/internal/journeys"

// The script of the restart.
const (
	// SessionID is the headless session the device starts. A holder directory is named by it.
	SessionID = "4e57a47e4e57a47e4e57a47e4e57a47e"
	// DeviceID is the device the fixture registered.
	DeviceID = "journey-device"
	// First is the session's first prompt, which Control.Start requires.
	First = "Journey restart: say that you are ready."
	// ReplyOne starts the peer's answer to First. The rest of that answer is padding.
	ReplyOne = "Ready."
	// MessageID is the id the device mints for Second, and replays unchanged.
	MessageID = "journey-restart-message"
	// Second is the text of the device's message, sent while adoption is pending.
	Second = "Journey restart: name the planet after Uranus."
	// ReplyTwo is the peer's answer to Second.
	ReplyTwo = "Neptune."
)

// The checks of the verdict, in the order Checks answers them.
const (
	// CheckStarted holds when the actor started the session exactly once, and the start did not fail.
	CheckStarted = "started"
	// CheckRotated holds when the actor recorded exactly one spool listing, after the director's prompt of First and
	// before the node's first exit, and the listing has no segment at offset 0 but at least one other segment.
	CheckRotated = "rotated"
	// CheckRestarted holds when the fixture's daemon and node events begin, in order: daemon start, daemon ready, node
	// start, node exit, daemon exit, daemon start, daemon ready, node start; and every later one of them is an exit
	// recorded after the actor's last event, as the world's close makes them.
	CheckRestarted = "restarted"
	// CheckQueued holds when the actor's first send of the message started after the second daemon ready and ended
	// before the second node start, carried MessageID, SessionID, Second and prompt id MessageID, and was answered
	// with a receipt of MessageID that is queued and has not failed.
	CheckQueued = "queued"
	// CheckSettled holds when no receipt of MessageID the actor took failed, none was delivered before the second node
	// start, and one was delivered after it and before the second send starts.
	CheckSettled = "settled"
	// CheckReplayed holds when the actor sent the message exactly twice, identically, the second send starting after
	// the first delivered receipt and answered with a delivered receipt of MessageID.
	CheckReplayed = "replayed"
	// CheckSurvived holds when the peer started exactly one director process, named process-<pid>, before the
	// director's first prompt, and every director prompt names that process.
	CheckSurvived = "survived"
	// CheckOnce holds when the director received exactly two prompts: the first carries First once and not Second, the
	// second carries Second once and not First and is recorded after the second node start.
	CheckOnce = "once"
	// CheckReply holds when the actor read exactly one snapshot, whose prompts are First and then Second with prompt id
	// MessageID, with exactly one reply between them that starts with ReplyOne and exactly one reply after Second,
	// ReplyTwo.
	CheckReply = "reply"
)

// The actor's events. Every one has Source "restart" and Data holding the JSON of the type named.
//
//	start     Protocol  start, end            Control.Start of SessionID; a failed start ends with Outcome "failed"
//	spool     Barrier   end         spool     the session's holder segments, once the first was gone
//	send      Protocol  start, end  sent      Inbox.Send of the message, Attempt "1", "2"; the end has the receipt
//	receipt   Protocol  end         receipt   one receipt of the message taken through Inbox.Take
//	snapshot  Protocol  end         snapshot  the first response of a watch of SessionID after 0, read last
const (
	actorSource  = "restart"
	nameStart    = "start"
	nameSpool    = "spool"
	nameSend     = "send"
	nameReceipt  = "receipt"
	nameSnapshot = "snapshot"
)

// The fixture's process events the verdict reads: Source "fixture", Kind Process, Phase start, ready or exit.
const (
	fixtureSource = "fixture"
	nameDaemon    = "daemon"
	nameNode      = "node"
	phaseStart    = "start"
	phaseReady    = "ready"
	phaseExit     = "exit"
)

// The peer's events the verdict reads: Source "peer", Phase start; a process is Kind Process named model with Attempt
// process-<pid>, a prompt is Kind Prompt named turn with its process's Attempt and Data holding the bytes of its
// input. Events of shortRoles are not the session's.
const (
	peerSource    = "peer"
	nameModel     = "model"
	nameTurn      = "turn"
	roleDirector  = "director"
	processPrefix = "process-"
)

// shortRoles are the one-shot launches that title, headline and close a session.
var shortRoles = []string{"title", "headline", "closure"}

// The holder's spool segment names: segmentPrefix and the segment's starting offset in 20 digits, as holder names them.
const (
	segmentPrefix = "stdout-"
	firstSegment  = segmentPrefix + "00000000000000000000"
)

// spool is the listing of the session's holder spool segments.
type spool struct {
	Segments []string `json:"segments"`
}

// sent is the message an Inbox.Send carried. Receipt is the receipt the call answered, set on the end only.
type sent struct {
	ID        string   `json:"id"`
	DeviceSeq int64    `json:"deviceSeq"`
	Session   string   `json:"session"`
	Text      string   `json:"text"`
	PromptID  string   `json:"promptId"`
	Receipt   *receipt `json:"receipt,omitempty"`
}

// receipt is a MessageReceipt: the message's id, its ReceiptState by name and whether it waits for its host.
type receipt struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Queued bool   `json:"queued"`
}

// snapshot is the conversation as one reset delta carries it.
type snapshot struct {
	Items []item `json:"items"`
}

// item is one conversation item.
type item struct {
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	PromptID string `json:"promptId,omitempty"`
}

// Required names every check of the restart.
func Required() []string {
	return []string{
		CheckStarted, CheckRotated, CheckRestarted, CheckQueued, CheckSettled, CheckReplayed, CheckSurvived,
		CheckOnce, CheckReply,
	}
}

// Checks judges the recorded events. The verdict is not written yet, so every required check fails.
func Checks(_ []journeys.Event) []journeys.Check {
	required := Required()
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}

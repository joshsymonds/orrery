// Package restart freezes R7's controller restart: a message sent through the public inbox while startup adoption is
// pending, after the session's holder has rotated its spool, reaches the same surviving process exactly once.
//
// Run, given a fresh world and the registered device DeviceID, starts SessionID through Control.Start with harness
// claude, model fixture-claude, the world's repository as its directory and First as its prompt. The peer answers
// First with one reply, ReplyOne followed by padding that carries the turn's output past one holder spool segment
// (holder.DefaultSegmentBytes). Once a conversation watch shows that reply with the turn done, Run waits, on inotify,
// until the session's holder directory under the world's private HOME, found through holder.HoldersDir and
// holder.SessionDir, no longer holds its first segment, and records its listing. It stops the node, then the daemon,
// and restarts the daemon. Before the node returns, so adoption is still pending, it sends Second as message MessageID
// through Inbox.Send. It restarts the node, takes the message's receipts through Inbox.Take until one is delivered,
// replays the identical message, watches until the conversation holds ReplyTwo, the peer's answer to Second, with the
// turn done, and then reads the conversation from 0 once. Run waits only on events and streams, never on a timer or a
// repeated poll, and leaves every judgement to Checks.
//
// Checks judges three sources and nothing else: the actor's own events, the fixture's process events for the daemon
// and the node, and the peer's director process and prompts. A peer event of a short role (title, headline, closure)
// is not the session's process and is left out.
package restart

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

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
	actorSource   = "restart"
	nameStart     = "start"
	nameSpool     = "spool"
	nameSend      = "send"
	nameReceipt   = "receipt"
	nameSnapshot  = "snapshot"
	phaseEnd      = "end"
	outcomeFailed = "failed"
)

// The conversation item kinds the snapshot is judged by.
const (
	kindPrompt = "prompt"
	kindReply  = "reply"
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
const secondLaunch = 2
const expectedPrompts = 2

func shortRoles() []string { return []string{"title", "headline", "closure"} }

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

// Checks judges the recorded events, answering every check Required names in its order.
func Checks(events []journeys.Event) []journeys.Check {
	v := read(events)
	return []journeys.Check{
		{Name: CheckStarted, Pass: v.started()},
		{Name: CheckRotated, Pass: v.rotated()},
		{Name: CheckRestarted, Pass: v.restarted()},
		{Name: CheckQueued, Pass: v.queued()},
		{Name: CheckSettled, Pass: v.settled()},
		{Name: CheckReplayed, Pass: v.replayed()},
		{Name: CheckSurvived, Pass: v.survived()},
		{Name: CheckOnce, Pass: v.once()},
		{Name: CheckReply, Pass: v.reply()},
	}
}

// mark is a judged event with its place in the recording, which orders events of different sources.
type mark struct {
	journeys.Event
	pos int
}

// view is the recording as the verdict reads it: the actor's events, the fixture's daemon and node events, and the
// session's own peer processes and prompts, each in recorded order. last is the place of the actor's last event, or -1.
type view struct {
	actor, fixture, processes, prompts []mark
	last                               int
}

// read sorts events into a view, leaving out every event of another source and every short role's.
func read(events []journeys.Event) view {
	v := view{last: -1}
	for i, e := range events {
		m := mark{Event: e, pos: i}
		switch {
		case e.Source == actorSource:
			v.actor, v.last = append(v.actor, m), i
		case e.Source == fixtureSource && e.Kind == journeys.Process && (e.Name == nameDaemon || e.Name == nameNode):
			v.fixture = append(v.fixture, m)
		case e.Source == peerSource && e.Phase == phaseStart && !slices.Contains(shortRoles(), e.Role):
			v.addPeer(m)
		}
	}
	return v
}

// addPeer keeps a peer event of the session: a process start or a prompt.
func (v *view) addPeer(m mark) {
	switch {
	case m.Kind == journeys.Process && m.Name == nameModel:
		v.processes = append(v.processes, m)
	case m.Kind == journeys.Prompt && m.Name == nameTurn:
		v.prompts = append(v.prompts, m)
	}
}

// named is the actor's events of name in phase.
func (v *view) named(name, phase string) []mark {
	var out []mark
	for _, m := range v.actor {
		if m.Name == name && m.Phase == phase {
			out = append(out, m)
		}
	}
	return out
}

// nth is the place of the n-th fixture event of name in phase, counting from 1, or -1 when there are fewer.
func (v *view) nth(name, phase string, n int) int {
	for _, m := range v.fixture {
		if m.Name == name && m.Phase == phase {
			if n--; n == 0 {
				return m.pos
			}
		}
	}
	return -1
}

// call is one recorded actor call: its start, its end (pos -1 when it never ended) and their decoded data.
type call struct {
	start, end mark
	in, out    sent
	ok         bool
}

// sends pairs each send start with the end it caused, in the order the sends started.
func (v *view) sends() []call {
	ends := v.named(nameSend, phaseEnd)
	calls := make([]call, 0, len(ends))
	for _, s := range v.named(nameSend, phaseStart) {
		c := call{start: s, end: mark{pos: -1}}
		in, inOK := decode[sent](s.Data)
		c.in = in
		if i := slices.IndexFunc(ends, func(e mark) bool { return e.Cause == s.ID }); i >= 0 {
			out, outOK := decode[sent](ends[i].Data)
			c.end, c.out = ends[i], out
			c.ok = inOK && outOK && c.end.Outcome != outcomeFailed && out.Receipt != nil
		}
		calls = append(calls, c)
	}
	return calls
}

// receipts is the actor's taken receipts of MessageID.
func (v *view) receipts() []mark {
	var out []mark
	for _, m := range v.named(nameReceipt, phaseEnd) {
		if r, ok := decode[receipt](m.Data); ok && r.ID == MessageID {
			out = append(out, m)
		}
	}
	return out
}

func (v *view) started() bool {
	starts, ends := v.named(nameStart, phaseStart), v.named(nameStart, phaseEnd)
	return len(starts) == 1 && len(ends) == 1 && ends[0].Cause == starts[0].ID && ends[0].Outcome != outcomeFailed
}

func (v *view) rotated() bool {
	spools := v.named(nameSpool, phaseEnd)
	first := slices.IndexFunc(v.prompts, func(m mark) bool { return bytes.Contains(m.Data, []byte(First)) })
	exit := v.nth(nameNode, phaseExit, 1)
	if len(spools) != 1 || first < 0 || exit < 0 || spools[0].pos < v.prompts[first].pos || spools[0].pos > exit {
		return false
	}
	listing, ok := decode[spool](spools[0].Data)
	return ok && !slices.Contains(listing.Segments, firstSegment) && slices.ContainsFunc(listing.Segments,
		func(s string) bool { return strings.HasPrefix(s, segmentPrefix) })
}

func (v *view) restarted() bool {
	want := []struct{ name, phase string }{
		{nameDaemon, phaseStart}, {nameDaemon, phaseReady}, {nameNode, phaseStart}, {nameNode, phaseExit},
		{nameDaemon, phaseExit}, {nameDaemon, phaseStart}, {nameDaemon, phaseReady}, {nameNode, phaseStart},
	}
	if len(v.fixture) < len(want) {
		return false
	}
	for i, w := range want {
		if v.fixture[i].Name != w.name || v.fixture[i].Phase != w.phase {
			return false
		}
	}
	for _, m := range v.fixture[len(want):] {
		if m.Phase != phaseExit || m.pos < v.last {
			return false
		}
	}
	return true
}

func (v *view) queued() bool {
	sends := v.sends()
	ready, node := v.nth(nameDaemon, phaseReady, secondLaunch), v.nth(nameNode, phaseStart, secondLaunch)
	if len(sends) == 0 || ready < 0 || node < 0 {
		return false
	}
	s := sends[0]
	return s.ok && s.start.pos > ready && s.end.pos < node && s.in.ID == MessageID && s.in.Session == SessionID &&
		s.in.Text == Second && s.in.PromptID == MessageID &&
		s.out.Receipt.ID == MessageID && s.out.Receipt.Queued && !isFailed(s.out.Receipt.State)
}

func (v *view) settled() bool {
	node := v.nth(nameNode, phaseStart, secondLaunch)
	replay := math.MaxInt
	if starts := v.named(nameSend, phaseStart); len(starts) > 1 {
		replay = starts[1].pos
	}
	settled := false
	for _, m := range v.receipts() {
		r, _ := decode[receipt](m.Data)
		switch {
		case isFailed(r.State), isDelivered(r.State) && m.pos < node:
			return false
		case isDelivered(r.State) && m.pos < replay:
			settled = true
		}
	}
	return node >= 0 && settled
}

func (v *view) replayed() bool {
	sends := v.sends()
	receipts := v.receipts()
	settledAt := slices.IndexFunc(receipts, func(m mark) bool {
		r, _ := decode[receipt](m.Data)
		return isDelivered(r.State)
	})
	if len(sends) != 2 || settledAt < 0 || !sends[0].ok || !sends[1].ok {
		return false
	}
	replay := sends[1]
	return sends[0].in == replay.in && replay.start.pos > receipts[settledAt].pos &&
		replay.out.Receipt.ID == MessageID && isDelivered(replay.out.Receipt.State)
}

func (v *view) survived() bool {
	if len(v.processes) != 1 || len(v.prompts) == 0 {
		return false
	}
	p := v.processes[0]
	pid, ok := strings.CutPrefix(p.Attempt, processPrefix)
	if n, err := strconv.Atoi(pid); !ok || err != nil || n <= 0 || p.pos > v.prompts[0].pos {
		return false
	}
	return !slices.ContainsFunc(v.prompts, func(m mark) bool { return m.Attempt != p.Attempt })
}

func (v *view) once() bool {
	node := v.nth(nameNode, phaseStart, secondLaunch)
	if len(v.prompts) != 2 || node < 0 {
		return false
	}
	first, second := v.prompts[0], v.prompts[1]
	return carriesOnly(first.Data, First, Second) && carriesOnly(second.Data, Second, First) && second.pos > node
}

func (v *view) reply() bool {
	snaps := v.named(nameSnapshot, phaseEnd)
	if len(snaps) != 1 {
		return false
	}
	s, ok := decode[snapshot](snaps[0].Data)
	if !ok {
		return false
	}
	var prompts []int
	for i, it := range s.Items {
		if it.Kind == kindPrompt {
			prompts = append(prompts, i)
		}
	}
	if len(prompts) != expectedPrompts {
		return false
	}
	one, two := s.Items[prompts[0]], s.Items[prompts[1]]
	between, after := replies(s.Items[prompts[0]:prompts[1]]), replies(s.Items[prompts[1]:])
	return one.Text == First && two.Text == Second && two.PromptID == MessageID &&
		len(between) == 1 && strings.HasPrefix(between[0], ReplyOne) && len(after) == 1 && after[0] == ReplyTwo
}

// replies is the text of each reply among items.
func replies(items []item) []string {
	var out []string
	for _, it := range items {
		if it.Kind == kindReply {
			out = append(out, it.Text)
		}
	}
	return out
}

// carriesOnly reports whether data holds want exactly once and not at all.
func carriesOnly(data []byte, want, not string) bool {
	return bytes.Count(data, []byte(want)) == 1 && !bytes.Contains(data, []byte(not))
}

func isDelivered(state string) bool {
	return state == orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED.String()
}

func isFailed(state string) bool {
	return state == orreryv1.ReceiptState_RECEIPT_STATE_FAILED.String()
}

// decode reads data as the JSON of a T.
func decode[T any](data []byte) (T, bool) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err == nil
}

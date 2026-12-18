package restart

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"testing"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// The peer's processes: the one that survives the restart, and the one a relaunch would start.
const (
	survivor   = processPrefix + "4242"
	relaunched = processPrefix + "5151"
)

func delivered() string { return orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED.String() }
func sentState() string { return orreryv1.ReceiptState_RECEIPT_STATE_SENT.String() }
func failState() string { return orreryv1.ReceiptState_RECEIPT_STATE_FAILED.String() }
func rotatedSegment() string {
	return fmt.Sprintf("%s%020d", segmentPrefix, holder.DefaultSegmentBytes)
}

// trace records the run's events in the order the recorder receives them.
type trace struct {
	t      *testing.T
	events []journeys.Event
}

// emit records e with data as its JSON Data when data is not nil, and returns it.
func (tr *trace) emit(e journeys.Event, data any) journeys.Event {
	tr.t.Helper()
	e.Seq = uint64(len(tr.events) + 1)
	e.ID = fmt.Sprintf("%s-%d", e.Source, e.Seq)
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

// fixture records a process event of the world's supervisor.
func (tr *trace) fixture(name, phase, outcome string) {
	tr.t.Helper()
	e := journeys.Event{Source: fixtureSource, Kind: journeys.Process, Name: name, Phase: phase, Outcome: outcome}
	tr.emit(e, nil)
}

// call records an actor call: its start with in and its end with out.
func (tr *trace) call(name, attempt string, in, out any) {
	tr.t.Helper()
	start := tr.emit(journeys.Event{Source: actorSource, Kind: journeys.Protocol, Name: name, Phase: "start",
		Attempt: attempt}, in)
	tr.emit(journeys.Event{Source: actorSource, Kind: journeys.Protocol, Name: name, Phase: "end", Attempt: attempt,
		Cause: start.ID}, out)
}

// send records one Inbox.Send of a message with id, answered with a receipt of id in state, queued or not.
func (tr *trace) send(attempt int, id, state string, queued bool) {
	tr.t.Helper()
	msg := sent{ID: id, DeviceSeq: 1, Session: SessionID, Text: Second, PromptID: id}
	answered := msg
	answered.Receipt = &receipt{ID: id, State: state, Queued: queued}
	tr.call(nameSend, strconv.Itoa(attempt), msg, answered)
}

// end records an actor observation with data.
func (tr *trace) end(kind journeys.Kind, name string, data any) {
	tr.t.Helper()
	tr.emit(journeys.Event{Source: actorSource, Kind: kind, Name: name, Phase: "end"}, data)
}

// process records the peer's start of a director process.
func (tr *trace) process(attempt string) {
	tr.t.Helper()
	tr.emit(journeys.Event{Source: peerSource, Kind: journeys.Process, Name: nameModel, Phase: "start",
		Role: roleDirector, Harness: "claude", Model: "fixture-claude", Attempt: attempt}, nil)
}

// prompt records the director process attempt reading one stream-json input line carrying text.
func (tr *trace) prompt(attempt, text string) {
	tr.t.Helper()
	data := input(tr.t, text)
	tr.emit(journeys.Event{Source: peerSource, Kind: journeys.Prompt, Name: nameTurn, Phase: "start",
		Role: roleDirector, Harness: "claude", Attempt: attempt, Bytes: len(data)}, nil)
	tr.events[len(tr.events)-1].Data = data
}

// short records a one-shot launch of role that reads the session's text, as title, headline and closure do. Its
// input carries Second, so a verdict that counted it would see the message twice.
func (tr *trace) short(role string) {
	tr.t.Helper()
	e := journeys.Event{Source: peerSource, Kind: journeys.Process, Name: nameModel, Phase: "start", Role: role,
		Harness: "claude", Attempt: role}
	tr.emit(e, nil)
	e.Kind, e.Name = journeys.Prompt, "metadata"
	data := input(tr.t, First+"\n"+Second)
	e.Bytes = len(data)
	tr.emit(e, nil)
	tr.events[len(tr.events)-1].Data = data
}

// input is a Claude stream-json user line carrying text, as the peer reads it from stdin.
func input(t *testing.T, text string) []byte {
	t.Helper()
	type content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type message struct {
		Role    string    `json:"role"`
		Content []content `json:"content"`
	}
	line, err := json.Marshal(struct {
		Type    string  `json:"type"`
		Message message `json:"message"`
	}{Type: "user", Message: message{Role: "user", Content: []content{{Type: "text", Text: text}}}})
	if err != nil {
		t.Fatalf("encode an input line: %v", err)
	}
	return append(line, '\n')
}

// variant is one observation of the restart changed from what the agreement asks for. Its zero value is the agreed
// restart.
type variant struct {
	noStart     bool     // the session start is missing
	segments    []string // the spool listing; nil is the rotated listing
	spoolLate   bool     // the spool is listed after the node stopped
	daemonFirst bool     // the daemon stops before the node
	nodeEarly   bool     // the node restarts before the restarted daemon is ready
	crash       bool     // the restarted daemon fails before the actor finishes
	sentLate    bool     // the first send goes after the node restarted
	unqueued    bool     // the first send is answered delivered, not queued
	receipts    []string // the receipt states taken after the node restarted; nil is one delivered
	replayID    string   // the id of the replay; empty is MessageID
	noReplay    bool     // the device never replays the message
	replayEarly bool     // the replay goes before any receipt is taken
	relaunch    bool     // Second reaches a new director process
	fromZero    bool     // a new director process reads First again before Second
	twice       bool     // Second reaches the director twice
	noSecond    bool     // Second never reaches the director
	secondEarly bool     // Second reaches the director before the node restarted
	repeatFirst bool     // the director's second input carries First as well
	replyTwo    string   // the snapshot's reply to Second; empty is ReplyTwo
	extraEffect bool     // the snapshot holds Second twice
	noSnapshot  bool     // the snapshot is missing
}

// restart is the recorder's events of a restart as v changes it, from the world's start to its close.
func restart(t *testing.T, v variant) []journeys.Event {
	t.Helper()
	tr := &trace{t: t}
	tr.fixture(nameDaemon, phaseStart, "")
	tr.fixture(nameDaemon, phaseReady, "")
	tr.fixture(nameNode, phaseStart, "")
	tr.fixture("serve", phaseStart, "")
	tr.fixture("serve", phaseReady, "")
	if !v.noStart {
		tr.call(nameStart, "", nil, nil)
	}
	tr.short("title")
	tr.process(survivor)
	tr.prompt(survivor, First)
	listing := spool{Segments: v.segments}
	if v.segments == nil {
		listing.Segments = []string{rotatedSegment()}
	}
	if !v.spoolLate {
		tr.end(journeys.Barrier, nameSpool, listing)
	}
	stops := []string{nameNode, nameDaemon}
	if v.daemonFirst {
		slices.Reverse(stops)
	}
	for _, name := range stops {
		tr.fixture(name, phaseExit, "stopped")
	}
	if v.spoolLate {
		tr.end(journeys.Barrier, nameSpool, listing)
	}
	tr.fixture(nameDaemon, phaseStart, "")
	if v.nodeEarly {
		tr.fixture(nameNode, phaseStart, "")
	}
	tr.fixture(nameDaemon, phaseReady, "")
	firstSend := func() {
		state, queued := sentState(), true
		if v.unqueued {
			state, queued = delivered(), false
		}
		tr.send(1, MessageID, state, queued)
	}
	if !v.sentLate {
		firstSend()
	}
	owner := survivor
	deliver := func() {
		if v.relaunch || v.fromZero {
			owner = relaunched
			tr.process(owner)
			if v.fromZero {
				tr.prompt(owner, First)
			}
		}
		text := Second
		if v.repeatFirst {
			text = First + "\n" + Second
		}
		switch {
		case v.noSecond:
			// The message never reaches the director.
		case v.twice:
			tr.prompt(owner, text)
			tr.prompt(owner, text)
		default:
			tr.prompt(owner, text)
		}
	}
	if v.secondEarly {
		deliver()
	}
	if !v.nodeEarly {
		tr.fixture(nameNode, phaseStart, "")
	}
	if v.sentLate {
		firstSend()
	}
	if !v.secondEarly {
		deliver()
	}
	replayID := v.replayID
	if replayID == "" {
		replayID = MessageID
	}
	if v.replayEarly {
		tr.send(2, replayID, delivered(), false)
	}
	states := v.receipts
	if states == nil {
		states = []string{delivered()}
	}
	for _, state := range states {
		tr.end(journeys.Protocol, nameReceipt, receipt{ID: MessageID, State: state})
	}
	if !v.replayEarly && !v.noReplay {
		tr.send(2, replayID, delivered(), false)
	}
	if v.crash {
		tr.fixture(nameDaemon, phaseExit, "failed")
	}
	tr.short("headline")
	if !v.noSnapshot {
		tr.end(journeys.Protocol, nameSnapshot, conversation(v))
	}
	tr.short("closure")
	// The world's close stops what is left, latest first.
	tr.fixture("serve", phaseExit, "stopped")
	tr.fixture(nameNode, phaseExit, "stopped")
	if !v.crash {
		tr.fixture(nameDaemon, phaseExit, "stopped")
	}
	return tr.events
}

// conversation is the snapshot the actor reads last, as v changes it. The reply to First carries its padding.
func conversation(v variant) snapshot {
	reply := v.replyTwo
	if reply == "" {
		reply = ReplyTwo
	}
	items := []item{
		{Kind: "prompt", Text: First},
		{Kind: "reply", Text: ReplyOne + " padding"},
		{Kind: "prompt", Text: Second, PromptID: MessageID},
	}
	if v.extraEffect {
		items = append(items, item{Kind: "prompt", Text: Second, PromptID: MessageID})
	}
	return snapshot{Items: append(items, item{Kind: "reply", Text: reply})}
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

// TestChecksJudgeTheRestart varies one observation of the restart at a time. Each variation fails exactly the checks
// that cover it, and the verdict answers every required check, in order. The agreed restart fails none: the actor
// starts the session, sees the spool rotate before the stop, stops the node then the daemon, sends the message queued
// while only the daemon is back, takes its delivered receipt once the node returns, then replays it; the surviving
// director process reads First and then Second once each, and the conversation holds each prompt once with its reply.
func TestChecksJudgeTheRestart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		v    variant
		fail []string
	}{
		{name: "agreed restart"},
		{name: "missing start", v: variant{noStart: true}, fail: []string{CheckStarted}},
		{
			name: "spool not rotated", v: variant{segments: []string{firstSegment, rotatedSegment()}},
			fail: []string{CheckRotated},
		},
		{name: "empty spool", v: variant{segments: []string{}}, fail: []string{CheckRotated}},
		{name: "spool listed after the stop", v: variant{spoolLate: true}, fail: []string{CheckRotated}},
		{name: "daemon stopped before the node", v: variant{daemonFirst: true}, fail: []string{CheckRestarted}},
		{
			name: "node back before the daemon is ready", v: variant{nodeEarly: true},
			fail: []string{CheckRestarted, CheckQueued},
		},
		{name: "daemon fails during the run", v: variant{crash: true}, fail: []string{CheckRestarted}},
		{name: "sent after adoption", v: variant{sentLate: true}, fail: []string{CheckQueued}},
		{name: "send answered delivered", v: variant{unqueued: true}, fail: []string{CheckQueued}},
		{
			name: "missing receipt", v: variant{receipts: []string{}},
			fail: []string{CheckSettled, CheckReplayed},
		},
		{
			name: "failed receipt", v: variant{receipts: []string{failState()}},
			fail: []string{CheckSettled, CheckReplayed},
		},
		{
			name: "failure after delivery", v: variant{receipts: []string{delivered(), failState()}},
			fail: []string{CheckSettled},
		},
		{name: "missing replay", v: variant{noReplay: true}, fail: []string{CheckReplayed}},
		{
			name: "replay of another message", v: variant{replayID: "journey-restart-other"},
			fail: []string{CheckReplayed},
		},
		{
			name: "replay before settling", v: variant{replayEarly: true},
			fail: []string{CheckSettled, CheckReplayed},
		},
		{name: "relaunched process", v: variant{relaunch: true}, fail: []string{CheckSurvived}},
		{
			name: "relaunch replays from zero", v: variant{fromZero: true},
			fail: []string{CheckSurvived, CheckOnce},
		},
		{name: "message delivered() twice", v: variant{twice: true}, fail: []string{CheckOnce}},
		{name: "message never delivered()", v: variant{noSecond: true}, fail: []string{CheckOnce}},
		{name: "delivered() before the node returned", v: variant{secondEarly: true}, fail: []string{CheckOnce}},
		{name: "second turn repeats the first", v: variant{repeatFirst: true}, fail: []string{CheckOnce}},
		{name: "misdelivered reply", v: variant{replyTwo: "Uranus."}, fail: []string{CheckReply}},
		{name: "duplicated effect", v: variant{extraEffect: true}, fail: []string{CheckReply}},
		{name: "missing snapshot", v: variant{noSnapshot: true}, fail: []string{CheckReply}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Checks(restart(t, tc.v))
			names := make([]string, 0, len(got))
			for _, c := range got {
				names = append(names, c.Name)
			}
			if want := Required(); !slices.Equal(names, want) {
				t.Fatalf("checks = %v, want exactly %v", names, want)
			}
			if failed := failing(got); !slices.Equal(failed, tc.fail) {
				t.Errorf("failing checks = %v, want %v", failed, tc.fail)
			}
		})
	}
}

// TestVerdictAcceptsTheAgreedRestart passes the shared verdict on the agreed restart and fails it on a run that
// observed nothing.
func TestVerdictAcceptsTheAgreedRestart(t *testing.T) {
	t.Parallel()
	if err := journeys.Verify(Required(), Checks(restart(t, variant{}))); err != nil {
		t.Errorf("agreed restart: %v", err)
	}
	if err := journeys.Verify(Required(), Checks(nil)); err == nil {
		t.Error("the verdict passed a run that observed nothing")
	}
}

// TestChecksReadOnlyTheirSources keeps the verdict to the actor, the fixture's daemon and node and the peer's director.
// The same events from another source, and a director-looking process of a short role, change nothing.
func TestChecksReadOnlyTheirSources(t *testing.T) {
	t.Parallel()
	base := restart(t, variant{})
	mixed := make([]journeys.Event, 0, 2*len(base)+len(shortRoles()))
	for i, e := range base {
		copied := e
		copied.Source = "device"
		copied.ID = fmt.Sprintf("device-%d", i+1)
		mixed = append(mixed, e, copied)
	}
	for _, role := range shortRoles() {
		mixed = append(mixed, journeys.Event{
			Source: peerSource, Kind: journeys.Process, Name: nameModel, Phase: "start", Role: role,
			Attempt: relaunched,
		}, journeys.Event{
			Source: peerSource, Kind: journeys.Prompt, Name: nameTurn, Phase: "start", Role: role,
			Attempt: relaunched, Data: input(t, Second),
		})
	}
	if failed := failing(Checks(mixed)); len(failed) != 0 {
		t.Errorf("failing checks = %v, want none: an event outside the verdict's sources was judged", failed)
	}
}

// TestSessionIDNamesAHolder keeps SessionID the 32 lower-case hex digits a headless session id is, which also names
// its holder directory.
func TestSessionIDNamesAHolder(t *testing.T) {
	t.Parallel()
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(SessionID) {
		t.Fatalf("SessionID %q is not 32 lower-case hex digits", SessionID)
	}
	if _, err := holder.SessionDir(t.TempDir(), SessionID); err != nil {
		t.Fatalf("holder.SessionDir(%q): %v", SessionID, err)
	}
}

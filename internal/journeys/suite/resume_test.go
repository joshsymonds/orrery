package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

// The R6 disconnected resume. The owner starts one Codex Director session on the worker through Control.Start, and
// its first turn runs there in a fresh thread. The owner's second prompt reaches the same process, whose thread takes it
// and which then holds it with nothing answered (peer.Reply.Hold), so the controller never reads its receipt and the
// prompt stays owed. While that process holds it, the fixture attaches resumeFiller more user messages to the thread
// (peer.RecordCodexHistory), so the second prompt's record lies several pages deep before any resumed launch can read
// it, and then kills the session's holder (partitionKillHolder). The owner's third prompt resumes the session in a new
// process. The controller carries the unanswered second prompt to that launch, and the production driver must read the
// thread's history through every page, find the second prompt already taken and send only the third, under the policy
// the first process ran with. The controller's own recovery turn (recoveryPrompt) may run in that process too, off the
// owner's path.
//
// Vocabulary. The verdict reads these events and nothing else.
//
//	source    kind      name          phase       meaning
//	owner     Protocol  start         end         Control.Start answered; Host the worker, Outcome ok
//	peer      Process   model         start       a model process launched (instrument); Role director for the session
//	peer      Barrier   resume-turn   end         a director turn reached its backend: Attempt its process, Data the JSON
//	                                              of resumeTurn; the recovery turn has Ordinal recovery
//	peer      Protocol  history-page  end         one thread/items/list page the Codex peer answered: Attempt its process,
//	                                              Data the JSON of resumePage
//	fleet     Recovery  kill-holder   start, end  the holder loss: before the call, and once the holder has exited
//	observer  Command   history       end         the filler attached to the thread; Data the JSON of resumeHistory
//	owner     Protocol  send          end         Inbox.Send answered; Data the prompt's ordinal, Outcome ok
//	owner     Protocol  state         start       the owner's read begins
//	owner     Protocol  prompt        end         one prompt item of a single conversation read from 0; Data its text
//	owner     Protocol  reply         end         one reply item of that read; Data its text
//	owner     Protocol  state         end         the session's state in that read
//
// A history page is recorded as an event at the next director turn that reaches the fixture, and once more after the
// third reply, so its position says which turn it came before. Each carries the process that answered it.
//
// The verdict, by event position in the recorder's order. The first and second director processes are those of the
// first and second director model starts.
//
//	started               exactly one owner start, Outcome ok, Host the worker
//	accepted-before-loss  a kill-holder start, and before it and before every history event a turn 2 in the first
//	                      director process
//	holder-lost           fleet Recovery events exactly kill-holder start then end, Host the worker; exactly one send of
//	                      2 and one of 3, both Outcome ok; send 2 before the kill start; exactly one history event,
//	                      before the kill start; send 3 after the kill end
//	paged                 a second director process; at least resumePages history pages, every one in that process, on
//	                      the history's thread, after its start and before its first turn; the first with no cursor, each
//	                      later one at the cursor the page before named next, and only the last naming none; their items
//	                      add up to the history's items and the resumeTaken items the first process recorded
//	no-duplicate          turn ordinals apart from recovery exactly 1, 2, 3; at most one recovery turn, after turn 2
//	resumed               exactly two director processes, the second started after the kill end; every turn in one of
//	                      them and on the history's thread; the first's turns not resumed, the second's resumed, and at
//	                      least one in the second
//	resumed-policy        every turn of the second process has the model and the effective policy, apart from Resumed, of
//	                      the first turn of the first
//	conversation          apart from the recovery's, prompt texts exactly the first, second and third prompts and reply
//	                      texts exactly turn 1 then turn 3; the recovery prompt and reply once each when the first
//	                      recovery turn precedes the read start, at most once each, the reply only with the prompt, when
//	                      it follows, and absent with no recovery turn
//	settled               exactly one state, Outcome done
const (
	resumeName   = "routing-resume"
	resumeWorker = "worker-a"
	resumeFirst  = "Answer the resume journey's first prompt."
	resumeSecond = "Take the resume journey's second prompt and keep its turn open."
	resumeThird  = "Answer the resume journey's third prompt."
	// resumeFiller is how many user messages the fixture attaches to the thread before the holder is lost.
	resumeFiller = 70
	// resumeRecovery is the ordinal recorded for the controller's recovery turn.
	resumeRecovery = "recovery"
	// resumeTaken is how many items the first process records: turn 1's prompt and answer, and turn 2's prompt.
	resumeTaken = 3
	// resumePages is the fewest history pages that count as several.
	resumePages = 3
	// resumeCodexModel is the model the owner starts the Director with.
	resumeCodexModel = "fixture-codex"
	// resumeMessage prefixes the id the device mints for a sent prompt, and its prompt id.
	resumeMessage = "journey-resume-message-"
)

// Event labels of the vocabulary above. The fleet events use partitionSource.
const (
	resumeTurnEvent    = "resume-turn"
	resumePageEvent    = "history-page"
	resumeHistoryEvent = "history"
	resumeKill         = "kill-holder"
	resumeSendEvent    = "send"
	resumePromptEvent  = "prompt"
	resumeReplyEvent   = "reply"
	resumeStateEvent   = "state"
	// resumeSettled is the state a headless session records once its turn has ended.
	resumeSettled = "done"
)

// resumeTurn is one director turn as its backend received it: the ordinal of its prompt, the thread it ran in, and the
// model and effective policy its launch reported. The recovery prompt in a resumed process has resumeRecovery, and any
// other prompt that is none of the owner's three has no ordinal.
type resumeTurn struct {
	Ordinal, Thread, Model string
	Policy                 peer.Policy
}

// resumePage is one thread/items/list page the Codex peer answered: the thread, the cursor it was asked at (nil for the
// newest page), how many items it served and the cursor it named next (nil for the oldest page).
type resumePage struct {
	Thread       string
	Cursor, Next *string
	Items        int
}

// resumeHistory is the filler the fixture attached: the thread and how many items.
type resumeHistory struct {
	Thread string
	Items  int
}

// resumeReplyText is the reply to the turn of the prompt with ordinal.
func resumeReplyText(ordinal string) string {
	return "resume turn " + ordinal
}

func resumeRequired() []string {
	return []string{
		"started", "accepted-before-loss", "holder-lost", "paged", "no-duplicate", "resumed", "resumed-policy",
		"conversation", "settled",
	}
}

func resumeCase() journeys.Scenario {
	w := &resumeWorld{rt: new(runtime)}
	return journeys.Scenario{
		Name: resumeName, Sad: true, Groups: []string{"routing"}, Required: resumeRequired(),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return w.rt.open(ctx, rec, w.play(rec), fixture.StartFleet)
		},
		Actor:   w.act,
		Verdict: resumeChecks,
		Cleanup: w.rt.close,
	}
}

// resumeWorld is the case's world and what its director turns told the fixture: the Codex home and thread of the first
// turn, where the filler goes, the Codex home of the latest turn, and how many of the thread's history pages are already
// recorded as events.
type resumeWorld struct {
	rt *runtime

	mu                      sync.Mutex
	firstHome, thread, home string
	paged                   int
}

// resumeOrdinal is the ordinal of the owner's prompt that text carries, or "" for any other prompt.
func resumeOrdinal(text string) string {
	for ordinal, prompt := range map[string]string{"1": resumeFirst, "2": resumeSecond, "3": resumeThird} {
		if strings.Contains(text, prompt) {
			return ordinal
		}
	}
	return ""
}

// play answers each director turn of the session from inside its process on the worker. It reads the Codex home the
// process runs with, records the history pages answered since the last turn, then records the turn as its backend
// received it. Turns 1 and 3 are answered with their replies. Turn 2 is held: the thread has taken it, and its process
// answers nothing for it. Any other prompt is recorded with no ordinal and fails its turn.
func (w *resumeWorld) play(rec journeys.Recorder) script {
	return func(_ context.Context, t *turn) (string, error) {
		if t.Caller != partitionSession || t.Policy == nil {
			return "", errors.New("resume: unexpected director launch")
		}
		out, err := t.run("printenv", "CODEX_HOME")
		if err != nil {
			return "", err
		}
		home := strings.TrimSpace(string(out))
		ordinal := resumeOrdinal(t.Prompt)
		// As in holder-loss, the automatic recovery message can follow
		// the already delivered owner send. It never replays that send.
		if t.Policy.Resumed && t.Prompt == recoveryPrompt {
			ordinal = resumeRecovery
			rec.Emit(
				journeys.Event{
					Source:  "peer",
					Kind:    journeys.Recovery,
					Name:    "resume-working",
					Phase:   "end",
					Attempt: t.Attempt,
					Host:    t.Host,
				},
			)
		}
		if err := w.took(home, t.Session, ordinal); err != nil {
			return "", err
		}
		if err := w.flush(rec); err != nil {
			return "", err
		}
		if err := routeEmit(rec, journeys.Event{
			Source: "peer", Kind: journeys.Barrier, Name: resumeTurnEvent, Phase: "end", Attempt: t.Attempt,
			Host: t.Host,
		}, resumeTurn{Ordinal: ordinal, Thread: t.Session, Model: t.Model, Policy: *t.Policy}); err != nil {
			return "", err
		}
		switch ordinal {
		case "":
			return "", errors.New("resume: unexpected director prompt")
		case "2":
			t.Hold = true
			return "", nil
		}
		return resumeReplyText(ordinal), nil
	}
}

// took keeps the Codex home of a turn of the prompt with ordinal in thread: the first turn's also as where the filler
// goes.
func (w *resumeWorld) took(home, thread, ordinal string) error {
	if home == "" {
		return errors.New("resume: the director's process has no CODEX_HOME")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.home = home
	if ordinal == "1" && w.thread == "" {
		w.firstHome, w.thread = home, thread
	}
	return nil
}

// flush records as events, in the order answered, the pages of the first turn's thread that Codex peers answered under
// the latest turn's Codex home since the last flush, each in the process that answered it.
func (w *resumeWorld) flush(rec journeys.Recorder) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.thread == "" {
		return nil
	}
	pages, err := peer.CodexHistoryPages(w.home, w.thread)
	if err != nil {
		return fmt.Errorf("resume: read the history pages: %w", err)
	}
	for _, page := range pages[min(w.paged, len(pages)):] {
		if err := routeEmit(rec, journeys.Event{
			Source: "peer", Kind: journeys.Protocol, Name: resumePageEvent, Phase: "end",
			Attempt: attemptOf(page.Process),
		}, resumePage{Thread: w.thread, Cursor: page.Cursor, Next: page.Next, Items: page.Items}); err != nil {
			return err
		}
	}
	w.paged = max(w.paged, len(pages))
	return nil
}

// act starts the session, waits for the first reply, sends the second prompt and waits until the first process has
// taken it, attaches the filler, loses the holder, sends the third prompt, waits for its reply and a settled session,
// records any history page not yet recorded and reads the conversation once. Every wait is on an event: a conversation
// watch that reaches the wanted reply and state, a recorded turn, or a fixture call that returns once its effect holds.
func (w *resumeWorld) act(ctx context.Context, rec journeys.Recorder) error {
	if err := w.start(ctx, rec); err != nil {
		return err
	}
	if err := w.rt.partitionSettle(ctx, resumeReplyText("1"), true); err != nil {
		return err
	}
	if err := w.send(ctx, rec, "2", resumeSecond, 1); err != nil {
		return err
	}
	if _, err := rec.Await(ctx, resumeTurnIs("2")); err != nil {
		return fmt.Errorf("resume: wait for the second prompt to be taken: %w", err)
	}
	// The held process writes nothing more to the thread, and no resumed process exists until the holder is lost, so
	// any resumed launch, the controller's recovery included, finds the filler already in the history.
	if err := w.attach(rec); err != nil {
		return err
	}
	loss := disruption{worker: resumeWorker, cut: resumeKill}
	if err := loss.around(ctx, w.rt, rec, loss.cut, loss.disrupt); err != nil {
		return err
	}
	if err := w.send(ctx, rec, "3", resumeThird, 2); err != nil {
		return err
	}
	// The lost holder may leave the session failed until a resumed process answers, so only the wanted reply and a
	// settled state end this wait.
	if err := w.rt.partitionSettle(ctx, resumeReplyText("3"), false); err != nil {
		return err
	}
	if err := awaitClosures(ctx, rec, 2); err != nil {
		return err
	}
	if err := w.read(ctx, rec); err != nil {
		return err
	}
	return w.flush(rec)
}

// start starts the Codex Director session on the worker through Control.Start.
func (w *resumeWorld) start(ctx context.Context, rec journeys.Recorder) error {
	begin := rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "start"})
	res, err := w.rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: partitionSession, Dir: w.rt.Repo, Harness: "codex", Model: resumeCodexModel, Prompt: resumeFirst,
		Host: resumeWorker,
	}))
	if err == nil && res.Msg.GetId() != partitionSession {
		err = fmt.Errorf("the answer names session %q", res.Msg.GetId())
	}
	end := journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: "start", Phase: "end", Cause: begin.ID, Host: resumeWorker,
		Outcome: "ok",
	}
	if err != nil {
		end.Outcome = "failed"
		err = fmt.Errorf("resume: start the session on %s: %w", resumeWorker, err)
	}
	rec.Emit(end)
	return err
}

// send sends the owner's prompt with ordinal and text through Inbox.Send as the device's message seq. A refused call or
// a failed receipt fails the send, since no turn can follow it.
func (w *resumeWorld) send(ctx context.Context, rec journeys.Recorder, ordinal, text string, seq int64) error {
	id := resumeMessage + ordinal
	begin := rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: resumeSendEvent, Phase: "start"})
	res, err := w.rt.client.Inbox.Send(ctx, connect.NewRequest(&v1.InboxSendRequest{Message: &v1.ClientMessage{
		Id: id, DeviceSeq: seq,
		Body: &v1.ClientMessage_Say{Say: &v1.SayRequest{Id: partitionSession, Text: text, PromptId: id}},
	}}))
	end := journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: resumeSendEvent, Phase: "end", Cause: begin.ID, Outcome: "ok",
		Data: []byte(ordinal),
	}
	if err == nil {
		receipt := res.Msg.GetReceipt()
		if receipt.GetId() != id || receipt.GetState() == v1.ReceiptState_RECEIPT_STATE_FAILED {
			err = fmt.Errorf("receipt of %q is %s: %s %s",
				receipt.GetId(), receipt.GetState(), receipt.GetCode(), receipt.GetReason())
		}
	}
	if err != nil {
		end.Outcome = "failed"
		err = fmt.Errorf("resume: send prompt %s: %w", ordinal, err)
	}
	rec.Emit(end)
	return err
}

// attach adds resumeFiller user messages to the first turn's thread in its Codex home, as a Codex process would have
// recorded them, so the second prompt lies several history pages deep.
func (w *resumeWorld) attach(rec journeys.Recorder) error {
	w.mu.Lock()
	home, thread := w.firstHome, w.thread
	w.mu.Unlock()
	if thread == "" {
		return errors.New("resume: the first turn named no thread")
	}
	ids := make([]string, resumeFiller)
	for i := range ids {
		ids[i] = fmt.Sprintf("journey-resume-filler-%02d", i)
	}
	if err := peer.RecordCodexHistory(home, thread, ids...); err != nil {
		return fmt.Errorf("resume: attach the history: %w", err)
	}
	return routeEmit(rec, journeys.Event{Source: "observer", Kind: journeys.Command, Name: resumeHistoryEvent,
		Phase: "end"}, resumeHistory{Thread: thread, Items: len(ids)})
}

// A recovery prompt can reach the owner before the peer takes it. Follow
// the same public stream through that turn rather than taking a mid-turn
// snapshot. Keep all prompts so a duplicate owner send still fails. The read's start is recorded first, so the verdict
// can tell a recovery the read must show from one that may land after it.
func (w *resumeWorld) read(ctx context.Context, rec journeys.Recorder) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: resumeStateEvent, Phase: "start"})
	stream, err := w.rt.client.Sessions.WatchConversation(ctx, connect.NewRequest(
		&v1.SessionsWatchConversationRequest{Id: partitionSession, Limit: partitionLimit}))
	if err != nil {
		return fmt.Errorf("resume: read the session: %w", err)
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("resume: close the read: %w", closeErr))
		}
	}()
	var items []*v1.ConversationItem
	var state string
	for stream.Receive() {
		msg := stream.Msg()
		if msg.GetReset_() {
			items = nil
		}
		items = append(items, msg.GetItems()...)
		if msg.GetState() != nil {
			state = msg.GetState().GetSession().GetState()
		}
		if state != "working" && len(msg.GetQueued()) == 0 {
			break
		}
	}
	if stream.Err() != nil || state == "" {
		return fmt.Errorf("resume: the read ended before the session settled: %w", stream.Err())
	}
	for _, it := range items {
		var name string
		switch it.GetKind() {
		case "prompt":
			name = resumePromptEvent
		case "reply":
			name = resumeReplyEvent
		default:
			continue
		}
		rec.Emit(journeys.Event{
			Source: "owner", Kind: journeys.Protocol, Name: name, Phase: "end", Data: []byte(it.GetText()),
		})
	}
	rec.Emit(journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: resumeStateEvent, Phase: "end",
		Outcome: state,
	})
	return nil
}

// resumeSeen is one event of the vocabulary with its decoded Data, at its position in the recorder's order.
type resumeSeen[T any] struct {
	at   int
	e    journeys.Event
	data T
}

// resumeView is the vocabulary's events of one run. broken is set when an event's Data does not decode.
type resumeView struct {
	events    []journeys.Event
	directors []int
	turns     []resumeSeen[resumeTurn]
	pages     []resumeSeen[resumePage]
	history   []resumeSeen[resumeHistory]
	broken    bool
}

// resumeCollect returns every event that matches with its Data decoded, and sets broken when one does not decode.
func resumeCollect[T any](events []journeys.Event, match func(journeys.Event) bool, broken *bool) []resumeSeen[T] {
	var out []resumeSeen[T]
	for i, e := range events {
		if !match(e) {
			continue
		}
		var data T
		if json.Unmarshal(e.Data, &data) != nil {
			*broken = true
		}
		out = append(out, resumeSeen[T]{at: i, e: e, data: data})
	}
	return out
}

func resumeObserve(events []journeys.Event) resumeView {
	v := resumeView{events: events, directors: partitionView{events: events}.directors()}
	v.turns = resumeCollect[resumeTurn](
		events, partitionIs("peer", journeys.Barrier, resumeTurnEvent, "end"), &v.broken)
	v.pages = resumeCollect[resumePage](
		events, partitionIs("peer", journeys.Protocol, resumePageEvent, "end"), &v.broken)
	v.history = resumeCollect[resumeHistory](
		events, partitionIs("observer", journeys.Command, resumeHistoryEvent, "end"), &v.broken)
	return v
}

// resumeChecks judges the case from the vocabulary above. An event whose Data does not decode fails every check.
func resumeChecks(events []journeys.Event) []journeys.Check {
	v := resumeObserve(events)
	checks := []journeys.Check{
		{Name: "started", Pass: v.started()},
		{Name: "accepted-before-loss", Pass: v.acceptedBeforeLoss()},
		{Name: "holder-lost", Pass: v.holderLost()},
		{Name: "paged", Pass: v.paged()},
		{Name: "no-duplicate", Pass: v.noDuplicate()},
		{Name: "resumed", Pass: v.resumed()},
		{Name: "resumed-policy", Pass: v.resumedPolicy()},
		{Name: "conversation", Pass: v.conversation()},
		{Name: "settled", Pass: v.settled()},
	}
	if v.broken {
		for i := range checks {
			checks[i].Pass = false
		}
	}
	return checks
}

// process returns the attempt and position of the director process n, counted from 0, and whether it ran.
func (v resumeView) process(n int) (string, int, bool) {
	if n >= len(v.directors) {
		return "", -1, false
	}
	at := v.directors[n]
	return v.events[at].Attempt, at, true
}

// kill returns the position of the holder loss's event of phase, or -1.
func (v resumeView) kill(phase string) int {
	return slices.IndexFunc(v.events, partitionIs(partitionSource, journeys.Recovery, resumeKill, phase))
}

// owner returns the positions of the owner's protocol ends called name.
func (v resumeView) owner(name string) []int {
	return resumePositions(v.events, partitionIs("owner", journeys.Protocol, name, "end"))
}

func (v resumeView) started() bool {
	starts := v.owner("start")
	return len(starts) == 1 && v.events[starts[0]].Host == resumeWorker && v.events[starts[0]].Outcome == "ok"
}

func (v resumeView) acceptedBeforeLoss() bool {
	first, _, ok := v.process(0)
	killStart := v.kill("start")
	return ok && killStart >= 0 && slices.ContainsFunc(v.turns, func(x resumeSeen[resumeTurn]) bool {
		return x.data.Ordinal == "2" && x.e.Attempt == first && x.at < killStart &&
			!slices.ContainsFunc(v.history, func(h resumeSeen[resumeHistory]) bool { return h.at < x.at })
	})
}

func (v resumeView) holderLost() bool {
	var fleet []string
	for _, e := range v.events {
		if e.Source != partitionSource || e.Kind != journeys.Recovery {
			continue
		}
		if e.Host != resumeWorker {
			return false
		}
		fleet = append(fleet, e.Name+" "+e.Phase)
	}
	if !slices.Equal(fleet, []string{resumeKill + " start", resumeKill + " end"}) {
		return false
	}
	sends := v.owner(resumeSendEvent)
	if len(sends) != 2 {
		return false
	}
	second, third := -1, -1
	for _, i := range sends {
		e := v.events[i]
		if e.Outcome != "ok" {
			return false
		}
		switch string(e.Data) {
		case "2":
			second = i
		case "3":
			third = i
		}
	}
	killStart, killEnd := v.kill("start"), v.kill("end")
	return second >= 0 && third >= 0 && second < killStart && len(v.history) == 1 &&
		v.history[0].at < killStart && third > killEnd
}

func (v resumeView) paged() bool {
	second, start, ok := v.process(1)
	if !ok || len(v.history) != 1 || len(v.pages) < resumePages {
		return false
	}
	first := slices.IndexFunc(v.turns, func(x resumeSeen[resumeTurn]) bool { return x.e.Attempt == second })
	if first < 0 {
		return false
	}
	firstTurn, history := v.turns[first].at, v.history[0].data
	var cursor *string
	items := 0
	for i, p := range v.pages {
		last := i == len(v.pages)-1
		if p.e.Attempt != second || p.data.Thread != history.Thread || p.at < start || p.at > firstTurn ||
			!resumeSameCursor(p.data.Cursor, cursor) || (p.data.Next == nil) != last {
			return false
		}
		cursor, items = p.data.Next, items+p.data.Items
	}
	return items == history.Items+resumeTaken
}

// resumeSameCursor reports whether two history cursors are both absent or both name the same position.
func resumeSameCursor(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func (v resumeView) noDuplicate() bool {
	ordinals := make([]string, 0, len(v.turns))
	held, recoveries := false, 0
	for _, x := range v.turns {
		if x.data.Ordinal != resumeRecovery {
			held = held || x.data.Ordinal == "2"
			ordinals = append(ordinals, x.data.Ordinal)
			continue
		}
		if !held {
			return false
		}
		recoveries++
	}
	return slices.Equal(ordinals, []string{"1", "2", "3"}) && recoveries <= 1
}

func (v resumeView) resumed() bool {
	if len(v.directors) != 2 || len(v.history) != 1 {
		return false
	}
	first, _, _ := v.process(0)
	second, start, _ := v.process(1)
	killEnd := v.kill("end")
	if first == second || killEnd < 0 || start < killEnd {
		return false
	}
	inSecond := 0
	for _, x := range v.turns {
		if x.data.Thread != v.history[0].data.Thread {
			return false
		}
		switch x.e.Attempt {
		case first:
			if x.data.Policy.Resumed {
				return false
			}
		case second:
			if !x.data.Policy.Resumed {
				return false
			}
			inSecond++
		default:
			return false
		}
	}
	return inSecond > 0
}

func (v resumeView) resumedPolicy() bool {
	first, _, ok := v.process(0)
	second, _, resumed := v.process(1)
	if !ok || !resumed {
		return false
	}
	at := slices.IndexFunc(v.turns, func(x resumeSeen[resumeTurn]) bool { return x.e.Attempt == first })
	if at < 0 {
		return false
	}
	want := v.turns[at].data
	count := 0
	for _, x := range v.turns {
		if x.e.Attempt != second {
			continue
		}
		count++
		if x.data.Model != want.Model || !resumeSamePolicy(x.data.Policy, want.Policy) {
			return false
		}
	}
	return count > 0
}

// resumeSamePolicy reports whether two effective policies are the same apart from Resumed.
func resumeSamePolicy(a, b peer.Policy) bool {
	a.Resumed, b.Resumed = false, false
	return reflect.DeepEqual(a, b)
}

// texts returns the Data of the owner's protocol ends called name, in order.
func (v resumeView) texts(name string) []string {
	indexes := v.owner(name)
	out := make([]string, 0, len(indexes))
	for _, i := range indexes {
		out = append(out, string(v.events[i].Data))
	}
	return out
}

// conversation judges the recovery by recorder position only. Where in the conversation its items fall among the
// owner's is the order of independent operations, which the case does not promise.
func (v resumeView) conversation() bool {
	prompts, asked := resumeWithout(v.texts(resumePromptEvent), recoveryPrompt)
	replies, answered := resumeWithout(v.texts(resumeReplyEvent), resumeReplyText(resumeRecovery))
	want := []string{resumeReplyText("1"), resumeReplyText("3")}
	if !slices.Equal(prompts, []string{resumeFirst, resumeSecond, resumeThird}) || !slices.Equal(replies, want) ||
		asked > 1 || answered > asked {
		return false
	}
	recovery := slices.IndexFunc(v.turns, func(x resumeSeen[resumeTurn]) bool {
		return x.data.Ordinal == resumeRecovery
	})
	if recovery < 0 {
		return asked == 0
	}
	reading := slices.IndexFunc(v.events, partitionIs("owner", journeys.Protocol, resumeStateEvent, "start"))
	if reading < 0 {
		return false
	}
	return v.turns[recovery].at > reading || answered == 1
}

// resumeWithout returns texts without text, and how many times text was among them.
func resumeWithout(texts []string, text string) ([]string, int) {
	kept := slices.DeleteFunc(slices.Clone(texts), func(s string) bool { return s == text })
	return kept, len(texts) - len(kept)
}

func (v resumeView) settled() bool {
	states := v.owner(resumeStateEvent)
	return len(states) == 1 && v.events[states[0]].Outcome == resumeSettled
}

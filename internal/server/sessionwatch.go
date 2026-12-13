package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/conversation"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// originRunes is the most runes a session's origin keeps.
const originRunes = 300

// WatchConversation answers Sessions.WatchConversation with the stream of one headless session or one labeled step.
// The limit is checked as Panes.WatchConversation checks it. The stream sends its first delta at once, then a delta for
// each read that finds new main-thread items, a changed state, a changed unfinished set or a changed queued set. A read
// happens when the change feed names the session, and when the background window of an ended task opens or closes (see
// runWatch). The stream sends a keepalive once keepalive has passed without a message. A step session is admitted
// once, by StepStatus, before its first delta. The stream ends with the error the session read gives, when serve shuts
// down, or when a send stays blocked past the send deadline. Its send and end-of-stream writes are bounded as
// Events.Watch's are (see endWithin).
func (s sessionsServer) WatchConversation(
	ctx context.Context,
	req *connect.Request[orreryv1.SessionsWatchConversationRequest],
	stream *connect.ServerStream[orreryv1.SessionsWatchConversationResponse],
) error {
	if req.Msg.GetLimit() > conversationLimitMax {
		return listError(connect.CodeInvalidArgument, badQueryMessage)
	}
	limit := int(req.Msg.GetLimit())
	if limit == 0 {
		limit = conversationLimitDefault
	}
	watch := &sessionWatch{
		reader: s.reader,
		home:   s.home,
		steps:  s.steps,
		now:    s.now,
		id:     req.Msg.GetId(),
		limit:  limit,
		after:  req.Msg.GetAfter(),
	}
	return endWithin(ctx, s.runWatch(ctx, watch, stream), s.sendTimeout, s.shutdown)
}

// runWatch sends the deltas of watch on stream until the client leaves, the session's read fails, serve shuts down,
// or a send stays blocked past the send deadline. It follows the session of watch in the change feed before its first
// step, and steps watch once at the start. Then it steps watch again each time the feed wakes the stream, and each time
// the background timer fires (see armBackground). A keepalive is sent, without a step, once keepalive has passed since
// the last message.
func (s sessionsServer) runWatch(
	ctx context.Context,
	watch *sessionWatch,
	stream *connect.ServerStream[orreryv1.SessionsWatchConversationResponse],
) error {
	wake, follow, cancel := s.changes.subscribeFiltered(ctx)
	defer cancel()
	follow(watch.id)
	run := &sessionRun{server: s, watch: watch, stream: stream}
	defer run.stopTimers()
	if err := run.step(ctx); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("watch conversation: %w", ctx.Err())
		case <-s.shutdown:
			return shutdownError()
		case <-wake:
			if err := run.step(ctx); err != nil {
				return err
			}
		case <-run.background:
			run.backgroundArmed = false
			if err := run.step(ctx); err != nil {
				return err
			}
		case <-run.keepalive:
			if err := run.keepaliveSend(ctx); err != nil {
				return err
			}
		}
	}
}

// sessionRun is the state of one runWatch: the stream it sends on, the keepalive timer armed after its last message,
// and the background timer armed for the moment a background task's row next changes. keepalive and background are the
// channels those timers fire on, and stopKeepalive and stopBackground stop them, all nil until a timer is armed.
// backgroundArmed is whether the background timer is armed and not yet fired, and backgroundAt is the unix second it is
// armed for.
type sessionRun struct {
	server         sessionsServer
	watch          *sessionWatch
	stream         *connect.ServerStream[orreryv1.SessionsWatchConversationResponse]
	keepalive      <-chan time.Time
	stopKeepalive  func() bool
	background     <-chan time.Time
	stopBackground func() bool
	// backgroundArmed and backgroundAt are described above.
	backgroundArmed bool
	backgroundAt    int64
}

// step steps the watch once and sends the delta the step gives, if any. A step that gives no delta sends nothing. Then
// it arms the background timer for the moment a background task's row next changes (see armBackground).
func (r *sessionRun) step(ctx context.Context) error {
	if stopping(r.server.shutdown) {
		return shutdownError()
	}
	if r.server.stepped != nil {
		r.server.stepped(r.watch.id)
	}
	msg, changed, err := r.watch.step(ctx)
	if err != nil {
		return err
	}
	if changed {
		if sendErr := r.send(ctx, msg); sendErr != nil {
			return sendErr
		}
	}
	r.armBackground(r.watch.now().Unix())
	return nil
}

// keepaliveSend sends the keepalive for the stream's position. It carries the transcript, seq, unfinished and queued
// sets the stream last reached, and it reads nothing.
func (r *sessionRun) keepaliveSend(ctx context.Context) error {
	if stopping(r.server.shutdown) {
		return shutdownError()
	}
	return r.send(ctx, &orreryv1.SessionsWatchConversationResponse{
		Transcript: r.watch.id,
		Seq:        r.watch.seq,
		Unfinished: r.watch.sentUnfinished,
		Queued:     r.watch.sentQueued,
	})
}

// send sends msg on the stream, and arms the keepalive timer for the next keepalive in place of the one armed after the
// last message.
func (r *sessionRun) send(ctx context.Context, msg *orreryv1.SessionsWatchConversationResponse) error {
	if err := sendWithin(ctx, r.server.sendTimeout, r.server.shutdown, r.stream, msg); err != nil {
		return fmt.Errorf("send session delta: %w", err)
	}
	stopArmed(r.stopKeepalive)
	r.keepalive, r.stopKeepalive = r.server.newTimer(r.server.keepalive)
	return nil
}

// armBackground arms the background timer for the earliest moment after now at which a background task's row changes
// (see sessionWatch.backgroundMoment). It keeps the timer already armed for that moment, stops the timer armed for
// another, and arms none when no moment remains.
func (r *sessionRun) armBackground(now int64) {
	moment, ok := r.watch.backgroundMoment(now)
	if ok && r.backgroundArmed && moment == r.backgroundAt {
		return
	}
	stopArmed(r.stopBackground)
	r.background, r.stopBackground, r.backgroundArmed = nil, nil, false
	if !ok {
		return
	}
	r.background, r.stopBackground = r.server.newTimer(time.Duration(moment-now) * time.Second)
	r.backgroundAt, r.backgroundArmed = moment, true
}

// stopTimers stops the keepalive and background timers armed when runWatch returns.
func (r *sessionRun) stopTimers() {
	stopArmed(r.stopKeepalive)
	stopArmed(r.stopBackground)
}

// stopArmed stops the timer whose stop is stop, when one is armed.
func stopArmed(stop func() bool) {
	if stop != nil {
		stop()
	}
}

// sessionWatch is one WatchConversation call: the session it watches and the position its stream has reached.
type sessionWatch struct {
	reader *store.Reader
	// home is the home directory the session's Claude transcript is found under (see transcriptPath).
	home string
	// steps is asked about a step session. stepAdmitted is set once StepStatus has found the step labeled.
	steps        StepClient
	stepAdmitted bool
	id           string
	limit        int
	// after is the seq the client holds. The first read answers with the items above it, or with a reset when it is 0.
	after int64
	// seq is the seq of the newest session event the stream has read.
	seq int64
	// origin is the text of the session's first prompt, cut to originRunes, and haveOrigin reports whether the
	// session has had one.
	origin     string
	haveOrigin bool
	// transcript is the Claude transcript the context figure is read from, empty while the session has none, and
	// transcriptSeq is the offset just past the last complete line the stream has read from it. figure is the context
	// figure of that transcript.
	transcript    string
	transcriptSeq int64
	figure        conversation.Context
	// request is the newest unrefused request the session has raised.
	request *orreryv1.OpenRequest
	// interruptSeq is the seq of the newest engine_interrupt the stream has read, and interruptTurning is whether that
	// record says a turn ran. turnEndSeq is the seq of the newest engine_turn_ended, and ownerPromptSeq the seq of the
	// newest engine_prompt whose sender is the owner or the engine, as a resume's prompt is, which clears an interrupt
	// as the owner's Say does (see store.Store.QuietSessions). leaveSeq is the seq of the newest engine_changed whose
	// fields set state to a value other than working. A seq of 0 means the stream has read no such event.
	interruptSeq     int64
	interruptTurning bool
	turnEndSeq       int64
	ownerPromptSeq   int64
	leaveSeq         int64
	// interruptAt is the unix seconds of the newest engine_interrupt the stream has read, the time interruptSeq names.
	interruptAt int64
	// turnState is the state the newest engine_added or engine_changed set, empty before either. turnStart is the unix
	// seconds the running turn started, kept through waiting and 0 while the session has no turn (see trackState).
	// turnEndAt is the unix seconds of the newest engine_turn_ended, and turnEnded is whether no state change has
	// followed it.
	turnState string
	turnStart int64
	turnEndAt int64
	turnEnded bool
	// now is the clock the background window is read against. tasks holds each background task the stream has folded, by
	// task id, and taskOrder holds the same tasks in the order the stream first saw them (see foldTask).
	now       func() time.Time
	tasks     map[string]*backgroundTask
	taskOrder []*backgroundTask
	// sent is the state the stream last sent, or nil before its first delta. sentUnfinished and sentQueued are the
	// unfinished and queued sets it last sent.
	sent           *orreryv1.ConversationState
	sentUnfinished []*orreryv1.EngineText
	sentQueued     []*orreryv1.QueuedMessage
	// prompts is the prompts of the session with a lifecycle state, in send order, as the step's read found them, and
	// withheld holds the ids of the owner prompts whose newest state is canceled or discarded (see readPrompts).
	prompts  []store.PromptState
	withheld map[string]bool
	// designSteps is the running design steps of the session's designs, as the step's read found them (see
	// readDesignSteps).
	designSteps []store.DesignStep
	// blocking is the main-conversation call the stream noticed as long and has not seen end, nil when none is open (see
	// trackCall).
	blocking *orreryv1.BlockingCall
}

// step reads the session once. It returns the message for the read, and true when the message is a delta: the first
// message, a read with new items, a changed state, or a changed unfinished or queued set. Otherwise the caller sends
// nothing for the read. A reset carries the seq of its oldest item.
func (w *sessionWatch) step(ctx context.Context) (*orreryv1.SessionsWatchConversationResponse, bool, error) {
	first := w.sent == nil
	items, oldest, history, err := w.read(ctx, first)
	if err != nil {
		return nil, false, err
	}
	w.readFigure(history)
	pending, err := w.pendingEvents(ctx, history)
	if err != nil {
		return nil, false, err
	}
	putOff, err := w.requestPutOff(ctx, history)
	if err != nil {
		return nil, false, err
	}
	state, err := w.state(history, pending, putOff)
	if err != nil {
		return nil, false, err
	}
	unfinished, err := unfinishedTexts(history)
	if err != nil {
		return nil, false, err
	}
	queued, err := w.queued(ctx, history)
	if err != nil {
		return nil, false, err
	}
	stateChanged := first || !proto.Equal(state, w.sent)
	unfinishedChanged := !slices.EqualFunc(unfinished, w.sentUnfinished, func(a, b *orreryv1.EngineText) bool {
		return proto.Equal(a, b)
	})
	queuedChanged := !slices.EqualFunc(queued, w.sentQueued, func(a, b *orreryv1.QueuedMessage) bool {
		return proto.Equal(a, b)
	})
	changed := stateChanged || unfinishedChanged || queuedChanged || len(items) > 0
	msg := &orreryv1.SessionsWatchConversationResponse{
		Transcript: w.id,
		Seq:        w.seq,
		Reset_:     first && w.after == 0,
		Items:      items,
		Unfinished: unfinished,
		Queued:     queued,
	}
	msg.Oldest = oldest
	if stateChanged {
		msg.State = state
	}
	if changed {
		w.sent = state
		w.sentUnfinished = unfinished
		w.sentQueued = queued
	}
	return msg, changed, nil
}

// readPrompts reads the prompts of the session with a lifecycle state, as store.Reader.PromptStates reads them. It sets
// prompts to them and withheld to the ids of the owner prompts whose newest state is canceled or discarded. A prompt
// with no id is not withheld, since no item can be matched to it by id. A failed read is answered as a failed session
// read is.
func (w *sessionWatch) readPrompts(ctx context.Context) error {
	prompts, err := w.reader.PromptStates(ctx, w.id)
	if err != nil {
		return sessionReadError(err)
	}
	w.prompts = prompts
	w.withheld = make(map[string]bool)
	for _, prompt := range prompts {
		if prompt.Sender != store.PromptSenderOwner || prompt.PromptID == "" {
			continue
		}
		if prompt.State == store.PromptCancelled || prompt.State == store.PromptDiscarded {
			w.withheld[prompt.PromptID] = true
		}
	}
	return nil
}

// readDesignSteps reads the running design steps whose design the session works, as store.Reader.RunningDesignSteps
// reads them, and sets designSteps to them. A failed read is answered as a failed session read is.
func (w *sessionWatch) readDesignSteps(ctx context.Context) error {
	steps, err := w.reader.RunningDesignSteps(ctx, w.id)
	if err != nil {
		return sessionReadError(err)
	}
	w.designSteps = steps
	return nil
}

// withholds reports whether the stream leaves item out: the prompt item of an owner prompt whose newest state is
// canceled or discarded, matched by prompt id (see readPrompts).
func (w *sessionWatch) withholds(item *orreryv1.ConversationItem) bool {
	return item.GetKind() == "prompt" && item.GetSender() == store.PromptSenderOwner && w.withheld[item.GetPromptId()]
}

// queued returns the owner messages the session has not started, as the stream serves them (see queuedMessages), each
// waiting on a turn while the session is working and on its start otherwise. It reads the prompt states again, after
// the step's read of the events (see readPrompts), since a Say stores its queued state in the write that stores its
// prompt: a prompt whose event the step read is then served with that state in the same delta. A step session serves
// none. A failed read is answered as a failed session read is.
func (w *sessionWatch) queued(ctx context.Context, history store.EngineHistory) ([]*orreryv1.QueuedMessage, error) {
	if history.Kind == store.KindStep {
		return nil, nil
	}
	if err := w.readPrompts(ctx); err != nil {
		return nil, err
	}
	waits := queuedWaitsStart
	if history.State == string(protocol.StateWorking) {
		waits = queuedWaitsTurn
	}
	return queuedMessages(w.prompts, waits), nil
}

// The waits labels of a QueuedMessage: turn while the session is working, when Claude takes the message at the turn's
// next tool result, and start in every other state.
const (
	queuedWaitsTurn  = "turn"
	queuedWaitsStart = "start"
)

// queuedMessages returns the QueuedMessage of each owner prompt the stream serves, in the order of prompts, each with
// waits. A prompt whose newest state is queued is always served. A prompt whose newest state is canceled or discarded is
// served only while no owner prompt after it has a newest state of started or completed. A prompt whose newest state is
// started or completed is never served, and a caller prompt is never served.
func queuedMessages(prompts []store.PromptState, waits string) []*orreryv1.QueuedMessage {
	var served []*orreryv1.QueuedMessage
	// started is whether an owner prompt after the one being read has a newest state of started or completed. The
	// prompts are read newest first, so it is set before the older prompts are judged.
	started := false
	for _, prompt := range slices.Backward(prompts) {
		if prompt.Sender != store.PromptSenderOwner {
			continue
		}
		keep := false
		switch prompt.State {
		case store.PromptStarted, store.PromptCompleted:
			started = true
		case store.PromptQueued:
			keep = true
		case store.PromptCancelled, store.PromptDiscarded:
			keep = !started
		}
		if keep {
			served = append(served, &orreryv1.QueuedMessage{
				PromptId: prompt.PromptID, Text: prompt.Text, State: prompt.State, Waits: waits,
			})
		}
	}
	slices.Reverse(served)
	return served
}

// The waits labels of a PendingEvent: speak while the owner's interrupt keeps the session quiet or the session is
// stopped, request while the session waits on an open request, and free otherwise.
const (
	waitsSpeak   = "speak"
	waitsRequest = "request"
	waitsFree    = "free"
)

// pendingEvents returns the caller events the session is owed, as store.Reader.PendingCallerEvents reads them. It sets
// the waits label of each event (see waitsLabel), the StepFacts of each step end (see stepFactsProto), and the design
// record of each design event (see designRecordProto). A step session is owed none, since caller events go to the
// sessions that start steps or create epics. A failed read is answered as a failed session read is.
func (w *sessionWatch) pendingEvents(
	ctx context.Context,
	history store.EngineHistory,
) ([]*orreryv1.PendingEvent, error) {
	if history.Kind == store.KindStep {
		return nil, nil
	}
	events, err := w.reader.PendingCallerEvents(ctx, w.id)
	if err != nil {
		return nil, sessionReadError(err)
	}
	waits := w.waitsLabel(history)
	pending := make([]*orreryv1.PendingEvent, 0, len(events))
	for _, event := range events {
		card := &orreryv1.PendingEvent{
			Id:     event.ID,
			Kind:   event.Kind,
			Step:   event.Step,
			Agent:  event.Agent,
			End:    event.End,
			Status: event.Status,
			Brief:  event.Brief,
			Epic:   event.Epic,
			Title:  event.Title,
			Waits:  waits,
		}
		if event.Kind == store.CallerKindStepEnd {
			card.StepFacts = stepFactsProto(event.Facts)
		}
		if event.Kind == store.CallerKindDesign {
			card.Design = designRecordProto(event.Design)
		}
		pending = append(pending, card)
	}
	return pending, nil
}

// designRecordProto returns the stage record of a design's log line as the proto carries it: its design, what was done,
// the ids it touched, its words, its maker's kind and its session.
func designRecordProto(line store.DesignLogLine) *orreryv1.EngineDesign {
	return &orreryv1.EngineDesign{
		Design: line.Design, What: line.What, Ids: line.IDs, Words: line.Words,
		Maker: &orreryv1.RecordMaker{Kind: line.Maker}, Session: line.Session,
	}
}

// waitsLabel returns the waits label of the session's caller events, the first of these that holds: speak when its
// newest engine_interrupt is newer than its newest owner prompt, even while a request is open; speak when its row is
// stopped; request when the state serves the session's open request (see servesRequest); and free otherwise.
func (w *sessionWatch) waitsLabel(history store.EngineHistory) string {
	switch {
	case w.interruptSeq > w.ownerPromptSeq, history.State == stateStopped:
		return waitsSpeak
	case w.servesRequest(history):
		return waitsRequest
	}
	return waitsFree
}

// servesRequest reports whether the state serves the session's open request: the row waits on one, and the stream has
// an unrefused request to serve (see state, which sends it, and waitsLabel).
func (w *sessionWatch) servesRequest(history store.EngineHistory) bool {
	return history.State == string(protocol.StateWaiting) && w.request != nil
}

// interrupting reports whether the owner's Interrupt of the session is recorded and its turn still runs: the state is
// working, the newest engine_interrupt has turning set, and neither an engine_turn_ended nor an engine_changed that
// leaves working follows it. A session that left working after the interrupt does not read interrupting when it
// returns to working.
func (w *sessionWatch) interrupting(state string) bool {
	return state == string(protocol.StateWorking) && w.interruptTurning &&
		w.turnEndSeq < w.interruptSeq && w.leaveSeq < w.interruptSeq
}

// backgroundWindow is how many seconds an ended background task stays in the state after its end, either side of the
// clock.
const backgroundWindow = 60

// backgroundTask is one background task as the stream has folded its engine_task events (see foldTask). ended is 0
// while the task runs.
type backgroundTask struct {
	id           string
	toolUseID    string
	description  string
	taskType     string
	subagentType string
	status       string
	lastTool     string
	summary      string
	started      int64
	ended        int64
}

// foldTask folds one engine_task event into the background task its task id names, creating the task at its first
// event. The task's started time is that event's time, and its ended time is the time of the first event whose status
// is not running. Its status, tool use id, type and subagent type come from each event, and its description, last tool
// and summary keep the newest non-empty value of each.
func (w *sessionWatch) foldTask(event store.EngineEvent) error {
	body, err := sessionTask(event)
	if err != nil {
		return err
	}
	if w.tasks == nil {
		w.tasks = make(map[string]*backgroundTask)
	}
	task, ok := w.tasks[body.TaskId]
	if !ok {
		task = &backgroundTask{id: body.TaskId, started: event.At}
		w.tasks[body.TaskId] = task
		w.taskOrder = append(w.taskOrder, task)
	}
	if task.ended == 0 && body.Status != taskRunning {
		task.ended = event.At
	}
	task.toolUseID = body.ToolUseId
	task.taskType = body.Type
	task.subagentType = body.SubagentType
	task.status = body.Status
	if body.Description != "" {
		task.description = body.Description
	}
	if body.LastTool != "" {
		task.lastTool = body.LastTool
	}
	if body.Summary != "" {
		task.summary = body.Summary
	}
	return nil
}

// shows reports whether the state carries the task at now: a running task always, and an ended task while its end is
// within backgroundWindow seconds of now.
func (t *backgroundTask) shows(now int64) bool {
	if t.ended == 0 {
		return true
	}
	age := now - t.ended
	return age >= -backgroundWindow && age <= backgroundWindow
}

// changeAt returns the unix second at which shows next changes for the task, given now: the second its window opens
// while now is before it, or the second after its window closes while now is within it. It returns false when shows
// does not change again: a running task never changes, and an ended task has changed for good once now is past its
// window.
func (t *backgroundTask) changeAt(now int64) (int64, bool) {
	switch {
	case t.ended == 0:
		return 0, false
	case now < t.ended-backgroundWindow:
		return t.ended - backgroundWindow, true
	case now <= t.ended+backgroundWindow:
		return t.ended + backgroundWindow + 1, true
	default:
		return 0, false
	}
}

// backgroundMoment returns the earliest unix second at which the background row of a folded task changes, given now
// (see backgroundTask.changeAt), and false when no folded task's row changes.
func (w *sessionWatch) backgroundMoment(now int64) (int64, bool) {
	var earliest int64
	found := false
	for _, task := range w.taskOrder {
		if at, ok := task.changeAt(now); ok && (!found || at < earliest) {
			earliest, found = at, true
		}
	}
	return earliest, found
}

// row returns the task as a BackgroundTask. Its activity is the newest non-empty last tool, or else the newest non-empty
// summary.
func (t *backgroundTask) row() *orreryv1.BackgroundTask {
	activity := t.summary
	if t.lastTool != "" {
		activity = t.lastTool
	}
	return &orreryv1.BackgroundTask{
		Id:           t.id,
		ToolUseId:    t.toolUseID,
		Description:  t.description,
		Type:         t.taskType,
		SubagentType: t.subagentType,
		Status:       t.status,
		Activity:     activity,
		Started:      t.started,
		Ended:        t.ended,
	}
}

// backgroundRows returns the background rows the state carries at now, oldest start first: each task that shows at
// now (see shows), and each running design step of the session (see designStepRow). A task and a step that start in
// the same second keep the task first.
func (w *sessionWatch) backgroundRows(now int64) []*orreryv1.BackgroundTask {
	rows := make([]*orreryv1.BackgroundTask, 0, len(w.taskOrder)+len(w.designSteps))
	for _, task := range w.taskOrder {
		if task.shows(now) {
			rows = append(rows, task.row())
		}
	}
	for _, step := range w.designSteps {
		rows = append(rows, designStepRow(step))
	}
	slices.SortStableFunc(rows, func(a, b *orreryv1.BackgroundTask) int {
		return cmp.Compare(a.GetStarted(), b.GetStarted())
	})
	return rows
}

// taskStep is the type of the background row of a design step.
const taskStep = "step"

// designStepRow returns the background row of a running design step: its step id, its design, its start, the words for
// what it is for (see designStepWords), and its activity, the doing line it reports (empty until it runs a tool). The
// step runs, so its row has no end.
func designStepRow(step store.DesignStep) *orreryv1.BackgroundTask {
	return &orreryv1.BackgroundTask{
		Id:          step.Step,
		Description: designStepWords(step),
		Type:        taskStep,
		Status:      taskRunning,
		Started:     step.Created.Unix(),
		Activity:    step.Doing,
		Design:      &orreryv1.EngineDesign{Design: step.Design},
	}
}

// designStepWords returns the words for what a design step is for. A research question and a reproduce command give
// the first line of their subject. A discovery and a closure give their kind's name, then " · ", then the first line
// of their subject.
func designStepWords(step store.DesignStep) string {
	line, _, _ := strings.Cut(step.Subject, "\n")
	switch step.Kind {
	case store.StepDiscovery:
		return "discovery · " + line
	case store.StepClosure:
		return "closure · " + line
	default:
		return line
	}
}

// keptItem is a main-thread item a read keeps, with the seq of the event it came from.
type keptItem struct {
	seq  int64
	item *orreryv1.ConversationItem
}

// read scans the session's events in pages of eventPageSize and returns the main-thread items the delta carries, the
// seq of the oldest of them when the delta is a reset (0 otherwise), and the row and unfinished text of the last page.
// The first read scans from seq 0, so it sees the whole history: the origin and the newest request. It keeps the newest
// limit items when the client asked for a reset, and the items above its seq otherwise. Later reads scan from the seq
// the stream has reached and keep every item they read. Each read also reads the prompt states (see readPrompts), and
// it keeps no item that withholds reports. The items it returns carry their step facts (see withStepFacts) and their
// client messages (see withClientMessages). Each read also reads the running design steps (see readDesignSteps).
func (w *sessionWatch) read(
	ctx context.Context,
	first bool,
) ([]*orreryv1.ConversationItem, int64, store.EngineHistory, error) {
	if w.reader == nil {
		return nil, 0, store.EngineHistory{}, listError(connect.CodeUnavailable, "store unavailable")
	}
	if err := w.readPrompts(ctx); err != nil {
		return nil, 0, store.EngineHistory{}, err
	}
	if err := w.readDesignSteps(ctx); err != nil {
		return nil, 0, store.EngineHistory{}, err
	}
	reset := first && w.after == 0
	after := w.seq
	if first {
		after = 0
	}
	var kept []keptItem
	for {
		page, err := w.reader.EngineHistory(ctx, w.id, after, eventPageSize)
		if err != nil {
			return nil, 0, store.EngineHistory{}, sessionReadError(err)
		}
		if admitErr := w.admit(ctx, page.Kind); admitErr != nil {
			return nil, 0, store.EngineHistory{}, admitErr
		}
		for _, event := range page.Events {
			kept, err = w.collect(kept, event, first, reset)
			if err != nil {
				return nil, 0, store.EngineHistory{}, err
			}
		}
		if n := len(page.Events); n > 0 {
			after = page.Events[n-1].Seq
			w.seq = after
		}
		if len(page.Events) < eventPageSize {
			return w.finishRead(ctx, kept, reset, page)
		}
	}
}

// finishRead returns the delta of a read's last page: the kept items (see keptItems) with their step facts set (see
// withStepFacts) and their client message set (see withClientMessages), the seq of the oldest of them, and page. A
// failed facts or message read is answered as a failed session read is.
func (w *sessionWatch) finishRead(
	ctx context.Context,
	kept []keptItem,
	reset bool,
	page store.EngineHistory,
) ([]*orreryv1.ConversationItem, int64, store.EngineHistory, error) {
	items, oldest := keptItems(kept, reset)
	if err := withStepFacts(ctx, w.reader, items); err != nil {
		return nil, 0, store.EngineHistory{}, sessionReadError(err)
	}
	if err := withClientMessages(ctx, w.reader, clientsend.SessionTarget(w.id), items); err != nil {
		return nil, 0, store.EngineHistory{}, sessionReadError(err)
	}
	return items, oldest, page, nil
}

// keptItems returns the items of kept in order, and the seq of the oldest of them when reset is set, or 0 when kept is
// empty or reset is not set.
func keptItems(kept []keptItem, reset bool) ([]*orreryv1.ConversationItem, int64) {
	items := make([]*orreryv1.ConversationItem, 0, len(kept))
	for _, k := range kept {
		items = append(items, k.item)
	}
	if !reset || len(kept) == 0 {
		return items, 0
	}
	return items, kept[0].seq
}

// admit returns nil for an engine session and for a step session StepStatus admits. Any other kind is not found.
func (w *sessionWatch) admit(ctx context.Context, kind string) error {
	switch kind {
	case store.KindEngine:
		return nil
	case store.KindStep:
		return w.checkStep(ctx)
	default:
		return sessionNotFound()
	}
}

// checkStep asks StepStatus about the step session, once per stream, and admits it when the row carries an epic label.
// A nil client, a step that is not found and a step with no label answer not_found. Any other StepStatus error answers
// unavailable, and a refused check leaves the stream with nothing sent.
func (w *sessionWatch) checkStep(ctx context.Context) error {
	if w.stepAdmitted {
		return nil
	}
	if w.steps == nil {
		return sessionNotFound()
	}
	resp, err := w.steps.StepStatus(ctx, connect.NewRequest(&enginev1.StepStatusRequest{Id: w.id}))
	var connectErr *connect.Error
	switch {
	case err != nil && errors.As(err, &connectErr) && connectErr.Code() == connect.CodeNotFound:
		return sessionNotFound()
	case err != nil:
		return listError(connect.CodeUnavailable, stepsUnavailable)
	case resp.Msg.GetStep().GetEpic() == "":
		return sessionNotFound()
	}
	w.stepAdmitted = true
	return nil
}

// collect tracks one event and appends its main-thread items to kept when the delta carries them (see shownItems). first
// and reset are read's flags: a first read skips the items at or below the seq the client holds, and a reset keeps the
// newest limit. An item that withholds reports is tracked but not kept, so it takes no place in the limit.
func (w *sessionWatch) collect(
	kept []keptItem,
	event store.EngineEvent,
	first, reset bool,
) ([]keptItem, error) {
	item, ok, err := sessionItem(event)
	if err == nil {
		err = w.track(event, item, ok)
	}
	if err != nil {
		return nil, listError(connect.CodeInternal, "read sessions")
	}
	shown, err := shownItems(event, item, ok && !w.withholds(item))
	if err != nil {
		return nil, listError(connect.CodeInternal, "read sessions")
	}
	if first && event.Seq <= w.after {
		return kept, nil
	}
	for _, shownItem := range shown {
		kept = append(kept, keptItem{seq: event.Seq, item: shownItem})
		if reset && len(kept) > w.limit {
			kept = kept[1:]
		}
	}
	return kept, nil
}

// clearsInterrupt reports whether the prompt item is one that clears an engine_interrupt for the waits label: one the
// owner sent, or the engine's resume prompt (see store.Store.QuietSessions).
func clearsInterrupt(item *orreryv1.ConversationItem) bool {
	return item.GetSender() == store.PromptSenderOwner || item.GetSender() == store.PromptSenderEngine
}

// track records what an event sets for the stream: the origin, from the session's first prompt; the request, from each
// unrefused request; the seqs that interrupting and pending read, and the time of the interrupt, from each
// engine_interrupt, engine_turn_ended, owner prompt and engine_changed that leaves working; the turn start, from each
// engine_added and engine_changed that sets a state (see trackState); the background task, from each engine_task (see
// foldTask); and the open blocking call, from each engine_call_long, which a tool result of that call, a turn end or an
// exit clears (see trackCall, trackCallLong and trackChange). item and ok are sessionItem's result for event. It returns
// the decode error of a request, interrupt, state change, task or long call.
func (w *sessionWatch) track(event store.EngineEvent, item *orreryv1.ConversationItem, ok bool) error {
	switch event.Kind {
	case store.EventEnginePrompt:
		if ok && !w.haveOrigin {
			w.origin = cutRunes(item.GetText(), originRunes)
			w.haveOrigin = true
		}
		if ok && clearsInterrupt(item) {
			w.ownerPromptSeq = event.Seq
		}
	case store.EventEngineTurnEnded:
		w.turnEndSeq = event.Seq
		w.turnEndAt, w.turnEnded = event.At, true
		w.blocking = nil
	case store.EventEngineAdded:
		return w.trackAdded(event)
	case store.EventEngineChanged:
		return w.trackChange(event)
	case store.EventEngineInterrupt:
		turning, err := sessionInterruptTurning(event.Payload)
		if err != nil {
			return err
		}
		w.interruptSeq, w.interruptTurning, w.interruptAt = event.Seq, turning, event.At
	case store.EventEngineRequest:
		req, open, err := sessionRequest(event.Payload)
		if err != nil {
			return err
		}
		if open {
			w.request = req
		}
	case store.EventEngineTask:
		return w.foldTask(event)
	default:
		return w.trackCall(event, item, ok)
	}
	return nil
}

// trackChange records the seq of an engine_changed whose fields set state to a value other than working, as leaveSeq,
// moves the turn start for a state it sets (see trackState), and clears the open blocking call when the state is
// stopped or failed, since the session has exited. It returns the decode error of the payload.
func (w *sessionWatch) trackChange(event store.EngineEvent) error {
	changed, err := engineChanged(event.Payload)
	if err != nil {
		return err
	}
	if changed.State == nil {
		return nil
	}
	if *changed.State != string(protocol.StateWorking) {
		w.leaveSeq = event.Seq
	}
	if *changed.State == stateStopped || *changed.State == stateFailed {
		w.blocking = nil
	}
	w.trackState(*changed.State, event.At)
	return nil
}

// trackCall records the open blocking call an event sets: the call an engine_call_long names (see trackCallLong), and
// the call a tool result of that call ends. item and ok are sessionItem's result for event. It returns the decode error
// of an engine_call_long's payload.
func (w *sessionWatch) trackCall(event store.EngineEvent, item *orreryv1.ConversationItem, ok bool) error {
	switch event.Kind {
	case store.EventEngineCallLong:
		return w.trackCallLong(event)
	case store.EventEngineBlock:
		if ok && w.blocking != nil && item.GetKind() == "result" && item.GetId() == w.blocking.GetToolUseId() {
			w.blocking = nil
		}
	}
	return nil
}

// trackCallLong records the call an engine_call_long names as the open blocking call, in place of any call the stream
// noticed before it. It returns the decode error of the payload.
func (w *sessionWatch) trackCallLong(event store.EngineEvent) error {
	body := &orreryv1.EngineCallLong{}
	if err := protojson.Unmarshal([]byte(event.Payload), body); err != nil {
		return fmt.Errorf("decode %s event %d: %w", event.Kind, event.Seq, err)
	}
	w.blocking = &orreryv1.BlockingCall{
		ToolUseId: body.GetToolUseId(), Tool: body.GetTool(), Label: body.GetLabel(), Start: body.GetStart(),
	}
	return nil
}

// trackAdded moves the turn start for the state an engine_added sets the session to (see trackState). It returns the
// decode error of the payload.
func (w *sessionWatch) trackAdded(event store.EngineEvent) error {
	state, err := engineAddedState(event.Payload)
	if err != nil {
		return err
	}
	w.trackState(state, event.At)
	return nil
}

// trackState moves the turn start for a state the session is set to at the unix seconds at. A turn starts when the
// session is set to working from a state other than working or waiting, and when it is set to working from working
// after a turn end that no state change has followed, at that turn end's time. A state other than working or waiting
// ends the turn, and waiting keeps it, so an answered request does not move it.
func (w *sessionWatch) trackState(state string, at int64) {
	working, waiting := string(protocol.StateWorking), string(protocol.StateWaiting)
	switch {
	case state == working && w.turnState != working && w.turnState != waiting:
		w.turnStart = at
	case state == working && w.turnState == working && w.turnEnded:
		w.turnStart = w.turnEndAt
	case state != working && state != waiting:
		w.turnStart = 0
	}
	w.turnState = state
	w.turnEnded = false
}

// engineAddedState returns the state an engine_added payload adds its session in. It returns the decode error of the
// payload.
func engineAddedState(payload string) (string, error) {
	body := &orreryv1.EngineAdded{}
	if err := protojson.Unmarshal([]byte(payload), body); err != nil {
		return "", fmt.Errorf("decode engine added: %w", err)
	}
	return body.GetState(), nil
}

// requestPutOff reports whether the open request of the session is put off, as headlessPutOff judges it. The marks are
// read only while history waits on a request, so a session with no open request reads no marks and is not put off. A
// failed read is returned as readPutOffMarks answers it.
func (w *sessionWatch) requestPutOff(ctx context.Context, history store.EngineHistory) (bool, error) {
	if history.State != string(protocol.StateWaiting) || w.request == nil {
		return false, nil
	}
	marks, err := readPutOffMarks(ctx, w.reader)
	if err != nil {
		return false, err
	}
	return headlessPutOff(marks, w.id, w.request.GetId(), history.State), nil
}

// state returns the state of the session as history reads it: its origin, its headless session without the summary
// and newest reply, its context figure when its transcript is read, whether the owner's interrupt is running and when
// it was made (see interrupting and interruptingSince), when the running turn started (see turnSince), the caller
// events it is owed (pending), the background tasks it carries at the clock's time (see backgroundRows), the open
// blocking call it noticed (see trackCallLong), and the open request while the session waits on one. putOff is whether
// that request is put off, and the headless session and the request carry it. The request is a copy of w.request, so
// w.request is not changed.
func (w *sessionWatch) state(
	history store.EngineHistory,
	pending []*orreryv1.PendingEvent,
	putOff bool,
) (*orreryv1.ConversationState, error) {
	changed, err := parseStamp(history.Changed)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read sessions")
	}
	seen, err := parseStamp(history.Seen)
	if err != nil {
		return nil, listError(connect.CodeInternal, "read sessions")
	}
	interrupting := w.interrupting(history.State)
	var interruptingSince int64
	if interrupting {
		interruptingSince = w.interruptAt
	}
	var turnSince int64
	if history.State == string(protocol.StateWorking) {
		turnSince = w.turnStart
	}
	state := &orreryv1.ConversationState{
		Origin: w.origin,
		Session: &orreryv1.HeadlessSession{
			Id:       w.id,
			Dir:      history.Dir,
			Label:    sessionLabel(history.Dir, history.Title, history.FirstPrompt),
			State:    history.State,
			Changed:  changed,
			Seen:     seen,
			Question: history.Question,
			PutOff:   putOff,
			Host:     history.Host,
			Harness:  history.Harness,
			Model:    history.Model,
		},
		Interrupting:      interrupting,
		InterruptingSince: interruptingSince,
		TurnSince:         turnSince,
		Pending:           pending,
		Background:        w.backgroundRows(w.now().Unix()),
		Blocking:          w.blocking,
	}
	if w.transcript != "" {
		state.Context = &orreryv1.ConversationContext{Tokens: w.figure.Tokens, Window: w.figure.Window}
	}
	if w.servesRequest(history) {
		request := proto.CloneOf(w.request)
		request.PutOff = putOff
		state.Request = request
	}
	return state, nil
}

// readFigure sets the stream's context figure from the Claude transcript of the session history describes. The
// transcript is read whole when it is first found or changes, and then only what it has appended since, as
// conversationWatch follows a pane's. A session with no transcript, and a transcript that is missing or unreadable,
// has no figure: the error is not reported, and the next step looks for the transcript again.
func (w *sessionWatch) readFigure(history store.EngineHistory) {
	path := transcriptPath(w.home, history.Dir, history.ClaudeSession)
	if path == "" {
		w.dropFigure()
		return
	}
	if path == w.transcript {
		if follow, err := conversation.Since(path, w.transcriptSeq); err == nil {
			w.transcriptSeq = follow.End
			if follow.HasTokens {
				w.figure.Tokens = follow.Tokens
			}
			return
		}
	}
	conv, end, err := conversation.ReadEnd(path, 0)
	if err != nil {
		w.dropFigure()
		return
	}
	w.transcript, w.transcriptSeq, w.figure = path, end, conv.Context
}

// dropFigure clears the stream's transcript and its figure.
func (w *sessionWatch) dropFigure() {
	w.transcript, w.transcriptSeq, w.figure = "", 0, conversation.Context{}
}

// transcriptPath returns the path of the Claude transcript of the session in dir with the Claude session id, under
// home: <home>/.claude/projects/<dir with each rune that is not an ASCII letter or digit replaced by '-'>/<id>.jsonl.
// It returns "" when home or id is empty, or when id holds a path separator and so names no file in that directory.
func transcriptPath(home, dir, id string) string {
	if home == "" || id == "" || strings.ContainsRune(id, filepath.Separator) {
		return ""
	}
	project := strings.Map(func(r rune) rune {
		if isASCIIAlnum(r) {
			return r
		}
		return '-'
	}, dir)
	return filepath.Join(home, ".claude", "projects", project, id+".jsonl")
}

// isASCIIAlnum reports whether r is an ASCII letter or digit.
func isASCIIAlnum(r rune) bool {
	return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9')
}

// unfinishedTexts returns the main-conversation unfinished set of history: the text so far of each unfinished block
// with no parent tool use.
func unfinishedTexts(history store.EngineHistory) ([]*orreryv1.EngineText, error) {
	texts := make([]*orreryv1.EngineText, 0, len(history.Unfinished))
	for _, block := range history.Unfinished {
		if block.ParentToolUseID != "" {
			continue
		}
		if block.BlockIndex < math.MinInt32 || block.BlockIndex > math.MaxInt32 {
			return nil, listError(connect.CodeInternal, "read sessions")
		}
		texts = append(texts, &orreryv1.EngineText{
			MessageId: block.MessageID,
			Index:     int32(block.BlockIndex),
			Kind:      block.Kind,
			Text:      block.Text,
		})
	}
	return texts, nil
}

// sessionReadError returns the Connect error of a failed session read. Store detail never reaches the client.
func sessionReadError(err error) error {
	switch {
	case errors.Is(err, store.ErrNoEngineSession):
		return sessionNotFound()
	case errors.Is(err, store.ErrUnavailable):
		return listError(connect.CodeUnavailable, "store unavailable")
	default:
		return listError(connect.CodeInternal, "read sessions")
	}
}

// sessionNotFound is the error for a session that is missing or is not a headless engine session.
func sessionNotFound() error {
	return listError(connect.CodeNotFound, "session not found")
}

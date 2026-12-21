package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// headlineFakeHaiku is a haikuCaller that answers each call with its current reply and error, and records the schema
// and input of each call in order.
type headlineFakeHaiku struct {
	mu      sync.Mutex
	reply   json.RawMessage
	err     error
	schemas []string
	inputs  []string
}

// Call records the call and answers it with the fake's reply and error.
func (h *headlineFakeHaiku) Call(_ context.Context, schema, input string) (json.RawMessage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.schemas = append(h.schemas, schema)
	h.inputs = append(h.inputs, input)
	return h.reply, h.err
}

// answer sets the reply of the calls that follow, and clears the error they answer with.
func (h *headlineFakeHaiku) answer(reply json.RawMessage) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reply, h.err = reply, nil
}

// calls returns how many calls the fake has answered.
func (h *headlineFakeHaiku) calls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.inputs)
}

// lastInput returns the input of the newest call.
func (h *headlineFakeHaiku) lastInput() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.inputs[len(h.inputs)-1]
}

// headlineFakeSession is a session the fake store holds: its title, its first prompt, its turns oldest first, the unix
// seconds of its newest turn end, its headline with the unix seconds of the write, and its conversation summary.
type headlineFakeSession struct {
	title, firstPrompt string
	turns              []store.RecentTurn
	turnAt, headlineAt int64
	headline, summary  string
}

// headlineFakeStore is a SessionHeadlineStore over in-memory sessions. Like the store, it lists the sessions whose
// newest turn end is later than their headline_at, reads a session's newest turns oldest first, and writes a headline
// with its time and a non-blank summary, which a blank summary leaves as it is. readErr and writeErr make its reads and
// writes fail.
type headlineFakeStore struct {
	mu       sync.Mutex
	sessions map[string]*headlineFakeSession
	readErr  error
	writeErr error
	reads    int
}

// newHeadlineFakeStore returns a fake store with no sessions.
func newHeadlineFakeStore() *headlineFakeStore {
	return &headlineFakeStore{sessions: make(map[string]*headlineFakeSession)}
}

// addSession adds the session id with first prompt firstPrompt, no turns and no headline.
func (s *headlineFakeStore) addSession(id, firstPrompt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[id] = &headlineFakeSession{firstPrompt: firstPrompt}
}

// endTurn appends turns to the session id and records its newest turn end at at.
func (s *headlineFakeStore) endTurn(id string, at time.Time, turns ...store.RecentTurn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	sess.turns = append(sess.turns, turns...)
	sess.turnAt = at.Unix()
}

// failWrites makes the writes that follow fail with err, or succeed when err is nil.
func (s *headlineFakeStore) failWrites(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeErr = err
}

// failReads makes the reads that follow fail with err, or succeed when err is nil.
func (s *headlineFakeStore) failReads(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readErr = err
}

// readCount returns how many turn reads the fake has answered.
func (s *headlineFakeStore) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// headlineOf returns the stored headline of the session id, or "" when it has none.
func (s *headlineFakeStore) headlineOf(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id].headline
}

// summaryOf returns the stored conversation summary of the session id, or "" when it has none.
func (s *headlineFakeStore) summaryOf(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id].summary
}

// setTitleAndSummary sets the title and conversation summary the session id holds, as a stored session has them.
func (s *headlineFakeStore) setTitleAndSummary(id, title, summary string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[id]
	sess.title, sess.summary = title, summary
}

// HeadlineDueSessions lists the sessions whose newest turn end is later than their headline_at.
func (s *headlineFakeStore) HeadlineDueSessions(context.Context) ([]store.HeadlineDueSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []store.HeadlineDueSession
	for id, sess := range s.sessions {
		if sess.turnAt > sess.headlineAt {
			due = append(due, store.HeadlineDueSession{
				ID: id, Title: sess.title, FirstPrompt: sess.firstPrompt, ConversationSummary: sess.summary,
				TurnAt: sess.turnAt, HeadlineAt: sess.headlineAt,
			})
		}
	}
	return due, nil
}

// HeadlineDueSession returns the session id when it is due, and false when it is not or the fake does not hold it.
func (s *headlineFakeStore) HeadlineDueSession(_ context.Context, id string) (store.HeadlineDueSession, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	if !ok || sess.turnAt <= sess.headlineAt {
		return store.HeadlineDueSession{}, false, nil
	}
	return store.HeadlineDueSession{
		ID: id, Title: sess.title, FirstPrompt: sess.firstPrompt, ConversationSummary: sess.summary,
		TurnAt: sess.turnAt, HeadlineAt: sess.headlineAt,
	}, true, nil
}

// RecentTurns returns the newest items turns of the session id, oldest first, or readErr when the fake fails reads.
func (s *headlineFakeStore) RecentTurns(_ context.Context, id string, items int) ([]store.RecentTurn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.readErr != nil {
		return nil, s.readErr
	}
	turns := s.sessions[id].turns
	if len(turns) > items {
		turns = turns[len(turns)-items:]
	}
	return slices.Clone(turns), nil
}

// SetSessionHeadline stores headline, at and a non-blank summary as the headline, write time and conversation summary of
// the session id, or answers writeErr when the fake fails writes.
func (s *headlineFakeStore) SetSessionHeadline(_ context.Context, id, headline, summary string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writeErr != nil {
		return s.writeErr
	}
	sess := s.sessions[id]
	sess.headline = headline
	sess.headlineAt = at.Unix()
	if summary != "" {
		sess.summary = summary
	}
	return nil
}

// headlineClock is a synthetic clock that the test moves by hand.
type headlineClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the clock's time.
func (c *headlineClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// set moves the clock to at.
func (c *headlineClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// armedDeadline is a deadline a deadlineClock armed: its duration, the function that wakes its session, and whether Run
// stopped it.
type armedDeadline struct {
	d       time.Duration
	fire    func()
	stopped *atomic.Bool
}

// deadlineClock is the AfterFunc of the headline tests. It arms no real timer: each deadline it arms is sent on armed,
// for the test to fire.
type deadlineClock struct {
	armed chan armedDeadline
}

// afterFunc arms a deadline for d and sends it on armed. Its stop records that Run stopped the deadline.
func (c *deadlineClock) afterFunc(d time.Duration, fire func()) func() bool {
	dl := armedDeadline{d: d, fire: fire, stopped: new(atomic.Bool)}
	c.armed <- dl
	return func() bool {
		dl.stopped.Store(true)
		return true
	}
}

// take returns the deadline armed next, and fails t when none is armed.
func (c *deadlineClock) take(t *testing.T) armedDeadline {
	t.Helper()
	select {
	case dl := <-c.armed:
		return dl
	default:
		t.Fatal("no deadline armed, want one")
		return armedDeadline{}
	}
}

// noneArmed fails t when a deadline is armed and not yet taken.
func (c *deadlineClock) noneArmed(t *testing.T) {
	t.Helper()
	select {
	case dl := <-c.armed:
		t.Fatalf("deadline of %v armed, want none", dl.d)
	default:
	}
}

// headlineLoop is a SessionHeadlines started over a fake store, a synthetic clock and a fake deadline, and the channels a
// test drives it with.
type headlineLoop struct {
	clock     *headlineClock
	deadlines *deadlineClock
	headlines *SessionHeadlines
	passes    chan struct{}
	done      chan struct{}
	cancel    context.CancelFunc
}

// startHeadlineLoop starts a SessionHeadlines over st and haiku on a synthetic clock at start, and returns once its
// start pass is done. Its retry timer never fires. The test's end stops it too.
func startHeadlineLoop(t *testing.T, st SessionHeadlineStore, haiku haikuCaller, start time.Time) *headlineLoop {
	t.Helper()
	passes := make(chan struct{}, 16)
	ctx, cancel := context.WithCancel(t.Context())
	loop := &headlineLoop{
		clock:     &headlineClock{now: start},
		deadlines: &deadlineClock{armed: make(chan armedDeadline, 16)},
		passes:    passes,
		done:      make(chan struct{}),
		cancel:    cancel,
	}
	loop.headlines = NewSessionHeadlines(SessionHeadlinesConfig{
		Store:     st,
		Haiku:     haiku,
		NewTimer:  unfiredTimer,
		AfterFunc: loop.deadlines.afterFunc,
		Now:       loop.clock.Now,
		Passed:    func() { passes <- struct{}{} },
	})
	go func() {
		defer close(loop.done)
		loop.headlines.Run(ctx)
	}()
	t.Cleanup(loop.stop)
	<-passes
	return loop
}

// stop ends the loop and waits for Run to return. It is safe to call more than once.
func (l *headlineLoop) stop() {
	l.cancel()
	<-l.done
}

// wakeAt moves the clock to at, wakes session as the store's turn-end hook does, and waits until the pass it starts is
// done.
func (l *headlineLoop) wakeAt(at time.Time, session string) {
	l.clock.set(at)
	l.headlines.Wake(session)
	<-l.passes
}

// fire moves the clock to at, fires dl, which wakes its session, and waits until the pass it starts is done.
func (l *headlineLoop) fire(dl armedDeadline, at time.Time) {
	l.clock.set(at)
	dl.fire()
	<-l.passes
}

// headlineStart returns the time the headline tests start their loops at.
func headlineStart() time.Time {
	return time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
}

// TestSessionHeadlineTurnEndWritesFromFirstPromptAndRecentTurns covers R1: a turn end makes the session due, the call's
// input carries the session's first prompt and its 12 newest turns oldest first, and the trimmed reply is stored as the
// headline.
func TestSessionHeadlineTurnEndWritesFromFirstPromptAndRecentTurns(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-alpha", "fix the login redirect")
	turns := make([]store.RecentTurn, 0, 14)
	for i := range 14 {
		role := "assistant"
		if i%2 == 0 {
			role = "user"
		}
		turns = append(turns, store.RecentTurn{Role: role, Text: fmt.Sprintf("reply %02d", i)})
	}
	st.endTurn("e-alpha", start, turns...)
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"  Login redirect fix  "}`)}

	startHeadlineLoop(t, st, haiku, start)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after the turn end = %d, want 1", got)
	}
	if !slices.Contains(haiku.schemas, sessionHeadlineSchema) {
		t.Fatalf("schemas = %v, want the headline schema", haiku.schemas)
	}
	input := haiku.lastInput()
	if !strings.Contains(input, "fix the login redirect") {
		t.Fatalf("input = %q, want the first prompt", input)
	}
	if strings.Contains(input, "reply 01") || !strings.Contains(input, "reply 02") {
		t.Fatalf("input = %q, want the 12 newest turns and no older one", input)
	}
	if !strings.Contains(input, "user: reply 02") || !strings.Contains(input, "assistant: reply 13") {
		t.Fatalf("input = %q, want each turn with its role", input)
	}
	if first, last := strings.Index(input, "reply 02"), strings.Index(input, "reply 13"); first > last {
		t.Fatalf("input = %q, want the turns oldest first", input)
	}
	if got := st.headlineOf("e-alpha"); got != "Login redirect fix" {
		t.Fatalf("headline = %q, want the trimmed reply", got)
	}
}

// TestSessionHeadlineSecondTurnInsideWindowWritesNothingAtOnce covers R1: a turn end within 5 minutes of the last
// headline writes nothing at once, and its session's deadline is armed for the time left in the window.
func TestSessionHeadlineSecondTurnInsideWindowWritesNothingAtOnce(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-beta", "p")
	st.endTurn("e-beta", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"First headline"}`)}
	loop := startHeadlineLoop(t, st, haiku, start)

	st.endTurn("e-beta", start.Add(time.Minute), store.RecentTurn{Role: "assistant", Text: "second"})
	loop.wakeAt(start.Add(time.Minute), "e-beta")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls inside the window = %d, want still 1", got)
	}
	if got := st.headlineOf("e-beta"); got != "First headline" {
		t.Fatalf("headline inside the window = %q, want it unchanged", got)
	}
	dl := loop.deadlines.take(t)
	if dl.d != 4*time.Minute {
		t.Fatalf("deadline armed for %v, want the 4 minutes left in the window", dl.d)
	}
	loop.stop()
	if !dl.stopped.Load() {
		t.Fatal("deadline still armed after Run returned, want it stopped")
	}
}

// TestSessionHeadlineWaitingTurnIsWrittenOncePastFiveMinutes covers R1: a turn end inside the window is written by the
// deadline that fires when the window passes, with no further turn, and not again after that.
func TestSessionHeadlineWaitingTurnIsWrittenOncePastFiveMinutes(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-gamma", "p")
	st.endTurn("e-gamma", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"First headline"}`)}
	loop := startHeadlineLoop(t, st, haiku, start)

	st.endTurn("e-gamma", start.Add(time.Minute), store.RecentTurn{Role: "assistant", Text: "second"})
	haiku.answer(json.RawMessage(`{"headline":"Second headline"}`))
	loop.wakeAt(start.Add(time.Minute), "e-gamma")
	dl := loop.deadlines.take(t)
	if dl.d != 4*time.Minute {
		t.Fatalf("deadline armed for %v, want the 4 minutes left in the window", dl.d)
	}
	loop.wakeAt(start.Add(5*time.Minute-time.Second), "e-gamma")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls just inside the window = %d, want still 1", got)
	}
	loop.deadlines.noneArmed(t)

	loop.fire(dl, start.Add(5*time.Minute))
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls once the window passes = %d, want 2", got)
	}
	if got := st.headlineOf("e-gamma"); got != "Second headline" {
		t.Fatalf("headline once the window passes = %q, want the second reply", got)
	}

	loop.wakeAt(start.Add(10*time.Minute), "e-gamma")
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls with no further turn = %d, want still 2", got)
	}
}

// TestSessionHeadlineTurnAfterFiveMinutesRefreshesHeadline covers R1: a turn end after the window refreshes the
// headline.
func TestSessionHeadlineTurnAfterFiveMinutesRefreshesHeadline(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-delta", "p")
	st.endTurn("e-delta", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"First headline"}`)}
	loop := startHeadlineLoop(t, st, haiku, start)

	haiku.answer(json.RawMessage(`{"headline":"Refreshed headline"}`))
	at := start.Add(6 * time.Minute)
	st.endTurn("e-delta", at, store.RecentTurn{Role: "assistant", Text: "later"})
	loop.wakeAt(at, "e-delta")
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls after a turn past the window = %d, want 2", got)
	}
	if got := st.headlineOf("e-delta"); got != "Refreshed headline" {
		t.Fatalf("headline after a turn past the window = %q, want the refreshed reply", got)
	}
}

// TestSessionHeadlineFailedCallIsNotRetriedInsideFiveMinutes covers R1: a failed headline call holds its session off
// for 5 minutes, and the call is made again once they pass.
func TestSessionHeadlineFailedCallIsNotRetriedInsideFiveMinutes(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-epsilon", "p")
	st.endTurn("e-epsilon", start, store.RecentTurn{Role: "assistant", Text: "first"})
	haiku := &headlineFakeHaiku{err: errors.New("claude exited 3")}
	loop := startHeadlineLoop(t, st, haiku, start)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after the failed start = %d, want 1", got)
	}
	dl := loop.deadlines.take(t)
	if dl.d != sessionHeadlineInterval {
		t.Fatalf("deadline armed for %v after the failed call, want %v", dl.d, sessionHeadlineInterval)
	}

	loop.wakeAt(start.Add(time.Minute), "e-epsilon")
	loop.wakeAt(start.Add(5*time.Minute-time.Second), "e-epsilon")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls inside the hold = %d, want still 1", got)
	}
	loop.deadlines.noneArmed(t)

	haiku.answer(json.RawMessage(`{"headline":"Recovered headline"}`))
	loop.fire(dl, start.Add(5*time.Minute))
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls once the hold passes = %d, want 2", got)
	}
	if got := st.headlineOf("e-epsilon"); got != "Recovered headline" {
		t.Fatalf("headline once the hold passes = %q, want the reply", got)
	}
}

// TestSessionHeadlineFailedWriteIsNotRetriedInsideFiveMinutes covers R1: a failed headline write holds its session off
// for 5 minutes, and the write is tried again once they pass.
func TestSessionHeadlineFailedWriteIsNotRetriedInsideFiveMinutes(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	st := newHeadlineFakeStore()
	st.addSession("e-zeta", "p")
	st.endTurn("e-zeta", start, store.RecentTurn{Role: "assistant", Text: "first"})
	st.failWrites(errors.New("store is busy"))
	haiku := &headlineFakeHaiku{reply: json.RawMessage(`{"headline":"Written headline"}`)}
	loop := startHeadlineLoop(t, st, haiku, start)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after the failed write = %d, want 1", got)
	}
	if got := st.headlineOf("e-zeta"); got != "" {
		t.Fatalf("headline after a failed write = %q, want empty", got)
	}
	dl := loop.deadlines.take(t)
	if dl.d != sessionHeadlineInterval {
		t.Fatalf("deadline armed for %v after the failed write, want %v", dl.d, sessionHeadlineInterval)
	}

	loop.wakeAt(start.Add(time.Minute), "e-zeta")
	loop.wakeAt(start.Add(5*time.Minute-time.Second), "e-zeta")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls inside the hold = %d, want still 1", got)
	}

	st.failWrites(nil)
	loop.fire(dl, start.Add(5*time.Minute))
	if got := haiku.calls(); got != 2 {
		t.Fatalf("calls once the hold passes = %d, want 2", got)
	}
	if got := st.headlineOf("e-zeta"); got != "Written headline" {
		t.Fatalf("headline once the hold passes = %q, want the reply", got)
	}
}

// TestSessionHeadlineFailedReadAndBlankReplyAreHeldOff covers R1: a failed recent-turns read and a blank reply each
// hold their session off, so neither the read nor the call is made again inside 5 minutes.
func TestSessionHeadlineFailedReadAndBlankReplyAreHeldOff(t *testing.T) {
	t.Parallel()
	start := headlineStart()
	cases := []struct {
		name    string
		readErr error
		reply   json.RawMessage
	}{
		{name: "recent turns read fails", readErr: errors.New("store is busy")},
		{name: "reply is blank", reply: json.RawMessage(`{"headline":" \n "}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := newHeadlineFakeStore()
			st.addSession("e-eta", "p")
			st.endTurn("e-eta", start, store.RecentTurn{Role: "assistant", Text: "first"})
			st.failReads(tc.readErr)
			haiku := &headlineFakeHaiku{reply: tc.reply}
			loop := startHeadlineLoop(t, st, haiku, start)
			dl := loop.deadlines.take(t)
			if dl.d != sessionHeadlineInterval {
				t.Fatalf("deadline armed for %v, want %v", dl.d, sessionHeadlineInterval)
			}
			reads, calls := st.readCount(), haiku.calls()

			loop.wakeAt(start.Add(5*time.Minute-time.Second), "e-eta")
			if got := st.readCount(); got != reads {
				t.Fatalf("reads inside the hold = %d, want %d", got, reads)
			}
			if got := haiku.calls(); got != calls {
				t.Fatalf("calls inside the hold = %d, want %d", got, calls)
			}
			if got := st.headlineOf("e-eta"); got != "" {
				t.Fatalf("headline = %q, want empty", got)
			}
		})
	}
}

func TestSessionHeadlineKeepsOpeningTurnOnce(t *testing.T) {
	t.Parallel()
	row := store.HeadlineDueSession{FirstPrompt: "Investigate the retry"}
	turns := []store.RecentTurn{
		{Role: "user", Text: row.FirstPrompt},
		{Role: "assistant", Text: "Please clarify"},
		{Role: "user", Text: row.FirstPrompt},
	}
	input := sessionHeadlineInput(row, turns)
	if strings.Count(input, row.FirstPrompt) != 2 ||
		!strings.Contains(input, "assistant: Please clarify\nuser: "+row.FirstPrompt) {
		t.Fatalf("want one copy of the opening prompt and the later repeat in order, got %s", input)
	}
}

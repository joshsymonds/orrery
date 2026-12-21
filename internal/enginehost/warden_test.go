package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
	"github.com/joshsymonds/orrery/internal/store"
)

// wardenTestTime is the time the warden tests read the board at and the wakes are stamped at.
func wardenTestTime() time.Time {
	return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
}

// wardenTestQueue returns the queue of the warden tests' host in order: the waiting request ids, as newWardenTest
// queues them.
func wardenTestQueue() []string {
	return []string{"req-1", "req-2", "req-3"}
}

// wardenFakeBroker is the broker of the warden tests: a host's running and waiting requests, the queue in order, the
// host's last sample, the checks the warden asks for, and the rulings and looks it is asked for. Reorder moves the
// waiting requests as the broker does. A refuse set makes StopRun, LookAgain and Admit fail with it, recording
// nothing.
type wardenFakeBroker struct {
	mu      sync.Mutex
	running []grants.BoardRun
	waiting []grants.BoardWait
	sample  grants.HostSample
	checks  []time.Duration
	stops   []grants.RunStop
	looks   []wardenLookAgain
	admits  []grants.AdmitRuling
	refuse  error
}

// Admit records the admit rulings it is given and returns nil, or the refusal set.
func (b *wardenFakeBroker) Admit(rulings []grants.AdmitRuling) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refuse != nil {
		return b.refuse
	}
	b.admits = append(b.admits, rulings...)
	return nil
}

// admitted returns the admit rulings the broker was given, in order.
func (b *wardenFakeBroker) admitted() []grants.AdmitRuling {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.admits)
}

// wardenLookAgain is one LookAgain the warden's broker was asked for: the grant it names and the delay.
type wardenLookAgain struct {
	grant string
	after time.Duration
}

// StopRun records the ruling it is given and returns nil, or the refusal set.
func (b *wardenFakeBroker) StopRun(stop grants.RunStop) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refuse != nil {
		return b.refuse
	}
	b.stops = append(b.stops, stop)
	return nil
}

// LookAgain records the look it is asked for and returns nil, or the refusal set.
func (b *wardenFakeBroker) LookAgain(grant string, after time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.refuse != nil {
		return b.refuse
	}
	b.looks = append(b.looks, wardenLookAgain{grant: grant, after: after})
	return nil
}

// stopped returns the rulings the broker was given to stop runs with, in order.
func (b *wardenFakeBroker) stopped() []grants.RunStop {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.stops)
}

// looked returns the looks the broker was asked for, in order.
func (b *wardenFakeBroker) looked() []wardenLookAgain {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.looks)
}

// Board returns the board of host as the fake holds it.
func (b *wardenFakeBroker) Board(host string) grants.Board {
	b.mu.Lock()
	defer b.mu.Unlock()
	return grants.Board{
		Host: host, At: wardenTestTime(), Running: slices.Clone(b.running), Waiting: slices.Clone(b.waiting),
		Sample: b.sample,
	}
}

// Reorder moves the requests named to the front of the queue, in the order given, as the broker does, and fails for a
// request that is not waiting.
func (b *wardenFakeBroker) Reorder(_ string, requests []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var front []grants.BoardWait
	for _, id := range requests {
		i := slices.IndexFunc(b.waiting, func(wait grants.BoardWait) bool { return wait.Request == id })
		if i < 0 {
			return fmt.Errorf("request %s is not waiting", id)
		}
		front = append(front, b.waiting[i])
	}
	rest := slices.DeleteFunc(slices.Clone(b.waiting), func(wait grants.BoardWait) bool {
		return slices.ContainsFunc(front, func(moved grants.BoardWait) bool { return moved.Request == wait.Request })
	})
	b.waiting = slices.Concat(front, rest)
	return nil
}

// WardenCheck records the check the warden asked for.
func (b *wardenFakeBroker) WardenCheck(_ string, after time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.checks = append(b.checks, after)
}

// queue returns the ids of the waiting requests, in queue order.
func (b *wardenFakeBroker) queue() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := make([]string, 0, len(b.waiting))
	for _, wait := range b.waiting {
		ids = append(ids, wait.Request)
	}
	return ids
}

// checked returns the checks the warden asked for, in order.
func (b *wardenFakeBroker) checked() []time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.checks)
}

// wardenCancel is one capture the warden cancelled, with its reason.
type wardenCancel struct {
	capture string
	reason  string
}

// wardenFakeCaptures records the captures the warden cancels.
type wardenFakeCaptures struct {
	mu      sync.Mutex
	cancels []wardenCancel
}

// Cancel records the capture cancelled and its reason.
func (c *wardenFakeCaptures) Cancel(_ context.Context, capture, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancels = append(c.cancels, wardenCancel{capture: capture, reason: reason})
	return nil
}

// cancelled returns the captures cancelled, in order.
func (c *wardenFakeCaptures) cancelled() []wardenCancel {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.cancels)
}

// wardenAsk is one question the warden sent to an epic's gatherer.
type wardenAsk struct {
	epic   string
	briefs []string
	text   string
}

// wardenFakeGatherers records the questions the warden asks.
type wardenFakeGatherers struct {
	mu   sync.Mutex
	asks []wardenAsk
}

// Ask records the question asked of epic.
func (g *wardenFakeGatherers) Ask(_ context.Context, epic string, briefs []string, text string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asks = append(g.asks, wardenAsk{epic: epic, briefs: briefs, text: text})
	return nil
}

// asked returns the questions asked, in order.
func (g *wardenFakeGatherers) asked() []wardenAsk {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.asks)
}

// wardenTell is one word the owner was given: the warden it is from, its cause, its words, its whole text, which ends
// with the board, and whether it alerted the owner. A tell that alerted the owner was told under a new cause, or says
// that the standing notice cleared (cleared). One that did not changed the standing notice in place.
type wardenTell struct {
	warden  string
	cause   string
	words   string
	text    string
	alerted bool
	cleared bool
}

// wardenFakeOwner is the owner of the warden tests. It keeps the notice that stands for each warden as the owner's
// notices do: a tell under the standing cause changes that notice and alerts no one, any other tell replaces it and
// alerts the owner, and a clear of a standing notice alerts the owner and leaves none standing. It records every word
// it is given, in order. at is when a notice it keeps was told.
type wardenFakeOwner struct {
	mu       sync.Mutex
	tells    []wardenTell
	standing map[string]WardenTold
	at       time.Time
}

// Told returns the notice that stands for warden.
func (o *wardenFakeOwner) Told(_ context.Context, warden string) (WardenTold, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	told, ok := o.standing[warden]
	return told, ok
}

// Tell records the tell, and reports whether it alerted the owner: it did unless cause stands for warden.
func (o *wardenFakeOwner) Tell(_ context.Context, warden, cause, text string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	told, standing := o.standing[warden]
	alerted := !standing || told.Cause != cause
	if alerted {
		told = WardenTold{Cause: cause, At: o.at}
	}
	told.Text = text
	if o.standing == nil {
		o.standing = map[string]WardenTold{}
	}
	o.standing[warden] = told
	o.tells = append(o.tells, wardenTell{
		warden: warden, cause: cause, words: wardenToldWords(text, wardenBoardHead), text: text, alerted: alerted,
	})
	return alerted
}

// Clear records that the notice that stands for warden cleared, and reports whether one stood.
func (o *wardenFakeOwner) Clear(_ context.Context, warden, text string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	told, standing := o.standing[warden]
	if !standing {
		return false
	}
	delete(o.standing, warden)
	o.tells = append(o.tells, wardenTell{
		warden: warden, cause: told.Cause, words: wardenToldWords(text, wardenBoardHead), text: text, alerted: true,
		cleared: true,
	})
	return true
}

// told returns the words the owner was given, in order.
func (o *wardenFakeOwner) told() []wardenTell {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.tells)
}

// wardenNoLedger is the failure ledger of a warden test that reads none: it records nothing and holds no item.
type wardenNoLedger struct{}

// RecordFailure records nothing.
func (wardenNoLedger) RecordFailure(context.Context, store.FailureRecord, time.Time) error {
	return nil
}

// FailureItems returns no item.
func (wardenNoLedger) FailureItems(context.Context, store.FailureFilter) ([]store.FailureItem, error) {
	return nil, nil
}

// wardenFakeStore is the store of the warden tests: it holds no open step. It records the command runs it is asked for,
// and returns the history seeded for each command key, newest first, up to the limit asked. It records each fault the
// warden records, and hands it on to ledger, the failure ledger a test sets to read the faults back from, when it has
// one.
type wardenFakeStore struct {
	mu       sync.Mutex
	commands []wardenCommandRuns
	history  map[string][]store.ProcessRun
	faults   []store.FailureRecord
	ledger   WardenLedger
}

// RecordFailure records rec, and hands it on to the ledger when the store has one.
func (s *wardenFakeStore) RecordFailure(ctx context.Context, rec store.FailureRecord, at time.Time) error {
	s.mu.Lock()
	s.faults = append(s.faults, rec)
	ledger := s.ledger
	s.mu.Unlock()
	if ledger == nil {
		return nil
	}
	return ledger.RecordFailure(ctx, rec, at)
}

// FailureItems returns the items of the ledger the store has, and none when it has no ledger.
func (s *wardenFakeStore) FailureItems(ctx context.Context, filter store.FailureFilter) ([]store.FailureItem, error) {
	s.mu.Lock()
	ledger := s.ledger
	s.mu.Unlock()
	if ledger == nil {
		return nil, nil
	}
	return ledger.FailureItems(ctx, filter)
}

// recorded returns the faults the warden recorded, in order.
func (s *wardenFakeStore) recorded() []store.FailureRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.faults)
}

// seed sets the history CommandRuns returns for commandKey to runs, newest first.
func (s *wardenFakeStore) seed(commandKey string, runs ...store.ProcessRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history[commandKey] = runs
}

// wardenCommandRuns is one CommandRuns the warden's store was asked for: the repository, the command key and the limit.
type wardenCommandRuns struct {
	repository string
	commandKey string
	limit      int
}

// OpenSteps returns no open step.
func (*wardenFakeStore) OpenSteps(context.Context) ([]store.StepRow, error) {
	return nil, nil
}

// CommandRuns records the command runs it is asked for, and returns the history seeded for the key, up to limit.
func (s *wardenFakeStore) CommandRuns(
	_ context.Context, repository, commandKey string, limit int,
) ([]store.ProcessRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, wardenCommandRuns{repository: repository, commandKey: commandKey, limit: limit})
	runs := s.history[commandKey]
	return slices.Clone(runs[:min(limit, len(runs))]), nil
}

// wardenFakeLive holds the live runs of the warden tests, by grant: the newest line and key lines each reports. A grant
// with no entry is no live run.
type wardenFakeLive struct {
	mu   sync.Mutex
	runs map[string]LiveRun
}

// Live returns the live run that holds grant, as the fake holds it.
func (l *wardenFakeLive) Live(_ context.Context, grant string) (LiveRun, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run, ok := l.runs[grant]
	return run, ok
}

// wardenFakeTasks records the exceptional runs the warden hands to their tasks' orchestrators.
type wardenFakeTasks struct {
	mu   sync.Mutex
	runs []ExceptionalRun
}

// Exceptional records the run it is handed and rules on nothing.
func (t *wardenFakeTasks) Exceptional(_ context.Context, run ExceptionalRun) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.runs = append(t.runs, run)
	return nil
}

// handed returns the exceptional runs handed to the tasks, in order.
func (t *wardenFakeTasks) handed() []ExceptionalRun {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.runs)
}

// wardenFakeSteps is the steps of the warden tests. A started step ends with the row queued for it, or with the row the
// test ends it with, and a subscription is offered its row whenever the step ends. A start on a host in refused is
// refused with that host's error, as a host that takes no work refuses one, and is not recorded.
type wardenFakeSteps struct {
	mu      sync.Mutex
	started []StepStart
	queued  []store.StepRow
	ends    map[string]store.StepRow
	subs    map[string]*StepSubscription
	starts  chan string
	refused map[string]error
}

// newWardenFakeSteps returns steps with none started.
func newWardenFakeSteps() *wardenFakeSteps {
	return &wardenFakeSteps{
		ends: map[string]store.StepRow{}, subs: map[string]*StepSubscription{}, starts: make(chan string, 16),
		refused: map[string]error{},
	}
}

// Start records the step started and gives it the next id. The next row queued ends it, if one is queued. Its id is
// sent on starts.
func (s *wardenFakeSteps) Start(_ context.Context, start StepStart) (string, error) {
	s.mu.Lock()
	if err, refused := s.refused[start.Host]; refused {
		s.mu.Unlock()
		return "", err
	}
	s.started = append(s.started, start)
	id := fmt.Sprintf("step-%d", len(s.started))
	if len(s.queued) > 0 {
		row := s.queued[0]
		s.queued = s.queued[1:]
		row.ID, row.Prompt, row.Schema = id, start.Prompt, start.Schema
		s.ends[id] = row
	}
	s.mu.Unlock()
	s.starts <- id
	return id, nil
}

// Subscribe returns a subscription to the step, offered its row when the step has ended.
func (s *wardenFakeSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	sub := NewStepSubscription(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[ids[0]] = sub
	if row, ok := s.ends[ids[0]]; ok {
		sub.Offer(row)
	}
	return sub, nil
}

// queue queues the row the next started step ends with.
func (s *wardenFakeSteps) queue(row store.StepRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queued = append(s.queued, row)
}

// end ends the step id with row, offering it to the subscription the step holds.
func (s *wardenFakeSteps) end(id string, row store.StepRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row.ID = id
	for i, start := range s.started {
		if id == fmt.Sprintf("step-%d", i+1) {
			row.Prompt, row.Schema = start.Prompt, start.Schema
		}
	}
	s.ends[id] = row
	if sub, ok := s.subs[id]; ok {
		sub.Offer(row)
	}
}

// stepStarts returns the steps started, in order.
func (s *wardenFakeSteps) stepStarts() []StepStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.started)
}

// wardenDoneRow returns the row of a step that ended done with result as its return.
func wardenDoneRow(result string) store.StepRow {
	return store.StepRow{End: stepLoopEndDone, Result: result}
}

// wardenTestFakes are the fakes a warden under test acts on and reads from.
type wardenTestFakes struct {
	broker      *wardenFakeBroker
	captures    *wardenFakeCaptures
	gatherers   *wardenFakeGatherers
	owner       *wardenFakeOwner
	steps       *wardenFakeSteps
	wardenStore *wardenFakeStore
	live        *wardenFakeLive
	tasks       *wardenFakeTasks
}

// newWardenTest returns a warden over fakes whose host box has a capture running for epic-a, and requests req-1
// (epic-a), req-2 and req-3 (epic-b) waiting in that order. Its agent is read from a role file of the test, its load is
// fixed, and it reads no wall clock and waits on no timer.
func newWardenTest(t *testing.T) (*Warden, *wardenTestFakes) {
	t.Helper()
	at := wardenTestTime()
	f := &wardenTestFakes{
		broker: &wardenFakeBroker{
			running: []grants.BoardRun{{
				Grant: "g1", Epic: "epic-a", Ref: "cap-1", Project: "/repos/epic-a", Kind: grants.KindCapture,
				Command: []string{"gradle", "test"}, Since: at.Add(-150 * time.Second),
			}},
			waiting: []grants.BoardWait{
				{
					Request: "req-1", Epic: "epic-a", Ref: "cap-2", Project: "/repos/epic-a", Kind: grants.KindCapture,
					Command: []string{"sleep", "9"}, Since: at.Add(-120 * time.Second), Reason: grants.WaitMemory,
				},
				{
					Request: "req-2", Epic: "epic-b", Ref: "cap-3", Project: "/repos/epic-b", Kind: grants.KindCapture,
					Command: []string{"sleep", "9"}, Since: at.Add(-90 * time.Second), Reason: grants.WaitMemory,
				},
				{
					Request: "req-3", Epic: "epic-b", Ref: "cap-4", Project: "/repos/epic-b", Kind: grants.KindCapture,
					Command: []string{"sleep", "9"}, Since: at.Add(-60 * time.Second), Reason: grants.WaitMemory,
				},
			},
		},
		captures:    &wardenFakeCaptures{},
		gatherers:   &wardenFakeGatherers{},
		owner:       &wardenFakeOwner{at: at},
		steps:       newWardenFakeSteps(),
		wardenStore: &wardenFakeStore{history: map[string][]store.ProcessRun{}},
		live:        &wardenFakeLive{runs: map[string]LiveRun{}},
		tasks:       &wardenFakeTasks{},
	}
	w := NewWarden(WardenConfig{
		Broker:    f.broker,
		Captures:  f.captures,
		Gatherers: f.gatherers,
		Owner:     f.owner,
		Steps:     f.steps,
		Store:     f.wardenStore,
		HostLoad: func(context.Context, string) (node.Load, error) {
			return node.Load{LoadPercent: 150, MemoryPercent: 50}, nil
		},
		Getenv:     wardenTestGetenv(t),
		Now:        wardenTestTime,
		After:      func(time.Duration) <-chan time.Time { return make(chan time.Time) },
		Tasks:      f.tasks,
		Live:       f.live,
		Hosts:      hostexec.Map{"box": hostexec.NewLocal(), "other": hostexec.NewLocal()},
		Controller: wardenTestController,
		Home:       func(context.Context) (string, error) { return wardenTestHome, nil },
	})
	return w, f
}

// The warden tests' controller, the host every warden step runs on, and the warden's home there.
const (
	wardenTestController = "controller"
	wardenTestHome       = "/state/orrery/warden"
)

// wardenTestGetenv writes a role file that has the warden's table, in a fresh XDG_CONFIG_HOME, and returns the getenv
// that names it.
func wardenTestGetenv(t *testing.T) func(string) string {
	t.Helper()
	return wardenTestRoleGetenv(t, wardenTestRole("warden"))
}

// wardenTestRole returns the role name, as a role file's table for it writes it: claude's harness and no other field.
func wardenTestRole(name string) roles.Role {
	return roles.Role{Name: name, Harness: roles.HarnessClaude}
}

// wardenTestRoleGetenv writes rs as the role file of a fresh XDG_CONFIG_HOME, and returns the getenv that names it.
func wardenTestRoleGetenv(t *testing.T, rs ...roles.Role) func(string) string {
	t.Helper()
	home := t.TempDir()
	rolestest.Write(t, home, rs...)
	return func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return home
		}
		return ""
	}
}

// wardenTestWake returns a wake of host box for why, stamped at the test time.
func wardenTestWake(reason grants.WakeReason, why string) grants.WardenWake {
	return grants.WardenWake{
		Host: "box", At: wardenTestTime(), Reasons: []grants.WakeReason{reason}, Why: []string{why},
	}
}

// wardenEffects is what a warden's choices did to its fakes: the queue of the host in order, the captures cancelled,
// the questions asked, the words the owner was told, and the checks the warden asked for.
type wardenEffects struct {
	queue   []string
	cancels []wardenCancel
	asks    []wardenAsk
	tells   []string
	checks  []time.Duration
}

// effects returns what the fakes hold.
func (f *wardenTestFakes) effects() wardenEffects {
	return wardenEffects{
		queue:   f.broker.queue(),
		cancels: f.captures.cancelled(),
		asks:    f.gatherers.asked(),
		tells:   wordsOf(f.owner.told()),
		checks:  f.broker.checked(),
	}
}

// wordsOf returns the words of the notices told, in order, and nil when there are none.
func wordsOf(told []wardenTell) []string {
	if len(told) == 0 {
		return nil
	}
	words := make([]string, len(told))
	for i, tell := range told {
		words[i] = tell.words
	}
	return words
}

// expectWardenStart receives the id of the next step started, and fails the test when it is not want.
func expectWardenStart(t *testing.T, steps *wardenFakeSteps, want string) {
	t.Helper()
	if got := <-steps.starts; got != want {
		t.Fatalf("step started %s, want %s", got, want)
	}
}

// checkWardenStart checks the step a wake starts: it is a read-only step on the controller, in the warden's home at its
// HEAD, labeled with the host it judges and with no epic, and it is judged by its return check and its schema alone.
// Its prompt holds the board and the wake, and its return check accepts result.
func checkWardenStart(t *testing.T, start StepStart, result string) {
	t.Helper()
	if !start.ReadOnly || start.Task != "warden:box" || start.Epic != "" || start.Host != wardenTestController {
		t.Errorf("step runs as read-only %v, task %q, epic %q, host %q; want read-only, warden:box, no epic, %s",
			start.ReadOnly, start.Task, start.Epic, start.Host, wardenTestController)
	}
	if start.Workspace != wardenTestHome || start.Revision != "" || start.Agent != "warden" {
		t.Errorf("step runs in %q at %q under role %q; want %s at HEAD under the warden role",
			start.Workspace, start.Revision, start.Agent, wardenTestHome)
	}
	if !start.Unjudged || start.ReturnCheck == nil {
		t.Fatalf("step unjudged %v, return check set %v; want unjudged with a return check",
			start.Unjudged, start.ReturnCheck != nil)
	}
	if failures := start.ReturnCheck(t.Context(), json.RawMessage(result)); len(failures) != 0 {
		t.Errorf("return check refuses %s: %v", result, failures)
	}
	if err := validateReturn(start.Schema, json.RawMessage(result)); err != nil {
		t.Errorf("schema refuses %s: %v", result, err)
	}
	if !strings.Contains(start.Prompt, "Board of host box, read at 2026-11-30T12:00:00Z.") {
		t.Errorf("prompt lacks the board of host box:\n%s", start.Prompt)
	}
}

// TestWardenChoiceCarriedOut has the warden return each choice, one per row, and checks its effect on the fakes.
// Reorder moves the named waiting requests to the front in the order given. Cancel ends a queued capture as cancelled
// by the warden with its reason; the broker's cancel, which gives its briefs back to waiting and wakes its epic's
// gatherer, is checked by TestWardenChoiceCarriedOutCancelCapture. Ask sends the named epic's gatherer the briefs and
// the question. Wait keeps the queue, and a choice may name the warden's next check. Tell gives the owner one notice
// with the warden's words and the board, under its cause. Each row also checks that its step is started as a read-only
// step on the controller, and that its return passes the step's check and schema.
func TestWardenChoiceCarriedOut(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		result string
		want   wardenEffects
	}{
		{
			name: "reorder",
			result: `{"status":"done","choice":"reorder","requests":[2,0],` +
				`"reason":"epic-b's second capture can run first"}`,
			want: wardenEffects{queue: []string{"req-3", "req-1", "req-2"}},
		},
		{
			name: "cancel",
			result: `{"status":"done","choice":"cancel","capture":"cap-3",` +
				`"reason":"its gate waits behind a stalled run"}`,
			want: wardenEffects{
				queue:   wardenTestQueue(),
				cancels: []wardenCancel{{capture: "cap-3", reason: "its gate waits behind a stalled run"}},
			},
		},
		{
			name: "ask",
			result: `{"status":"done","choice":"ask","epic":"epic-b","briefs":["run-2","run-3"],` +
				`"ask":"narrow these two briefs to the gate that failed","reason":"both wait on one gate"}`,
			want: wardenEffects{
				queue: wardenTestQueue(),
				asks: []wardenAsk{{
					epic:   "epic-b",
					briefs: []string{"run-2", "run-3"},
					text:   "narrow these two briefs to the gate that failed",
				}},
			},
		},
		{
			name:   "wait",
			result: `{"status":"done","choice":"wait","reason":"memory is settling","nextCheckSeconds":60}`,
			want:   wardenEffects{queue: wardenTestQueue(), checks: []time.Duration{60 * time.Second}},
		},
		{
			name: "tell",
			result: `{"status":"done","choice":"tell","cause":"cap-1 past forecast","words":"cap-1 has run past its ` +
				`forecast; stopping it is the owner's call","reason":"giving up on a capture is the owner's call"}`,
			want: wardenEffects{queue: wardenTestQueue(), tells: []string{
				"cap-1 has run past its forecast; stopping it is the owner's call",
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, f := newWardenTest(t)
			f.steps.queue(wardenDoneRow(tt.result))
			w.Wake(t.Context(), wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
			w.drives.Wait()
			started := f.steps.stepStarts()
			if len(started) != 1 {
				t.Fatalf("%d steps started, want 1", len(started))
			}
			checkWardenStart(t, started[0], tt.result)
			if got := f.effects(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("effects = %+v, want %+v", got, tt.want)
			}
			for _, tell := range f.owner.told() {
				if !strings.Contains(tell.text, "Board of host box") {
					t.Errorf("owner's notice holds no board of host box:\n%s", tell.text)
				}
				if tell.warden != "queue warden on box" || tell.cause != "cap-1 past forecast" || !tell.alerted {
					t.Errorf("tell = %+v, want the first tell of queue warden on box under its cause to alert", tell)
				}
			}
		})
	}
}

// TestWardenNoChoiceTellsOwner checks that a step that ends without a done return carries out no choice, records the
// fault in the failure ledger under the cause no choice, and tells the owner that the warden gave none, with how the
// step ended. A second such step records a second occurrence and changes the standing notice, alerting no one.
func TestWardenNoChoiceTellsOwner(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	failed := store.StepRow{
		End: stepLoopEndFailed, Reason: "its session ended before it returned", Workspace: wardenTestHome,
	}
	f.steps.queue(failed)
	f.steps.queue(failed)
	w.Wake(t.Context(), wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
	w.drives.Wait()
	w.Wake(t.Context(), wardenTestWake(grants.WakeCheck, "the check the warden named"))
	w.drives.Wait()
	words := "the warden gave no choice: its step ended failed: its session ended before it returned"
	want := wardenEffects{queue: wardenTestQueue(), tells: []string{words, words}}
	if got := f.effects(); !reflect.DeepEqual(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
	told := f.owner.told()
	for i, tell := range told {
		if !strings.Contains(tell.text, "Board of host box") {
			t.Errorf("owner's notice holds no board of host box:\n%s", tell.text)
		}
		if tell.cause != wardenNoChoiceCause || tell.alerted != (i == 0) {
			t.Errorf("tell %d = cause %q, alerted %v; want cause %q, and only the first to alert",
				i, tell.cause, tell.alerted, wardenNoChoiceCause)
		}
	}
	faults := f.wardenStore.recorded()
	if len(faults) != 2 {
		t.Fatalf("%d faults recorded, want one for each step with no choice", len(faults))
	}
	for i, fault := range faults {
		wantSource := fmt.Sprintf("step-%d", i+1)
		if fault.Identity.Sign != "queue warden on box: no choice" || fault.Identity.Description != words ||
			fault.Source != wantSource || fault.Repository != wardenTestHome ||
			fault.Ruling != store.FailureRulingWarden {
			t.Errorf("fault %d = %+v, want the no choice fault of queue warden on box from %s under %s",
				i, fault, wantSource, wardenTestHome)
		}
	}
}

// TestWardenWakesOnNoProgressNextCheck checks the wakes of the warden. Each wake starts a new step, and the next check
// a step returns reaches Broker.WardenCheck. A wake that arrives while a step runs is merged with the others that
// arrive then, and starts one step after the running one ends. The steps are held and ended by the test, so no wall
// clock is waited on.
func TestWardenWakesOnNoProgressNextCheck(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	ctx := t.Context()

	f.steps.queue(wardenDoneRow(
		`{"status":"done","choice":"wait","reason":"memory is settling","nextCheckSeconds":90}`))
	w.Wake(ctx, wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
	w.drives.Wait()
	expectWardenStart(t, f.steps, "step-1")
	if got := f.broker.checked(); !reflect.DeepEqual(got, []time.Duration{90 * time.Second}) {
		t.Fatalf("checks after the first step = %v, want [1m30s]", got)
	}

	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"still settling"}`))
	w.Wake(ctx, wardenTestWake(grants.WakeBehindForecast, "behind forecast on box: request req-2 has waited 2m"))
	w.drives.Wait()
	expectWardenStart(t, f.steps, "step-2")

	// step-3 is held: the test ends it after two more wakes have arrived while it runs.
	w.Wake(ctx, wardenTestWake(grants.WakeCheck, "check on box: asked for after 45s"))
	expectWardenStart(t, f.steps, "step-3")
	w.Wake(ctx, wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-2 waits"))
	w.Wake(ctx, wardenTestWake(grants.WakeCheck, "check on box: asked for after 30s"))
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"nothing changed"}`))
	f.steps.end("step-3", wardenDoneRow(
		`{"status":"done","choice":"wait","reason":"settled","nextCheckSeconds":45}`))
	w.drives.Wait()

	started := f.steps.stepStarts()
	if len(started) != 4 {
		t.Fatalf("%d steps started, want 4: one per wake, and one for the two merged while step-3 ran", len(started))
	}
	expectWardenStart(t, f.steps, "step-4")
	merged := started[3].Prompt
	for _, want := range []string{
		"Woken at 2026-11-30T12:00:00Z by nothing runs, check.",
		"- nothing runs on box: request req-2 waits",
		"- check on box: asked for after 30s",
	} {
		if !strings.Contains(merged, want) {
			t.Errorf("merged step's prompt lacks %q:\n%s", want, merged)
		}
	}
	want := []time.Duration{90 * time.Second, 45 * time.Second}
	if got := f.broker.checked(); !reflect.DeepEqual(got, want) {
		t.Errorf("checks = %v, want %v", got, want)
	}
}

// TestWardenReturnCheckRefuses checks the return check a warden step is run with: it refuses an id that names nothing
// on the board it read, and a choice that lacks a field its choice needs, and accepts a sound choice.
func TestWardenReturnCheckRefuses(t *testing.T) {
	t.Parallel()
	w, f := newWardenTest(t)
	f.steps.queue(wardenDoneRow(`{"status":"done","choice":"wait","reason":"memory is settling"}`))
	w.Wake(t.Context(), wardenTestWake(grants.WakeNothingRuns, "nothing runs on box: request req-1 waits"))
	w.drives.Wait()
	check := f.steps.stepStarts()[0].ReturnCheck
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{
			name:   "reorder names a request not waiting",
			result: `{"status":"done","choice":"reorder","requests":[9],"reason":"r"}`,
			want:   "unknown waiting index 9",
		},
		{
			name:   "reorder names no request",
			result: `{"status":"done","choice":"reorder","reason":"r"}`,
			want:   "reorder names no requests",
		},
		{
			name:   "cancel names a capture not on the board",
			result: `{"status":"done","choice":"cancel","capture":"cap-9","reason":"r"}`,
			want:   "capture cap-9 is not queued or running on host box",
		},
		{
			name:   "cancel gives no reason",
			result: `{"status":"done","choice":"cancel","capture":"cap-3","reason":""}`,
			want:   "cancel gives no reason",
		},
		{
			name:   "ask names an epic with no request on the host",
			result: `{"status":"done","choice":"ask","epic":"epic-z","briefs":["run-1"],"ask":"q","reason":"r"}`,
			want:   "epic epic-z has no request on host box",
		},
		{
			name:   "ask names no briefs",
			result: `{"status":"done","choice":"ask","epic":"epic-b","ask":"q","reason":"r"}`,
			want:   "ask names no briefs",
		},
		{
			name:   "tell has no words",
			result: `{"status":"done","choice":"tell","cause":"c","reason":"r"}`,
			want:   "tell has no words",
		},
		{
			name:   "tell names no cause",
			result: `{"status":"done","choice":"tell","words":"w","reason":"r"}`,
			want:   "tell names no cause",
		},
		{
			name:   "report names no cause",
			result: `{"status":"done","choice":"report","words":"w","reason":"r"}`,
			want:   "report names no cause",
		},
		{
			name:   "report has no words",
			result: `{"status":"done","choice":"report","cause":"c","reason":"r"}`,
			want:   "report has no words",
		},
		{
			name:   "sound report is accepted",
			result: `{"status":"done","choice":"report","cause":"c","words":"w","reason":"r"}`,
		},
		{
			name:   "sound cleared wait is accepted",
			result: `{"status":"done","choice":"wait","cleared":true,"reason":"r"}`,
		},
		{
			name:   "next check is negative",
			result: `{"status":"done","choice":"wait","reason":"r","nextCheckSeconds":-5}`,
			want:   "nextCheckSeconds is negative",
		},
		{
			name:   "next check is past a duration",
			result: `{"status":"done","choice":"wait","reason":"r","nextCheckSeconds":9223372037}`,
			want:   "is past the longest check",
		},
		{
			name:   "sound wait is accepted",
			result: `{"status":"done","choice":"wait","reason":"r","nextCheckSeconds":60}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			failures := check(t.Context(), json.RawMessage(tt.result))
			if tt.want == "" {
				if len(failures) != 0 {
					t.Errorf("return check refuses %s: %v", tt.result, failures)
				}
				return
			}
			if !slices.ContainsFunc(failures, func(line string) bool { return strings.Contains(line, tt.want) }) {
				t.Errorf("return check of %s = %v, want a line with %q", tt.result, failures, tt.want)
			}
		})
	}
}

func TestWardenChoiceScope(t *testing.T) {
	w, fake := newWardenTest(t)
	fake.broker.running = []grants.BoardRun{choiceRun("only", []string{"go", "test"})}
	const let = `{"status":"done","choice":"let_run","reason":"moving","nextCheckSeconds":30}`
	fake.steps.queue(wardenDoneRow(let))
	wakeExceptionalRun(t, w, "only")
	start := fake.steps.stepStarts()[0]
	checkWardenStart(t, start, let)
	if got := fake.broker.looked(); len(got) != 1 || got[0].grant != "only" {
		t.Errorf("wrong grant %v", got)
	}
	for _, extra := range []string{`"host":"other"`, `"run":"only"`, `"capture":""`, `"words":"ignored"`, `"briefs":[]`, `"nextCheckSeconds":0`} {
		if len(
			start.ReturnCheck(t.Context(), []byte(`{"status":"done","choice":"wait","reason":"quiet",`+extra+`}`)),
		) == 0 {
			t.Error("host accepted", extra)
		}
	}
}

func TestWardenStoredOffers(t *testing.T) {
	w, fake := newWardenTest(t)
	pin := hostPin{Runs: []string{"first", "second"}, Waiting: []string{"a", "b"}}
	row := wardenDoneRow(
		`{"status":"done","choice":"let_run","run":0,"reason":"making progress","nextCheckSeconds":12}`,
	)
	row.Prompt = hostHeader + schemaJSON(pin) + "\n"
	row.Schema = pin.schema(nil)
	fake.broker.running = []grants.BoardRun{
		choiceRun("second", []string{"make"}),
		choiceRun("first", []string{"go", "test"}),
	}
	w.finish(t.Context(), "box", row, grants.WardenWake{})
	fake.broker.running[1].Task = "task"
	w.finish(t.Context(), "box", row, grants.WardenWake{})
	fake.broker.running = fake.broker.running[:1]
	w.finish(t.Context(), "box", row, grants.WardenWake{})
	if got := fake.broker.looked(); len(got) != 1 || got[0].grant != "first" {
		t.Errorf("stale or task grant on adoption %v", got)
	}
	row.Result = `{"status":"done","choice":"reorder","requests":[1,0],"reason":"short first"}`
	got, err := wardenReturnOf(row, true)
	if err != nil || !slices.Equal(got.Requests, []string{"b", "a"}) {
		t.Fatalf("stored requests %v, %v", got, err)
	}
	old := wardenDoneRow(`{"status":"done","choice":"stop","run":"old","reason":"hung"}`)
	if got, err = wardenReturnOf(old, true); err != nil || got.Run != "old" {
		t.Fatalf("historical grant %v, %v", got, err)
	}
}

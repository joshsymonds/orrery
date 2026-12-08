package designnotice_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alertinbox/alertinboxtest"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/designnotice"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The design, session, host, repository and base the design notice tests are about, and the instant they start at. Each
// test's contracts, epics, steps and findings are invented by the constants below.
const (
	notesDesign  = "synthetic-notes-design"
	notesTitle   = "Synthetic notes design"
	notesSession = "synthetic-notes-session"
	notesHost    = "synthetic-notes-host"
	notesRepo    = "synthetic-notes-repo"
	notesBase    = "synthetic-notes-base"
	notesStart   = int64(1700000000)
	notesText    = "Keep the scout?"
	notesOther   = "Use the queue?"
)

// The contracts, epics and steps the tests raise notices for.
const (
	notesProposed    = "contract-proposed"
	notesAccept      = "contract-accept"
	notesSetAside    = "contract-set-aside"
	notesReleased    = "contract-released"
	notesPredecessor = "contract-predecessor"
	notesHeld        = "contract-held"
	notesStarts      = "contract-starts"
	notesCloses      = "contract-closes"
	notesDiscovery   = "step-discovery"
	notesClosure     = "step-closure"
)

// notesNever is the After and StoreAfter of the test Router and Inbox: a timer that never fires, so the waits end only
// when the test ends them, and no real timer runs.
func notesNever(time.Duration, func()) func() bool {
	return func() bool { return true }
}

// notesDesk is the Router's desk. It takes posts and reports no web input, so the owner is away from it.
type notesDesk struct{}

func (notesDesk) Post(deskstream.Notice) {}

func (notesDesk) Desk() int64 { return 0 }

// notesLog is the Router's notice log. It keeps each line the Router writes.
type notesLog struct {
	mu    sync.Mutex
	lines []route.Line
}

func (l *notesLog) Write(line route.Line) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	return nil
}

// notesPages is the Router's pages. It keeps the notices shown, each under its key with what it shows.
type notesPages struct {
	mu    sync.Mutex
	shown map[notice.Key]deskstream.Notice
}

func (p *notesPages) Show(key notice.Key, n deskstream.Notice) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shown[key] = n
}

func (p *notesPages) End(key notice.Key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.shown, key)
}

// snapshot returns a copy of the notices the pages show now.
func (p *notesPages) snapshot() map[notice.Key]deskstream.Notice {
	p.mu.Lock()
	defer p.mu.Unlock()
	shown := make(map[notice.Key]deskstream.Notice, len(p.shown))
	for key, n := range p.shown {
		shown[key] = n
	}
	return shown
}

// notesFixture is a design notice pass over a real store, wired to a real Router that raises each notice in a real
// alert inbox on that store. The inbox's relay accepts every push, and its pages are the fixture's notesPages. The
// inbox is also the history the Notices service lists. The clock is fixed: a test moves nothing in time, and no timer
// fires.
type notesFixture struct {
	t       *testing.T
	path    string
	store   *store.Store
	router  *route.Router
	inbox   *alertinbox.Inbox
	relay   *alertinboxtest.Relay
	pass    *designnotice.Pass
	pages   *notesPages
	log     *notesLog
	notices *enginehost.PageNotices
	now     time.Time
}

// newNotesFixture returns a fixture over an empty store that holds the session of the design's working conversation and
// the design itself.
func newNotesFixture(t *testing.T) *notesFixture {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	f := &notesFixture{
		t: t, path: path, store: st, pages: &notesPages{shown: make(map[notice.Key]deskstream.Notice)},
		relay: alertinboxtest.NewRelay(), log: &notesLog{}, now: time.Unix(notesStart, 0),
	}
	f.relay.SetSubscriptions([]push.Subscription{{Endpoint: notesEndpoint}})
	if err = st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: notesSession, Dir: "/work/notes", State: "idle", Kind: store.KindEngine},
	}, f.now); err != nil {
		t.Fatalf("ApplyEngine add session: %v", err)
	}
	if err = st.CreateDesign(ctx, store.Design{
		ID: notesDesign, Title: notesTitle, Conversation: notesSession, Created: f.now,
	}); err != nil {
		t.Fatalf("CreateDesign: %v", err)
	}
	f.inbox = alertinbox.New(alertinbox.Config{
		Host: notesHost, Registry: clientinboxtest.NewRegistry(), Queue: clientinboxtest.NewQueue(),
		Users: &clientinboxtest.Users{}, Store: st, Relay: f.relay, Pages: f.pages, Now: f.clock, After: notesNever,
		Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(f.inbox.Close)
	f.router = route.New(route.Config{
		Host: notesHost, Now: f.clock, After: notesNever, StoreAfter: notesNever,
		Desk:  notesDesk{},
		Log:   f.log,
		Inbox: holdingInbox{inbox: f.inbox},
	})
	t.Cleanup(f.router.Close)
	f.router.Attach(ctx, st)
	f.pass = designnotice.NewPass(designnotice.Config{Store: st, Router: f.router, Now: f.clock})
	f.notices = enginehost.NewPageNotices(inapp.NewHub(), f.router, f.inbox, f.clock)
	return f
}

// notesEndpoint is the push endpoint the fixture's relay is subscribed to, so each alert is pushed to it.
const notesEndpoint = "https://push.example/synthetic-notes"

// holdingInbox is the InboxSink of the fixture's Router: the fixture's alert inbox, with each raise's settled call not
// run. Once the inbox has settled an alert, the Router deletes the notice's row, and the design pass finds a notice by
// its row to end it when its cause goes. A phone that never reports its publish left the row stored, so the raise here
// does the same.
type holdingInbox struct {
	inbox *alertinbox.Inbox
}

// Raise raises a in the inbox, and drops settled, so the notice's row stays stored.
func (h holdingInbox) Raise(ctx context.Context, a alertinbox.Alert, _ func()) error {
	return h.inbox.Raise(ctx, a, func() {})
}

// SeenKey records that the owner saw the notices of key at at.
func (h holdingInbox) SeenKey(ctx context.Context, key notice.Key, at int64) {
	h.inbox.SeenKey(ctx, key, at)
}

// clock returns the fixture's fixed time.
func (f *notesFixture) clock() time.Time {
	return f.now
}

// once makes one pass and waits until the Router has routed what the pass gave it, and the inbox has published each
// push it started.
func (f *notesFixture) once() {
	f.t.Helper()
	f.pass.Once(f.t.Context())
	f.router.Wait()
	f.inbox.Wait()
}

// apply applies ops to the store in one engine write.
func (f *notesFixture) apply(ops ...store.EngineOp) {
	f.t.Helper()
	if err := f.store.ApplyEngine(f.t.Context(), ops, f.now); err != nil {
		f.t.Fatalf("ApplyEngine: %v", err)
	}
}

// ask asks the owner text as the design's next question, and logs the ask in the working conversation. It returns the
// question's seq.
func (f *notesFixture) ask(text string) int64 {
	f.t.Helper()
	ctx := f.t.Context()
	asked, err := f.store.AskDesignQuestion(ctx, store.DesignQuestion{
		Design: notesDesign, Text: text, Asker: "steerer", Asked: f.now,
	})
	if err != nil {
		f.t.Fatalf("AskDesignQuestion: %v", err)
	}
	if err = f.store.AppendDesignLog(ctx, store.DesignLogLine{
		Design: notesDesign, At: f.now.Unix(), Maker: store.LogMakerOwner, What: "asked",
		IDs: []string{fmt.Sprintf("Q%d", asked.Seq)}, Words: text,
	}); err != nil {
		f.t.Fatalf("AppendDesignLog asked Q%d: %v", asked.Seq, err)
	}
	return asked.Seq
}

// answer answers question seq of the design as the owner.
func (f *notesFixture) answer(seq int64) {
	f.t.Helper()
	if _, err := f.store.AnswerDesignQuestion(f.t.Context(), store.DesignQuestion{
		Design: notesDesign, Seq: seq, Answer: "Yes", Accepted: true,
		Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, Answerer: "owner", Answered: f.now,
	}); err != nil {
		f.t.Fatalf("AnswerDesignQuestion Q%d: %v", seq, err)
	}
}

// propose proposes contract id in the design, and logs the proposal as a tool call of the working conversation.
func (f *notesFixture) propose(id string) {
	f.t.Helper()
	if err := f.store.ProposeContractInDesign(f.t.Context(), notesDesign, id, store.ContractVersion{
		Repository: notesRepo, Title: "Contract " + id, Care: "serious", Body: "Synthetic words.",
		Words: "Synthetic words.", Writer: notesSession, At: f.now.Unix(),
	}); err != nil {
		f.t.Fatalf("ProposeContractInDesign %s: %v", id, err)
	}
	f.apply(store.EngineBlock{
		ID: notesSession, Kind: "tool_call", ToolUseID: "call-" + id, Name: "mcp__orrery__contract_propose",
		Input: fmt.Sprintf(`{"id":%q}`, id),
	})
}

// accept accepts contract id at its newest version.
func (f *notesFixture) accept(id string) {
	f.t.Helper()
	if err := f.store.AcceptContract(f.t.Context(), id, store.ContractChange{At: f.now.Unix()}); err != nil {
		f.t.Fatalf("AcceptContract %s: %v", id, err)
	}
}

// setAside sets contract id aside at its newest version.
func (f *notesFixture) setAside(id string) {
	f.t.Helper()
	if err := f.store.SetAsideContract(f.t.Context(), id, store.ContractChange{At: f.now.Unix()}); err != nil {
		f.t.Fatalf("SetAsideContract %s: %v", id, err)
	}
}

// proposeAccepted proposes contract id in the design and accepts it.
func (f *notesFixture) proposeAccepted(id string) {
	f.t.Helper()
	f.propose(id)
	f.accept(id)
}

// epic stores the epic of accepted contract id in phase. A contract that starts after a contract with no shipped epic
// has its epic stored held, whatever phase it names.
func (f *notesFixture) epic(id, phase string) {
	f.t.Helper()
	if err := f.store.CreateContractEpic(f.t.Context(), store.EpicRow{
		ID: id, Repository: notesRepo, Base: notesBase, Title: "Epic " + id, Phase: phase,
		Created: f.now, Changed: f.now,
	}, 1); err != nil {
		f.t.Fatalf("CreateContractEpic %s: %v", id, err)
	}
}

// releasedContract makes accepted contract id, whose epic is released.
func (f *notesFixture) releasedContract(id string) {
	f.t.Helper()
	f.proposeAccepted(id)
	f.epic(id, "released")
}

// heldEpic makes contract id, which starts after the accepted predecessor contract, an accepted contract whose epic is
// held with its held question asked.
func (f *notesFixture) heldEpic(id string) {
	f.t.Helper()
	f.proposeAccepted(id)
	if err := f.store.AddDesignEdge(f.t.Context(), notesDesign, id, notesPredecessor, "", f.now); err != nil {
		f.t.Fatalf("AddDesignEdge %s: %v", id, err)
	}
	f.epic(id, "accepted")
	question := "Start the epic, or close it?"
	if err := f.store.AskHeldEpic(f.t.Context(), id, store.HeldQuestion{}, question, f.now); err != nil {
		f.t.Fatalf("AskHeldEpic %s: %v", id, err)
	}
}

// startEpic starts held epic id.
func (f *notesFixture) startEpic(id string) {
	f.t.Helper()
	if err := f.store.StartHeldEpic(f.t.Context(), id, notesBase, "its predecessor shipped", f.now); err != nil {
		f.t.Fatalf("StartHeldEpic %s: %v", id, err)
	}
}

// closeEpic closes epic id as abandoned by the owner.
func (f *notesFixture) closeEpic(id string) {
	f.t.Helper()
	if _, err := f.store.CloseEpic(
		f.t.Context(), id, "abandoned", "", store.CloserOwner, store.Maker{By: store.MakerOwner}, f.now,
	); err != nil {
		f.t.Fatalf("CloseEpic %s: %v", id, err)
	}
}

// steelmanStep stores a steelman step of kind, ended with result as its kept return, as the stage stores one. Its
// design_steps row names the design.
func (f *notesFixture) steelmanStep(step, kind, result string) {
	f.t.Helper()
	f.apply(
		store.StepAdd{
			ID: step, Agent: "steelman-agent", Prompt: "steelman packet", Workspace: "/repo", ReadOnly: true,
			DoneValue: "done",
		},
		store.StepReturn{ID: step, Result: result},
		store.StepEnd{ID: step, End: "done", Status: "done", Reason: "returned"},
	)
	if err := f.store.AddDesignStep(f.t.Context(), store.DesignStep{
		Step: step, Design: notesDesign, Kind: kind, Subject: "steelman packet", Repository: "/repo",
		Revision: "abc1234", Created: f.now,
	}); err != nil {
		f.t.Fatalf("AddDesignStep %s: %v", step, err)
	}
}

// dispose adopts ledger item id of the design as the owner.
func (f *notesFixture) dispose(id string) {
	f.t.Helper()
	if err := f.store.AddDesignDisposition(f.t.Context(), store.DesignDisposition{
		Design: notesDesign, Item: id, Disposition: store.DispositionAdopted,
		Maker: store.StageMaker{Kind: store.StageMakerOwnerServe}, At: f.now,
	}); err != nil {
		f.t.Fatalf("AddDesignDisposition %s: %v", id, err)
	}
}

// seedAllFive gives the design the five things the design notices are raised for: an unanswered question, a discovery
// return that needs a decision, a proposed contract, a released epic and a held epic whose held question is asked.
func (f *notesFixture) seedAllFive() {
	f.t.Helper()
	f.ask(notesText)
	f.steelmanStep(notesDiscovery, store.StepDiscovery, notesReturn(f.t, "discovery", needsDecision,
		[]map[string]string{notesFinding("S1")}, nil))
	f.propose(notesProposed)
	f.releasedContract(notesReleased)
	f.proposeAccepted(notesPredecessor)
	f.heldEpic(notesHeld)
}

// routeOwnEpicNotice raises a notice about the epic key, as the planner's own epic notice is, and waits.
func (f *notesFixture) routeOwnEpicNotice(key notice.Key) {
	f.t.Helper()
	f.router.Notify(f.t.Context(), route.Notice{
		Key: key, State: "waiting",
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskstream.Notice{State: "waiting", Title: "Synthetic epic", Body: "needs you"}, nil
		},
	})
	f.router.Wait()
}

// eventSeq returns the seq of the event of kind in the working conversation whose payload holds text. It fails the test
// when no such event is stored.
func (f *notesFixture) eventSeq(kind, text string) int64 {
	f.t.Helper()
	history, err := store.NewReader(f.path).EngineHistory(f.t.Context(), notesSession, 0, 1000)
	if err != nil {
		f.t.Fatalf("EngineHistory: %v", err)
	}
	for _, event := range history.Events {
		if event.Kind == kind && strings.Contains(event.Payload, text) {
			return event.Seq
		}
	}
	f.t.Fatalf("no %s event holds %q", kind, text)
	return 0
}

// listed returns the notice history the engine's Notices service lists.
func (f *notesFixture) listed() []store.NoticeHistoryRow {
	f.t.Helper()
	rows, err := f.notices.List(f.t.Context())
	if err != nil {
		f.t.Fatalf("List: %v", err)
	}
	return rows
}

// requireShown fails the test unless the pages show exactly the notices under keys.
func (f *notesFixture) requireShown(keys ...notice.Key) {
	f.t.Helper()
	shown := f.pages.snapshot()
	for _, key := range keys {
		if _, ok := shown[key]; !ok {
			f.t.Fatalf("pages do not show %+v; they show %+v", key, shown)
		}
	}
	if len(shown) != len(keys) {
		f.t.Fatalf("pages show %d notices, want %d: %+v", len(shown), len(keys), shown)
	}
}

// openAlert returns the one open alert under key, and fails the test unless there is exactly one.
func (f *notesFixture) openAlert(key notice.Key) store.AlertRow {
	f.t.Helper()
	open, err := f.store.OpenAlerts(f.t.Context())
	if err != nil {
		f.t.Fatalf("OpenAlerts: %v", err)
	}
	var found []store.AlertRow
	for _, row := range open {
		if notice.Key(row.Key) == key {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		f.t.Fatalf("open alerts under %+v = %d, want 1", key, len(found))
	}
	return found[0]
}

// designKeyOf returns the design key a push or clear names, with its host left out.
func designKeyOf(c push.Clear) notice.Key {
	return notice.Key{
		Design: c.Design, DesignEpic: c.DesignEpic, DesignContract: c.DesignContract,
		DesignQuestion: c.DesignQuestion, DesignStep: c.DesignStep,
	}
}

// requireListed returns the one listed row under key, and fails the test unless there is exactly one.
func (f *notesFixture) requireListed(rows []store.NoticeHistoryRow, key notice.Key) store.NoticeHistoryRow {
	f.t.Helper()
	var found []store.NoticeHistoryRow
	for _, row := range rows {
		if notice.Key(row.Key) == key {
			found = append(found, row)
		}
	}
	if len(found) != 1 {
		f.t.Fatalf("listed notices under %+v = %d, want 1", key, len(found))
	}
	return found[0]
}

// notesFinding returns the discovery finding id, which concerns the synthetic contract.
func notesFinding(id string) map[string]string {
	return map[string]string{
		"id": id, "contract": "synthetic-contract", "impact": "impact of " + id, "evidence": "evidence of " + id,
		"change": "change " + id,
	}
}

// notesConcern returns the closure concern id, which concerns the synthetic contract.
func notesConcern(id string) map[string]string {
	return map[string]string{"id": id, "contract": "synthetic-contract", "text": "concern " + id}
}

// needsDecision is the verdict a steelman return gives when the owner must decide.
const needsDecision = "NEEDS_DECISION"

// notesReturn returns the JSON text of a steelman return of pass with verdict and the findings and concerns given.
func notesReturn(t *testing.T, pass, verdict string, findings, concerns []map[string]string) string {
	t.Helper()
	fields := map[string]any{
		"status": "done", "pass": pass, "verdict": verdict, "evidence_and_coverage": "synthetic evidence",
	}
	if findings != nil {
		fields["findings"] = findings
	}
	if concerns != nil {
		fields["concerns"] = concerns
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("encode steelman return: %v", err)
	}
	return string(raw)
}

// notesQuestionKey, notesStepKey, notesContractKey and notesEpicKey are the keys of the design notices about question
// seq, step, contract and epic of the design.
func notesQuestionKey(seq int64) notice.Key {
	return notice.Key{Design: notesDesign, DesignQuestion: fmt.Sprintf("Q%d", seq)}
}

func notesStepKey(step string) notice.Key {
	return notice.Key{Design: notesDesign, DesignStep: step}
}

func notesContractKey(contract string) notice.Key {
	return notice.Key{Design: notesDesign, DesignContract: contract}
}

func notesEpicKey(epic string) notice.Key {
	return notice.Key{Design: notesDesign, DesignEpic: epic}
}

// TestDesignNoticesEachEventRaisesOneNoticeInItsState checks that each of the five events raises one notice under its own
// design key, in its state: the question, the steelman return, the proposed contract and the held epic wait for the
// owner, and the released epic is done and quiet. A second pass raises none of them again.
func TestDesignNoticesEachEventRaisesOneNoticeInItsState(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.seedAllFive()

	f.once()
	f.once()

	want := []struct {
		key   notice.Key
		state string
	}{
		{notesQuestionKey(1), "waiting"},
		{notesStepKey(notesDiscovery), "waiting"},
		{notesContractKey(notesProposed), "waiting"},
		{notesEpicKey(notesReleased), "done"},
		{notesEpicKey(notesHeld), "waiting"},
	}
	rows := f.listed()
	if len(rows) != len(want) {
		t.Fatalf("listed notices = %d, want %d: one for each event", len(rows), len(want))
	}
	for _, w := range want {
		if got := f.requireListed(rows, w.key).State; got != w.state {
			t.Fatalf("state under %+v = %q, want %q", w.key, got, w.state)
		}
	}
	f.requireShown(notesQuestionKey(1), notesStepKey(notesDiscovery), notesContractKey(notesProposed),
		notesEpicKey(notesHeld))
	if released := f.openAlert(notesEpicKey(notesReleased)); !released.Quiet || released.State != "done" {
		t.Fatalf("release alert = %+v, want done and quiet", released)
	}
	if waiting := f.openAlert(notesQuestionKey(1)); waiting.Quiet {
		t.Fatalf("question alert = %+v, want not quiet", waiting)
	}
}

// TestDesignNoticesTwoQuestionsAndReleaseShowTogether checks that two open questions on one design show together, and
// that the release on it is an open quiet alert, which the pages do not show. Answering one question clears its notice
// and leaves the other question's notice and the release's alert open.
func TestDesignNoticesTwoQuestionsAndReleaseShowTogether(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	first := f.ask(notesText)
	second := f.ask(notesOther)
	f.releasedContract(notesReleased)

	f.once()
	f.requireShown(notesQuestionKey(first), notesQuestionKey(second))
	if released := f.openAlert(notesEpicKey(notesReleased)); !released.Quiet {
		t.Fatalf("release alert = %+v, want quiet", released)
	}

	f.answer(first)
	f.once()
	f.requireShown(notesQuestionKey(second))
	if released := f.openAlert(notesEpicKey(notesReleased)); !released.Quiet {
		t.Fatalf("release alert after the answer = %+v, want quiet", released)
	}
}

// TestDesignNoticesSteelmanClearsWhenNoFindingIsOpen checks that the steelman notice of a discovery return and of a
// closure return that need a decision each show while an item of their return is open, and clear once none is open,
// and that a cleared notice is not raised again.
func TestDesignNoticesSteelmanClearsWhenNoFindingIsOpen(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.steelmanStep(notesDiscovery, store.StepDiscovery, notesReturn(t, "discovery", needsDecision,
		[]map[string]string{notesFinding("S1"), notesFinding("S2")}, nil))
	f.steelmanStep(notesClosure, store.StepClosure, notesReturn(t, "closure", needsDecision,
		nil, []map[string]string{notesConcern("C1")}))

	f.once()
	f.requireShown(notesStepKey(notesDiscovery), notesStepKey(notesClosure))

	f.dispose("S1")
	f.once()
	f.requireShown(notesStepKey(notesDiscovery), notesStepKey(notesClosure))

	f.dispose("S2")
	f.once()
	f.requireShown(notesStepKey(notesClosure))

	f.dispose("C1")
	f.once()
	f.requireShown()

	f.once()
	f.requireShown()
	if got := len(f.listed()); got != 2 {
		t.Fatalf("listed notices = %d, want 2: each steelman notice raised once", got)
	}
}

// TestDesignNoticesSteelmanRaisesOnlyForNeedsDecision checks that a counted steelman return whose verdict is not
// NEEDS_DECISION raises no notice, though it holds an open item.
func TestDesignNoticesSteelmanRaisesOnlyForNeedsDecision(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.steelmanStep(notesDiscovery, store.StepDiscovery, notesReturn(t, "discovery", "REVISE",
		[]map[string]string{notesFinding("S1")}, nil))

	f.once()
	f.requireShown()
	if got := len(f.listed()); got != 0 {
		t.Fatalf("listed notices = %d, want 0: a REVISE return asks the owner no decision", got)
	}
}

// TestDesignNoticesProposedContractClearsWhenAcceptedOrSetAside checks that a proposed contract shows as waiting until it
// is accepted or set aside, and that each clears once it is.
func TestDesignNoticesProposedContractClearsWhenAcceptedOrSetAside(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.propose(notesAccept)
	f.propose(notesSetAside)

	f.once()
	f.requireShown(notesContractKey(notesAccept), notesContractKey(notesSetAside))

	f.accept(notesAccept)
	f.setAside(notesSetAside)
	f.once()
	f.requireShown()
}

// TestDesignNoticesCannotStartClearsWhenEpicStartsOrIsClosed checks that a held epic whose held question is open shows as
// unable to start, and that its notice clears when the epic starts and when it is closed.
func TestDesignNoticesCannotStartClearsWhenEpicStartsOrIsClosed(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.proposeAccepted(notesPredecessor)
	f.heldEpic(notesStarts)
	f.heldEpic(notesCloses)

	f.once()
	f.requireShown(notesEpicKey(notesStarts), notesEpicKey(notesCloses))

	f.startEpic(notesStarts)
	f.closeEpic(notesCloses)
	f.once()
	f.requireShown()
}

// TestDesignNoticesListServesDesignPartAndAskingMessage checks that the Notices service lists each design notice under
// its design key, with the design's part of it, and that the question and the proposed contract carry the message that
// asks them, while the other notices carry none.
func TestDesignNoticesListServesDesignPartAndAskingMessage(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.seedAllFive()
	f.once()

	asked := f.eventSeq(store.EventEngineDesign, "Q1")
	proposed := f.eventSeq(store.EventEngineBlock, notesProposed)
	rows := f.listed()
	want := []struct {
		key     notice.Key
		message int64
	}{
		{notesQuestionKey(1), asked},
		{notesStepKey(notesDiscovery), 0},
		{notesContractKey(notesProposed), proposed},
		{notesEpicKey(notesReleased), 0},
		{notesEpicKey(notesHeld), 0},
	}
	for _, w := range want {
		if got := f.requireListed(rows, w.key).Message; got != w.message {
			t.Fatalf("message under %+v = %d, want %d", w.key, got, w.message)
		}
	}
}

// TestDesignNoticesKeysSetNoEngineFieldAndClearOnSeen checks that a design notice's key sets only its design and one
// design part, so no pane, session, epic or alert field, that no line the Router writes names one of those fields, and
// that the inbox's relay is sent a clear of each of the five design notices the owner sees.
func TestDesignNoticesKeysSetNoEngineFieldAndClearOnSeen(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.seedAllFive()
	f.once()

	rows := f.listed()
	if len(rows) != 5 {
		t.Fatalf("listed notices = %d, want 5", len(rows))
	}
	for _, row := range rows {
		key := notice.Key(row.Key)
		engine := notice.Key{
			Host: key.Host, Pane: key.Pane, Session: key.Session, Epic: key.Epic, Alert: key.Alert,
		}
		if engine != (notice.Key{}) {
			t.Fatalf("listed key %+v sets an engine field, want only its design and one design part", key)
		}
		if key.Design != notesDesign {
			t.Fatalf("listed key %+v names design %q, want %q", key, key.Design, notesDesign)
		}
	}
	f.log.mu.Lock()
	for _, line := range f.log.lines {
		if line.Pane != "" || line.Session != "" || line.Epic != "" {
			f.log.mu.Unlock()
			t.Fatalf("line %+v names a pane, session or epic, want none for a design notice", line)
		}
	}
	f.log.mu.Unlock()
	for _, row := range rows {
		f.router.Seen(t.Context(), notice.Key(row.Key), f.now.Unix())
	}
	clears := f.relay.Clears()
	if len(clears) != len(rows) {
		t.Fatalf("clears sent = %+v, want a clear for each of the %d design notices", clears, len(rows))
	}
	for _, row := range rows {
		if !slices.ContainsFunc(clears, func(c alertinboxtest.ClearAttempt) bool {
			return designKeyOf(c.Clear) == notice.Key(row.Key)
		}) {
			t.Fatalf("clears sent = %+v, want the clear of %+v", clears, row.Key)
		}
	}
}

// TestDesignNoticesClearLeavesTheEpicsOwnNotice checks that the design notice of a held epic that cannot start clears
// when the epic starts, and that the epic's own notice, keyed by the epic alone, is left showing. The relay is sent the
// clear of the design notice alone.
func TestDesignNoticesClearLeavesTheEpicsOwnNotice(t *testing.T) {
	t.Parallel()
	f := newNotesFixture(t)
	f.proposeAccepted(notesPredecessor)
	f.heldEpic(notesStarts)
	f.once()

	own := notice.Key{Epic: notesStarts}
	f.routeOwnEpicNotice(own)
	f.requireShown(notesEpicKey(notesStarts), own)

	f.startEpic(notesStarts)
	f.once()
	f.requireShown(own)
	clears := f.relay.Clears()
	if len(clears) != 1 || designKeyOf(clears[0].Clear) != notesEpicKey(notesStarts) {
		t.Fatalf("clears sent = %+v, want the one clear of the design notice %+v and not the epic's own",
			clears, notesEpicKey(notesStarts))
	}
}

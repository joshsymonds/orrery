package designnotice_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/designnotice"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// The design the pass tests are about, and the instant they start at.
const (
	designID    = "synthetic-design"
	designTitle = "Synthetic design"
	fixtureTime = int64(1700000000)
)

// fakeStore is an in-memory designnotice.Store: the designs, questions and held epics the test sets, the notice rows the
// fake router writes, and the told marks the pass makes.
type fakeStore struct {
	designs     []store.DesignRecord
	held        []store.HeldEpic
	questions   map[string][]store.DesignQuestion
	rows        []store.NoticeRow
	told        []store.DesignNoticeKey
	questionMsg map[int64]int64
	contractMsg map[string]int64
	designsErr  error
	messageErr  error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		questions:   make(map[string][]store.DesignQuestion),
		questionMsg: make(map[int64]int64),
		contractMsg: make(map[string]int64),
	}
}

func (s *fakeStore) Designs(context.Context) ([]store.DesignRecord, error) {
	return s.designs, s.designsErr
}

func (s *fakeStore) HeldEpics(context.Context) ([]store.HeldEpic, error) {
	return s.held, nil
}

func (s *fakeStore) DesignQuestions(_ context.Context, design string) ([]store.DesignQuestion, error) {
	return s.questions[design], nil
}

func (s *fakeStore) Notices(context.Context) ([]store.NoticeRow, error) {
	return append([]store.NoticeRow(nil), s.rows...), nil
}

func (s *fakeStore) DesignNoticesTold(context.Context) ([]store.DesignNoticeKey, error) {
	return append([]store.DesignNoticeKey(nil), s.told...), nil
}

func (s *fakeStore) MarkDesignNoticeTold(_ context.Context, key store.DesignNoticeKey, _ time.Time) error {
	for _, told := range s.told {
		if told == key {
			return nil
		}
	}
	s.told = append(s.told, key)
	return nil
}

func (s *fakeStore) DesignQuestionMessage(_ context.Context, _ string, seq int64) (int64, error) {
	return s.questionMsg[seq], s.messageErr
}

func (s *fakeStore) DesignContractMessage(_ context.Context, _, contract string) (int64, error) {
	return s.contractMsg[contract], s.messageErr
}

// dropRow removes the stored row of key, as the router does when it ends the notice at key.
func (s *fakeStore) dropRow(key notice.Key) {
	kept := s.rows[:0]
	for _, row := range s.rows {
		if keyOfRow(row) != key {
			kept = append(kept, row)
		}
	}
	s.rows = kept
}

// fakeRouter records what the pass routes and ends. Like the router, it stores a row for each notice that has a source,
// replacing the row of the key it routes under, and it deletes a key's row when the key's notice ends.
type fakeRouter struct {
	store    *fakeStore
	notified []route.Notice
	changed  []notice.Key
	seen     []notice.Key
}

func (r *fakeRouter) Notify(_ context.Context, n route.Notice) {
	r.notified = append(r.notified, n)
	if n.Source.Kind == "" {
		return
	}
	r.store.dropRow(n.Key)
	r.store.rows = append(r.store.rows, store.NoticeRow{
		ID: int64(len(r.notified)), State: n.State, SourceKind: n.Source.Kind, Source: n.Source.Data,
		Design: n.Key.Design, DesignEpic: n.Key.DesignEpic, DesignContract: n.Key.DesignContract,
		DesignQuestion: n.Key.DesignQuestion, DesignStep: n.Key.DesignStep,
	})
}

func (r *fakeRouter) Changed(key notice.Key) {
	r.changed = append(r.changed, key)
	r.store.dropRow(key)
}

func (r *fakeRouter) Seen(_ context.Context, key notice.Key, _ int64) {
	r.seen = append(r.seen, key)
	r.store.dropRow(key)
}

// fixture is a pass over a fake store and router, with a clock the test moves.
type fixture struct {
	store  *fakeStore
	router *fakeRouter
	pass   *designnotice.Pass
	now    time.Time
}

func newFixture() *fixture {
	f := &fixture{store: newFakeStore(), now: time.Unix(fixtureTime, 0)}
	f.router = &fakeRouter{store: f.store}
	f.pass = designnotice.NewPass(designnotice.Config{
		Store: f.store, Router: f.router, Now: func() time.Time { return f.now },
	})
	return f
}

// setDesign makes the design designID hold contracts, titled designTitle.
func (f *fixture) setDesign(contracts ...store.DesignContract) {
	f.store.designs = []store.DesignRecord{{
		Design:    store.Design{ID: designID, Title: designTitle},
		Contracts: contracts,
	}}
}

// firstQuestion returns the unanswered question Q1 of the design, asking whether to keep the scout.
func firstQuestion() store.DesignQuestion {
	return store.DesignQuestion{Design: designID, Seq: 1, Text: "Keep the scout?"}
}

// notifiedKey returns the one notice the router was given under key, and fails the test unless there is exactly one.
func notifiedKey(t *testing.T, f *fixture, key notice.Key) route.Notice {
	t.Helper()
	var found []route.Notice
	for _, n := range f.router.notified {
		if n.Key == key {
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		t.Fatalf("notices routed under %+v = %d, want 1 (all: %d)", key, len(found), len(f.router.notified))
	}
	return found[0]
}

// deskOf returns the desk notice n builds.
func deskOf(t *testing.T, n route.Notice) deskstream.Notice {
	t.Helper()
	desk, err := n.Desk(t.Context())
	if err != nil {
		t.Fatalf("Desk: %v", err)
	}
	return desk
}

// questionKey is the key of the notice about question Q<seq> of the design.
func questionKey(seq string) notice.Key {
	return notice.Key{Design: designID, DesignQuestion: seq}
}

// TestDesignNoticePassRaisesQuestionUnderDesignKey checks that an unanswered question routes under its design key as a
// waiting notice whose desk notice names the design and the question, links its asking message, and is pushed with its
// title, body and block, as an epic's notice is.
func TestDesignNoticePassRaisesQuestionUnderDesignKey(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}
	f.store.questionMsg[1] = 42

	f.pass.Once(t.Context())

	n := notifiedKey(t, f, questionKey("Q1"))
	if n.State != "waiting" {
		t.Fatalf("state = %q, want waiting", n.State)
	}
	if n.Push == nil {
		t.Fatal("a design notice has no push, want one: the phone is pushed each design notice")
	}
	pushed, err := n.Push(t.Context())
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	wantPush := push.Notification{
		Project: "Synthetic design · Q1", State: protocol.StateWaiting, Summary: "Keep the scout?",
		Block: "question", BlockRef: "Q1",
	}
	if !reflect.DeepEqual(pushed, wantPush) {
		t.Fatalf("push = %+v, want %+v", pushed, wantPush)
	}
	if n.Source.Kind != designnotice.SourceKind {
		t.Fatalf("source kind = %q, want %q", n.Source.Kind, designnotice.SourceKind)
	}
	want := deskstream.Notice{
		State: "waiting", Title: "Synthetic design · Q1", Body: "Keep the scout?", Block: "question", BlockRef: "Q1",
		Message: 42,
	}
	if got := deskOf(t, n); got != want {
		t.Fatalf("desk notice = %+v, want %+v", got, want)
	}
}

// TestDesignNoticePassRoutesEachNoticeOnce checks that a notice raised once is not raised again by a later pass while
// it is pending, nor after it has been seen and ended, since its told mark stays.
func TestDesignNoticePassRoutesEachNoticeOnce(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}

	f.pass.Once(t.Context())
	f.pass.Once(t.Context())
	f.router.Seen(t.Context(), questionKey("Q1"), f.now.Unix())
	f.pass.Once(t.Context())

	if got := len(f.router.notified); got != 1 {
		t.Fatalf("notices routed = %d, want 1", got)
	}
	if got := len(f.store.told); got != 1 {
		t.Fatalf("told marks = %d, want 1", got)
	}
}

// TestDesignNoticePassRaisesProposedContractWithItsMessage checks that a proposed contract routes under its design key
// as a waiting notice naming the contract, and that its desk notice links the message that wrote it.
func TestDesignNoticePassRaisesProposedContractWithItsMessage(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign(store.DesignContract{ID: "contract-one", Title: "Contract one", State: store.ContractProposed})
	f.store.contractMsg["contract-one"] = 7

	f.pass.Once(t.Context())

	key := notice.Key{Design: designID, DesignContract: "contract-one"}
	n := notifiedKey(t, f, key)
	want := deskstream.Notice{
		State: "waiting", Title: "Contract one",
		Body:    "proposed, waiting for you to accept or set it aside",
		Message: 7,
	}
	if got := deskOf(t, n); got != want {
		t.Fatalf("desk notice = %+v, want %+v", got, want)
	}
}

// TestDesignNoticePassQuietReleaseIsNotEndedByItsCause checks that a shipped epic routes once under its design key as a
// quiet done notice, and that no change to its design ends it: only the owner's seeing it does.
func TestDesignNoticePassQuietReleaseIsNotEndedByItsCause(t *testing.T) {
	t.Parallel()
	f := newFixture()
	shipped := store.DesignContract{
		ID: "contract-two", Title: "Contract two", State: "accepted", Epic: "epic-two", EpicPhase: "released",
	}
	f.setDesign(shipped)

	f.pass.Once(t.Context())
	f.setDesign()
	f.pass.Once(t.Context())

	key := notice.Key{Design: designID, DesignEpic: "epic-two"}
	n := notifiedKey(t, f, key)
	if n.State != "done" {
		t.Fatalf("state = %q, want done", n.State)
	}
	if desk := deskOf(t, n); !desk.Quiet || desk.Body != "epic released" {
		t.Fatalf("desk notice = %+v, want quiet with body %q", desk, "epic released")
	}
	if len(f.router.changed) != 0 || len(f.router.seen) != 0 {
		t.Fatalf("changed %v and seen %v, want neither: a release ends only when seen", f.router.changed, f.router.seen)
	}
}

// TestDesignNoticePassRaisesHeldEpicThatCannotStart checks that a held epic whose held question is open routes under
// its design key as a waiting notice saying it cannot start, and that a held epic with no question routes none.
func TestDesignNoticePassRaisesHeldEpicThatCannotStart(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign(
		store.DesignContract{ID: "contract-two", Title: "Contract two", State: "accepted", Epic: "epic-two",
			EpicPhase: "held"},
		store.DesignContract{ID: "contract-three", Title: "Contract three", State: "accepted", Epic: "epic-three",
			EpicPhase: "held"},
	)
	f.store.held = []store.HeldEpic{
		{ID: "epic-two", Question: store.HeldQuestion{Seq: 5, State: store.QuestionOpen}},
		{ID: "epic-three"},
	}

	f.pass.Once(t.Context())

	n := notifiedKey(t, f, notice.Key{Design: designID, DesignEpic: "epic-two"})
	want := deskstream.Notice{State: "waiting", Title: "Contract two cannot start", Body: "held question Q5 is open"}
	if got := deskOf(t, n); got != want {
		t.Fatalf("desk notice = %+v, want %+v", got, want)
	}
	if got := len(f.router.notified); got != 1 {
		t.Fatalf("notices routed = %d, want 1: epic-three has no question", got)
	}
}

// TestDesignNoticePassReleaseAfterHeldNoticeIsRaised checks that the release of an epic whose held notice ended is still
// raised: the held notice ends once the epic starts, and the release routes under the same key as its own notice.
func TestDesignNoticePassReleaseAfterHeldNoticeIsRaised(t *testing.T) {
	t.Parallel()
	f := newFixture()
	held := store.DesignContract{
		ID: "contract-two", Title: "Contract two", State: "accepted", Epic: "epic-two", EpicPhase: "held",
	}
	f.setDesign(held)
	f.store.held = []store.HeldEpic{{ID: "epic-two", Question: store.HeldQuestion{Seq: 5, State: store.QuestionOpen}}}
	f.pass.Once(t.Context())

	started := held
	started.EpicPhase = "accepted"
	f.setDesign(started)
	f.store.held = nil
	f.pass.Once(t.Context())

	released := started
	released.EpicPhase = "released"
	f.setDesign(released)
	f.pass.Once(t.Context())

	key := notice.Key{Design: designID, DesignEpic: "epic-two"}
	if !reflect.DeepEqual(f.router.changed, []notice.Key{key}) {
		t.Fatalf("changed = %v, want the held notice ended once", f.router.changed)
	}
	var routed []route.Notice
	for _, n := range f.router.notified {
		if n.Key == key {
			routed = append(routed, n)
		}
	}
	if len(routed) != 2 {
		t.Fatalf("notices under the epic's key = %d, want the held notice and the release", len(routed))
	}
	if routed[1].State != "done" || !deskOf(t, routed[1]).Quiet {
		t.Fatalf("second notice = state %q, want the quiet done release", routed[1].State)
	}
}

// TestDesignNoticePassEndsAnsweredQuestionWithChanged checks that a pending question notice ends with Changed and Seen
// once the question is answered, and that the question is not raised again.
func TestDesignNoticePassEndsAnsweredQuestionWithChanged(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}
	f.pass.Once(t.Context())

	answered := firstQuestion()
	answered.Answered = f.now
	f.store.questions[designID] = []store.DesignQuestion{answered}
	f.pass.Once(t.Context())

	key := questionKey("Q1")
	if !reflect.DeepEqual(f.router.changed, []notice.Key{key}) || !reflect.DeepEqual(f.router.seen, []notice.Key{key}) {
		t.Fatalf("changed %v and seen %v, want the question ended", f.router.changed, f.router.seen)
	}
	if got := len(f.router.notified); got != 1 {
		t.Fatalf("notices routed = %d, want 1", got)
	}
}

// TestDesignNoticePassEndsRestoredNoticeWhoseCauseIsGone checks that a notice stored before a restart is ended when its
// cause is gone, and kept while its cause holds. A stored notice that is not a design notice is left alone.
func TestDesignNoticePassEndsRestoredNoticeWhoseCauseIsGone(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}
	f.store.rows = []store.NoticeRow{
		designRow(1, "Q1", `{"kind":"question","title":"Synthetic design · Q1","body":"Keep the scout?"}`),
		designRow(2, "Q2", `{"kind":"question","title":"Synthetic design · Q2","body":"Old?"}`),
		{ID: 3, Pane: "pane-one", SourceKind: "session", Source: []byte(`{}`), State: "waiting"},
	}
	f.store.told = []store.DesignNoticeKey{
		{Design: designID, DesignQuestion: "Q1"},
		{Design: designID, DesignQuestion: "Q2"},
	}

	f.pass.Once(t.Context())

	if !reflect.DeepEqual(f.router.changed, []notice.Key{questionKey("Q2")}) {
		t.Fatalf("changed = %v, want only the question whose cause is gone", f.router.changed)
	}
	if len(f.router.notified) != 0 {
		t.Fatalf("notices routed = %d, want none: both were told", len(f.router.notified))
	}
}

// TestDesignNoticePassMarksToldNoticeStoredBeforeTheMark checks that a notice stored before a restart, whose told mark
// was lost, is marked told and not routed again.
func TestDesignNoticePassMarksToldNoticeStoredBeforeTheMark(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}
	f.store.rows = []store.NoticeRow{
		designRow(1, "Q1", `{"kind":"question","title":"Synthetic design · Q1","body":"Keep the scout?"}`),
	}

	f.pass.Once(t.Context())

	if len(f.router.notified) != 0 {
		t.Fatalf("notices routed = %d, want none: the stored notice is pending", len(f.router.notified))
	}
	want := []store.DesignNoticeKey{{Design: designID, DesignQuestion: "Q1"}}
	if !reflect.DeepEqual(f.store.told, want) {
		t.Fatalf("told = %v, want %v", f.store.told, want)
	}
}

// TestDesignNoticePassReadFailureEndsAndRaisesNothing checks that a pass whose designs cannot be read ends no stored
// notice and raises none, since it cannot tell which causes hold.
func TestDesignNoticePassReadFailureEndsAndRaisesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.store.designsErr = errors.New("store is busy")
	f.store.rows = []store.NoticeRow{
		designRow(1, "Q2", `{"kind":"question","title":"Synthetic design · Q2","body":"Old?"}`),
	}

	f.pass.Once(t.Context())

	if len(f.router.notified)+len(f.router.changed)+len(f.router.seen)+len(f.store.told) != 0 {
		t.Fatalf("notified %d, changed %v, seen %v, told %v: want nothing",
			len(f.router.notified), f.router.changed, f.router.seen, f.store.told)
	}
}

// TestDesignNoticePassMessageFailureRoutesWithoutLink checks that a notice whose message cannot be read still routes,
// with message 0, and is told.
func TestDesignNoticePassMessageFailureRoutesWithoutLink(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign()
	f.store.questions[designID] = []store.DesignQuestion{firstQuestion()}
	f.store.questionMsg[1] = 42
	f.store.messageErr = errors.New("events are unreadable")

	f.pass.Once(t.Context())

	n := notifiedKey(t, f, questionKey("Q1"))
	if got := deskOf(t, n).Message; got != 0 {
		t.Fatalf("message = %d, want 0 when the message cannot be read", got)
	}
	if len(f.store.told) != 1 {
		t.Fatalf("told marks = %d, want 1", len(f.store.told))
	}
}

// TestDesignNoticePassRestoreRebuildsTheRoutedDesk checks that RestoreNotice rebuilds from a routed notice's source
// data the desk notice the notice routed with, so a restart shows what the owner was shown.
func TestDesignNoticePassRestoreRebuildsTheRoutedDesk(t *testing.T) {
	t.Parallel()
	f := newFixture()
	f.setDesign(store.DesignContract{ID: "contract-one", Title: "Contract one", State: store.ContractProposed})
	f.store.contractMsg["contract-one"] = 7
	f.pass.Once(t.Context())

	key := notice.Key{Design: designID, DesignContract: "contract-one"}
	routed := notifiedKey(t, f, key)
	restored, err := designnotice.RestoreNotice(t.Context(), routed.Source.Data, fixtureTime)
	if err != nil {
		t.Fatalf("RestoreNotice: %v", err)
	}
	if got, want := deskOf(t, restored), deskOf(t, routed); got != want {
		t.Fatalf("restored desk notice = %+v, want the routed %+v", got, want)
	}
}

// TestDesignNoticePassRestoreRejectsBadData checks that RestoreNotice fails on data that is not a design notice.
func TestDesignNoticePassRestoreRejectsBadData(t *testing.T) {
	t.Parallel()
	if _, err := designnotice.RestoreNotice(t.Context(), []byte("not json"), fixtureTime); err == nil {
		t.Fatal("RestoreNotice of bad data: want an error")
	}
}

// designRow returns a stored design notice row with id, about the question ref of the design, whose source data is data.
func designRow(id int64, ref, data string) store.NoticeRow {
	return store.NoticeRow{
		ID: id, State: "waiting", SourceKind: designnotice.SourceKind, Source: []byte(data),
		Design: designID, DesignQuestion: ref,
	}
}

// keyOfRow returns the notice key a stored row routes under.
func keyOfRow(row store.NoticeRow) notice.Key {
	return notice.Key{
		Host: row.Host, Pane: row.Pane, Session: row.Session, Epic: row.Epic,
		Design: row.Design, DesignEpic: row.DesignEpic, DesignContract: row.DesignContract,
		DesignQuestion: row.DesignQuestion, DesignStep: row.DesignStep,
	}
}

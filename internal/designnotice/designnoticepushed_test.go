package designnotice_test

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/designnotice"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// recordingSender is the sender under the notice layer. It keeps each push and each clear the notice layer publishes.
type recordingSender struct {
	mu     sync.Mutex
	pushes []push.Notification
	clears []push.Clear
}

func (s *recordingSender) Publish(_ context.Context, note push.Notification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushes = append(s.pushes, note)
	return nil
}

func (s *recordingSender) PublishClear(_ context.Context, cleared push.Clear) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clears = append(s.clears, cleared)
	return nil
}

// published returns copies of the pushes and the clears published so far.
func (s *recordingSender) published() ([]push.Notification, []push.Clear) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.pushes), slices.Clone(s.clears)
}

// fakeTimers stands in for the timers a Router arms. Each wait stays armed until a test fires it or stops it, so no test
// waits on the wall clock.
type fakeTimers struct {
	mu    sync.Mutex
	waits []*armedWait
}

// armedWait is a wait the Router armed: its duration, what runs when it fires, and whether it is over, by firing or by
// being stopped.
type armedWait struct {
	d    time.Duration
	run  func()
	over bool
}

// After arms a wait of d that runs f when fired. The stop it returns ends the wait, and reports whether it did.
func (c *fakeTimers) After(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := &armedWait{d: d, run: f}
	c.waits = append(c.waits, w)
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		stopped := !w.over
		w.over = true
		return stopped
	}
}

// fire runs the one armed wait of duration d. It fails the test unless exactly one such wait is armed.
func (c *fakeTimers) fire(t *testing.T, d time.Duration) {
	t.Helper()
	c.mu.Lock()
	var due []*armedWait
	for _, w := range c.waits {
		if !w.over && w.d == d {
			due = append(due, w)
		}
	}
	if len(due) != 1 {
		c.mu.Unlock()
		t.Fatalf("armed waits of %v = %d, want 1", d, len(due))
	}
	due[0].over = true
	run := due[0].run
	c.mu.Unlock()
	run()
}

// pushRig is the design notice fixture whose router pushes to the phone through the notice layer, which publishes to a
// recording sender. Its router waits on fakeTimers, and reads the desk it was given.
type pushRig struct {
	*notesFixture
	desk   notesDesk
	sender *recordingSender
	layer  *notice.Notices
	timers *fakeTimers
}

// deskAway is the desk the owner was last at three minutes before the rig's instant: past the desk window, so the owner
// is away.
func deskAway() notesDesk {
	return notesDesk{at: time.Unix(notesStart, 0).Add(-3 * time.Minute)}
}

// deskAtHand is the desk the owner is at now.
func deskAtHand() notesDesk {
	return notesDesk{at: time.Unix(notesStart, 0)}
}

// newPushRig returns a rig over an empty store that holds the session of the design's working conversation and the design
// itself, with a router that reads desk.
func newPushRig(t *testing.T, desk notesDesk) *pushRig {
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
		phone: &notesPhone{}, log: &notesLog{}, now: time.Unix(notesStart, 0),
	}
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
	rig := &pushRig{notesFixture: f, desk: desk, sender: &recordingSender{}, timers: &fakeTimers{}}
	rig.layer = notice.New(notesHost, rig.sender, f.clock, slog.New(slog.DiscardHandler))
	rig.layer.Attach(ctx, nil)
	rig.wire()
	t.Cleanup(func() { rig.router.Close() })
	return rig
}

// wire makes the router and the pass the tests drive over the rig's store. The router reads the rig's desk, pushes
// through the notice layer, waits on the fake timers, and restores the notices the store holds.
func (r *pushRig) wire() {
	r.router = route.New(route.Config{
		Host:       notesHost,
		Now:        r.clock,
		After:      r.timers.After,
		StoreAfter: notesNever,
		Desk:       r.desk,
		Phone:      r.layer,
		Subscribed: func() (bool, error) { return true, nil },
		Log:        r.log,
		Pages:      r.pages,
		Rebuild:    map[string]route.Rebuild{designnotice.SourceKind: designnotice.RestoreNotice},
	})
	r.router.Attach(r.t.Context(), r.store)
	r.pass = designnotice.NewPass(designnotice.Config{Store: r.store, Router: r.router, Now: r.clock})
}

// restart stops the router as a shutdown does, and wires a new one over the same store, which restores the notices the
// old one left stored.
func (r *pushRig) restart() {
	r.router.Close()
	r.wire()
}

// once makes one pass, then waits until the router and the notice layer have done what the pass gave them.
func (r *pushRig) once() {
	r.t.Helper()
	r.pass.Once(r.t.Context())
	r.settle()
}

// settle waits until the router has routed and the notice layer has sent what it was given.
func (r *pushRig) settle() {
	r.router.Wait()
	r.layer.Wait()
}

// logged returns a copy of the lines the notice log holds.
func (r *pushRig) logged() []route.Line {
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	return slices.Clone(r.log.lines)
}

// heldQuestionSeq returns the seq of the open held question of the held epic notesHeld.
func (r *pushRig) heldQuestionSeq(t *testing.T) int64 {
	t.Helper()
	held, err := r.store.HeldEpics(t.Context())
	if err != nil {
		t.Fatalf("HeldEpics: %v", err)
	}
	for _, epic := range held {
		if epic.ID == notesHeld {
			return epic.Question.Seq
		}
	}
	t.Fatalf("no held epic %s", notesHeld)
	return 0
}

// questionNote is the push of the question notesText, which the design asks first: Q1.
func questionNote() push.Notification {
	return push.Notification{
		Time: notesStart, Host: notesHost, Project: notesTitle + " · Q1", State: protocol.StateWaiting,
		Summary: notesText, Block: "question", BlockRef: "Q1", Design: notesDesign, DesignQuestion: "Q1",
	}
}

// releasedNote is the push of the released epic notesReleased: done, and silent.
func releasedNote() push.Notification {
	return push.Notification{
		Time: notesStart, Host: notesHost, Project: "Contract " + notesReleased, State: protocol.StateDone,
		Summary: "epic released", Silent: true, Design: notesDesign, DesignEpic: notesReleased,
	}
}

// requirePushes fails the test unless got holds exactly the pushes want names, in any order.
func requirePushes(t *testing.T, got, want []push.Notification) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("pushes = %d, want %d: %+v", len(got), len(want), got)
	}
	left := slices.Clone(got)
	for _, w := range want {
		i := slices.IndexFunc(left, func(n push.Notification) bool { return reflect.DeepEqual(n, w) })
		if i < 0 {
			t.Fatalf("no push %+v among %+v", w, got)
		}
		left = slices.Delete(left, i, i+1)
	}
}

// TestDesignNoticePushedPayloadNamesDesignAndPartForEachEvent checks that each of the five design notices is pushed to
// the phone when the owner is away, with its title, body, block and state, and the design and the part it belongs to.
// The question, the steelman return, the proposed contract and the held epic that cannot start sound, and the released
// epic is silent.
func TestDesignNoticePushedPayloadNamesDesignAndPartForEachEvent(t *testing.T) {
	t.Parallel()
	f := newPushRig(t, deskAway())
	f.seedAllFive()
	held := f.heldQuestionSeq(t)

	f.once()

	pushes, _ := f.sender.published()
	requirePushes(t, pushes, []push.Notification{
		questionNote(),
		{
			Time: notesStart, Host: notesHost, Project: notesTitle + " · steelman", State: protocol.StateWaiting,
			Summary: "returned NEEDS_DECISION, open items wait for your disposition",
			Design:  notesDesign, DesignStep: notesDiscovery,
		},
		{
			Time: notesStart, Host: notesHost, Project: "Contract " + notesProposed,
			State: protocol.StateWaiting, Summary: "proposed, waiting for you to accept or set it aside",
			Design: notesDesign, DesignContract: notesProposed,
		},
		releasedNote(),
		{
			Time: notesStart, Host: notesHost, Project: "Contract " + notesHeld + " cannot start",
			State: protocol.StateWaiting, Summary: fmt.Sprintf("held question Q%d is open", held),
			Design: notesDesign, DesignEpic: notesHeld,
		},
	})
}

// TestDesignNoticePushedAtDeskEscalatesToPhoneWhenUnseen checks that a question the owner is at the desk for is not
// pushed at once: it waits on the desk, and reaches the phone with its content once it is still unseen after the desk
// window.
func TestDesignNoticePushedAtDeskEscalatesToPhoneWhenUnseen(t *testing.T) {
	t.Parallel()
	f := newPushRig(t, deskAtHand())
	f.ask(notesText)

	f.once()

	if pushes, _ := f.sender.published(); len(pushes) != 0 {
		t.Fatalf("pushes at the desk = %d, want none before the escalation", len(pushes))
	}
	f.timers.fire(t, route.Escalation)
	f.settle()

	pushes, _ := f.sender.published()
	requirePushes(t, pushes, []push.Notification{questionNote()})
	want := []route.Line{
		{Time: notesStart, Host: notesHost, State: "waiting", Route: route.Desk, Reason: "at the desk"},
		{Time: notesStart, Host: notesHost, State: "waiting", Route: route.Phone, Reason: "unseen after 5 minutes"},
	}
	if got := f.logged(); !slices.Equal(got, want) {
		t.Fatalf("lines = %+v, want %+v", got, want)
	}
}

// TestDesignNoticePushedSeenClearsPushAsEpicDoes checks that a design notice the owner sees clears its push, as an epic's
// does: the clear for its design key reaches the phone, whether the push went out when the owner was away or after the
// desk window.
func TestDesignNoticePushedSeenClearsPushAsEpicDoes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		desk     notesDesk
		escalate bool
	}{
		{name: "pushed away", desk: deskAway()},
		{name: "escalated from the desk", desk: deskAtHand(), escalate: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPushRig(t, tc.desk)
			f.ask(notesText)
			f.once()
			if tc.escalate {
				f.timers.fire(t, route.Escalation)
				f.settle()
			}
			pushes, _ := f.sender.published()
			requirePushes(t, pushes, []push.Notification{questionNote()})

			f.router.Seen(t.Context(), notesQuestionKey(1), f.now.Unix())
			f.settle()

			_, clears := f.sender.published()
			want := []push.Clear{{Host: notesHost, Design: notesDesign, DesignQuestion: "Q1", Seen: notesStart}}
			if !slices.Equal(clears, want) {
				t.Fatalf("clears = %+v, want %+v", clears, want)
			}
		})
	}
}

// TestDesignNoticePushedRestoredNoticeResumesEscalation checks that a design notice stored at the desk resumes its
// escalation after a restart: it is not pushed again at once, and when it is still unseen after the desk window it reaches
// the phone with the content it routed with. A restored released epic's push is silent.
func TestDesignNoticePushedRestoredNoticeResumesEscalation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		raise func(f *pushRig)
		want  func() push.Notification
	}{
		{
			name:  "question",
			raise: func(f *pushRig) { f.ask(notesText) },
			want:  questionNote,
		},
		{
			name:  "released epic",
			raise: func(f *pushRig) { f.releasedContract(notesReleased) },
			want:  releasedNote,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPushRig(t, deskAtHand())
			tc.raise(f)
			f.once()

			f.restart()
			f.settle()

			if pushes, _ := f.sender.published(); len(pushes) != 0 {
				t.Fatalf("pushes after the restart = %d, want none before the escalation", len(pushes))
			}
			f.timers.fire(t, route.Escalation)
			f.settle()

			pushes, _ := f.sender.published()
			requirePushes(t, pushes, []push.Notification{tc.want()})
		})
	}
}

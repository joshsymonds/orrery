package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only: the host, the repository, the epic and the account are invented.
const (
	limitWiringHost    = "synthetic-host"
	limitWiringRepo    = "/work/synthetic-repo"
	limitWiringEpic    = "synthetic-repo-0a1b2c3/stuck-limit"
	limitWiringAccount = "acct-stuck-invented"
	limitWiringStamp   = 1_700_000_000
)

// recordingRouter is the router a test hands startSessions. It keeps the notices and the seen reports it is given. The
// loops that route call it from their own goroutines, so both are guarded by a lock. moved holds one pending
// signal, sent after each is kept, so a test waits for the next one.
type recordingRouter struct {
	mu      sync.Mutex
	notices []route.Notice
	seens   []notice.Key
	moved   chan struct{}
}

// newRecordingRouter returns an empty recordingRouter.
func newRecordingRouter() *recordingRouter {
	return &recordingRouter{moved: make(chan struct{}, 1)}
}

// Notify keeps n.
func (r *recordingRouter) Notify(_ context.Context, n route.Notice) {
	r.mu.Lock()
	r.notices = append(r.notices, n)
	r.mu.Unlock()
	r.signal()
}

// Changed does nothing: these tests read no pane changes.
func (r *recordingRouter) Changed(notice.Key) {}

// Seen keeps the key of the notice that ended.
func (r *recordingRouter) Seen(_ context.Context, key notice.Key, _ int64) {
	r.mu.Lock()
	r.seens = append(r.seens, key)
	r.mu.Unlock()
	r.signal()
}

// signal leaves one pending signal on moved, unless one is already pending.
func (r *recordingRouter) signal() {
	select {
	case r.moved <- struct{}{}:
	default:
	}
}

// received returns a copy of the notices kept so far.
func (r *recordingRouter) received() []route.Notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]route.Notice(nil), r.notices...)
}

// openLimitStore opens a new store in fresh XDG directories. It returns the store and the environment that names it.
// The state directory is a short one, since a step's holder socket lies under it and a socket path has a length limit.
func openLimitStore(t *testing.T) (*store.Store, func(string) string) {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	env := map[string]string{
		"XDG_STATE_HOME":  root,
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	return openPaneStore(t, path), getenv
}

// startLimitHost starts a --sessions host over st that routes its notices to router. Its attention loop passes at start
// and at each value of ticks. Its sessions run the engine host's fake claude.
func startLimitHost(
	t *testing.T, st *store.Store, getenv func(string) string, router enginehost.Router, ticks <-chan time.Time,
) *sessionHost {
	t.Helper()
	opts := options{
		socket:       filepath.Join(t.TempDir(), "orreryd.sock"),
		claude:       eventWakeClaude(t),
		sessionShell: eventWakeShell(t),
		// The steps' resets are fixed dates, so the due pass reads a clock before them and resumes none, whatever
		// the real date is.
		dueNow:         func() time.Time { return time.Unix(limitWiringStamp, 0) },
		attentionTicks: ticks,
	}
	opts.fleet = controllerNodeFleet(t, st, limitWiringHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, limitWiringHost, st, router, nil, slog.New(slog.DiscardHandler), getenv,
	)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	return host
}

// awaitNotices waits until router holds at least n notices, and returns them. It has no deadline of its own: a notice
// that never comes is the test run's to time out.
func awaitNotices(router *recordingRouter, n int) []route.Notice {
	for {
		if got := router.received(); len(got) >= n {
			return got
		}
		<-router.moved
	}
}

// limitTurn claims a turn of limitWiringEpic and frees it as a usage limit with no known reset, at the second at.
func limitTurn(t *testing.T, st *store.Store, at int64) {
	t.Helper()
	turn, err := st.ClaimTurn(t.Context(), limitWiringEpic, time.Unix(at, 0))
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	free := store.TurnFree{Reason: "usage limit", Pause: true, Limit: true}
	if err = st.FreeTurn(t.Context(), limitWiringEpic, turn.Seq, free, time.Unix(at, 0)); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
}

// TestSessionsHostTellsTheOwnerOfALimitItsResumeMetAgain checks the owner's notice of a usage limit that waiting does
// not clear: a planner turn's limit with no known reset, whose probe row the due pass resumed with no reading showing
// the account usable, came back on the next turn. That second limit's row is stuck, and the attention loop of a
// --sessions orreryd routes one notice for it that names the account and the command that resumes the epic.
func TestSessionsHostTellsTheOwnerOfALimitItsResumeMetAgain(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, getenv := openLimitStore(t)
	created := time.Unix(limitWiringStamp, 0)
	if err := st.CreateEpic(ctx, store.EpicRow{
		ID: limitWiringEpic, Repository: limitWiringRepo, Title: "Synthetic contract title", Phase: "accepted",
		Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	limitTurn(t, st, limitWiringStamp)
	rows, err := st.DueResumes(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due rows after the first limit = %+v, %v; want its probe row", rows, err)
	}
	if err = st.MarkProbeBlind(ctx, rows[0].ID, limitWiringAccount); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	if _, err = st.ResumeDueEpic(ctx, rows[0].ID); err != nil {
		t.Fatalf("ResumeDueEpic: %v", err)
	}
	if err = st.KickEpic(ctx, limitWiringEpic, "try again", store.Maker{By: store.MakerOwner},
		time.Unix(limitWiringStamp+1, 0)); err != nil {
		t.Fatalf("KickEpic: %v", err)
	}
	limitTurn(t, st, limitWiringStamp+2)

	router := newRecordingRouter()
	host := startLimitHost(t, st, getenv, router, make(chan time.Time))
	got := awaitNotices(router, 1)
	desk, err := got[0].Desk(ctx)
	if err != nil {
		t.Fatalf("desk notice: %v", err)
	}
	want := "usage limit on " + limitWiringAccount + " with no known reset: its last resume met it again with no " +
		"reading showing the account usable, so waiting does not clear it; the epic's planner is paused; orrery epic resume " +
		limitWiringEpic + " resumes it once the account is usable"
	if desk.Body != want {
		t.Errorf("stuck limit notice body = %q, want %q", desk.Body, want)
	}
	if err = host.stop(); err != nil {
		t.Fatalf("stop sessions: %v", err)
	}
	if n := len(router.received()); n != 1 {
		t.Errorf("notices = %d, want the one stuck limit notice", n)
	}
}

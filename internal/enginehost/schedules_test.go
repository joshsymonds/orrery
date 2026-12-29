package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/schedule"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The projects and the creating conversations of the schedule tests. alpha and beta are two projects on the controller.
const (
	alphaDir     = "/home/me/alpha"
	betaDir      = "/home/me/beta"
	alphaSession = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	betaSession  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherHost    = "remote"
	cachePrompt  = "Compare the control group with the cached one and recommend whether to keep the cache."
)

// scheduleClock is a wall clock whose time the test sets, so only the reading of the time is driven.
type scheduleClock struct {
	clock.System
	at atomic.Int64
}

func (c *scheduleClock) Now() time.Time { return time.Unix(c.at.Load(), 0) }

// scheduleStarter stands in for the Manager: it stores the conversation of each start with the ops that go with it, in
// one write as the Manager's Commit does, and starts no process.
type scheduleStarter struct {
	linked    map[string]string
	placement HostPlacer
	t         *testing.T
	st        *store.Store
	starts    []StartRequest
	// away and gone are the hosts that do not answer and the directories that do not exist. dropped are the hosts that the
	// configuration no longer names.
	away, gone, dropped map[string]bool
	// checking, when not nil, runs in CheckSelection, between the scheduler's read and its lock.
	checking func()
	// blocked holds, for a host, a channel that its CheckSelection waits on, as a check of a host that is away does.
	blocked map[string]chan struct{}
	// failing is returned by Start, which then stores nothing.
	failing error
}

func (f *scheduleStarter) ScheduleProjectDir(ctx context.Context, host, dir string) string {
	if primary := f.linked[dir]; primary != "" {
		return primary
	}
	m := Manager{files: hostexec.Map{testHostName: hostexec.NewLocal()}}
	return m.ScheduleProjectDir(ctx, host, dir)
}

func (f *scheduleStarter) DefaultHost() string {
	return (&Manager{placement: f.placement}).DefaultHost()
}

func (f *scheduleStarter) ResolveSelection(selection schedule.Selection) (schedule.Selection, error) {
	selection.Host = cmp.Or(selection.Host, testHostName)
	if selection.Host != testHostName && selection.Host != otherHost || f.dropped[selection.Host] {
		return selection, fmt.Errorf("%w %q", ErrUnknownHost, selection.Host)
	}
	if selection.Model == "no such model" {
		return selection, ErrBadModel
	}
	selection.Harness = cmp.Or(selection.Harness, "claude")
	return selection, nil
}

func (f *scheduleStarter) SelectionResolver() func(schedule.Selection) (schedule.Selection, error) {
	return f.ResolveSelection
}

func (f *scheduleStarter) CheckSelection(ctx context.Context, selection schedule.Selection) error {
	if f.checking != nil {
		f.checking()
	}
	if release := f.blocked[selection.Host]; release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.away[selection.Host] {
		return fmt.Errorf("host %s is not answering: %w", selection.Host, ErrHostUnreachable)
	}
	if f.gone[selection.Dir] {
		return fmt.Errorf("%w: %s does not exist", ErrBadDir, selection.Dir)
	}
	return nil
}

func (f *scheduleStarter) Start(ctx context.Context, req StartRequest) (string, error) {
	if f.failing != nil {
		return "", f.failing
	}
	if _, err := f.st.EngineSession(ctx, req.ID); err == nil {
		return req.ID, nil
	}
	ops := append([]store.EngineOp{store.EngineAdd{
		ID: req.ID, Dir: req.Dir, State: "working", Kind: store.KindEngine, Host: req.Host, Harness: req.Harness,
		Model: req.Model, Effort: req.Effort,
	}, store.EngineTitle{ID: req.ID, Title: req.Title}}, req.With...)
	if err := f.st.ApplyEngine(ctx, ops, time.Unix(1, 0)); err != nil {
		f.t.Fatalf("store start: %v", err)
	}
	f.starts = append(f.starts, req)
	return req.ID, nil
}

// scheduleRig is a Schedules over a real store, with a conversation in alpha and one in beta.
type scheduleRig struct {
	t       *testing.T
	st      *store.Store
	starter *scheduleStarter
	clock   *scheduleClock
	router  *fakeRouter
	// outside are the directories in which the page may not start a conversation.
	outside map[string]bool
	// verified are the sessions whose processes make the test's calls.
	verified map[string]bool
	*Schedules
}

func newScheduleRig(t *testing.T) *scheduleRig {
	t.Helper()
	st, _ := openStore(t)
	rig := &scheduleRig{
		t: t, st: st, clock: &scheduleClock{}, router: &fakeRouter{},
		outside: map[string]bool{}, verified: map[string]bool{alphaSession: true, betaSession: true},
	}
	rig.starter = &scheduleStarter{
		t: t, st: st, away: map[string]bool{}, gone: map[string]bool{}, dropped: map[string]bool{},
	}
	rig.at("2027-01-04T09:00:00Z")
	err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{
			ID: alphaSession, Dir: alphaDir, State: "idle", Kind: store.KindEngine, Host: testHostName,
			Harness: "claude", Model: "opus", Effort: "high",
		},
		store.EngineAdd{ID: betaSession, Dir: betaDir, State: "idle", Kind: store.KindEngine, Host: testHostName},
	}, time.Unix(1, 0))
	if err != nil {
		t.Fatalf("add conversations: %v", err)
	}
	rig.restart()
	return rig
}

// restart replaces the Schedules by a new one over the same store, as a restart of orreryd does.
func (r *scheduleRig) restart() {
	r.Schedules = NewSchedules(SchedulesConfig{
		Store: r.st, Starter: r.starter, Host: testHostName, Clock: r.clock, Route: r.router,
		Owner: func(context.Context) bool { return true },
		Session: func(_ context.Context, id string) error {
			if !r.verified[id] {
				return errors.New("the claimed session does not run this process")
			}
			return nil
		},
		Admit: func(_ context.Context, host, dir string) (string, error) {
			switch {
			case r.starter.away[host]:
				return "", ErrHostUnreachable
			case r.outside[host+":"+dir]:
				return "", fmt.Errorf("%w: %s is not the page's", ErrBadDir, dir)
			}
			return strings.Replace(dir, "/link/", "/real/", 1), nil
		},
	})
}

// at sets the clock.
func (r *scheduleRig) at(stamp string) {
	r.t.Helper()
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		r.t.Fatal(err)
	}
	r.clock.at.Store(at.Unix())
}

// fire makes a pass at stamp, and waits for the runs it started to end, so that the test reads what they stored.
func (r *scheduleRig) fire(stamp string) {
	r.t.Helper()
	r.at(stamp)
	r.pass(r.t.Context())
	r.starting.Wait()
}

// as calls method with msg as the conversation session, or as the owner when session is empty.
func as[Req, Resp any](
	ctx context.Context, session string, msg *Req,
	method func(context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
) (*Resp, error) {
	req := connect.NewRequest(msg)
	if session != "" {
		req.Header().Set(protocol.HeaderSession, session)
	}
	resp, err := method(ctx, req)
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// create makes a schedule as session.
func (r *scheduleRig) create(session string, msg *orreryv1.SchedulesCreateRequest) *orreryv1.Schedule {
	r.t.Helper()
	msg.Title, msg.Prompt = cmp.Or(msg.GetTitle(), "Evaluate caching experiment"), cmp.Or(msg.GetPrompt(), cachePrompt)
	resp, err := as(r.t.Context(), session, msg, r.Create)
	if err != nil {
		r.t.Fatalf("Create: %v", err)
	}
	return resp.GetSchedule()
}

// get reads a schedule and its newest runs as the owner.
func (r *scheduleRig) get(id string) *orreryv1.SchedulesGetResponse {
	r.t.Helper()
	resp, err := as(r.t.Context(), "", &orreryv1.SchedulesGetRequest{Id: id}, r.Get)
	if err != nil {
		r.t.Fatalf("Get: %v", err)
	}
	return resp
}

func (r *scheduleRig) update(msg *orreryv1.SchedulesUpdateRequest) *orreryv1.Schedule {
	r.t.Helper()
	resp, err := as(r.t.Context(), "", msg, r.Update)
	if err != nil {
		r.t.Fatalf("Update: %v", err)
	}
	return resp.GetSchedule()
}

func (r *scheduleRig) pause(id string) {
	r.t.Helper()
	if _, err := as(r.t.Context(), "", &orreryv1.SchedulesPauseRequest{Id: id}, r.Pause); err != nil {
		r.t.Fatalf("Pause: %v", err)
	}
}

func (r *scheduleRig) resume(id string) *orreryv1.Schedule {
	r.t.Helper()
	resp, err := as(r.t.Context(), "", &orreryv1.SchedulesResumeRequest{Id: id}, r.Resume)
	if err != nil {
		r.t.Fatalf("Resume: %v", err)
	}
	return resp.GetSchedule()
}

// wantStarts fails unless n conversations have been started.
func (r *scheduleRig) wantStarts(n int, why string) {
	r.t.Helper()
	if got := len(r.starter.starts); got != n {
		r.t.Fatalf("%s: %d conversations started, want %d", why, got, n)
	}
}

func wantScheduleCode(t *testing.T, what string, err error, code connect.Code) {
	t.Helper()
	if connect.CodeOf(err) != code {
		t.Fatalf("%s: error = %v, want %v", what, err, code)
	}
}

func recurring(cron string) *orreryv1.ScheduleTiming {
	return &orreryv1.ScheduleTiming{Cron: cron, TimeZone: "UTC"}
}

// A one-shot made from a conversation runs once, at its time, whatever happened to that conversation and to orreryd.
func TestScheduleInTenDaysOutlivesItsCreator(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	made := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "10d", TimeZone: "Asia/Tokyo"},
	})
	if made.GetNextRunText() != "Thu 2027-01-14 18:00 JST" || made.GetTiming().GetAt() != "2027-01-14T18:00:00+09:00" ||
		made.GetCreator() != alphaSession || made.GetProject().GetDir() != alphaDir {
		t.Fatalf("created = %v", made)
	}
	stopped := "stopped"
	if err := rig.st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineSet{ID: alphaSession, Changes: store.EngineChanges{State: &stopped}},
	}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := rig.st.ArchiveRow(t.Context(), "headless", alphaSession, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	rig.restart()

	rig.fire("2027-01-14T08:59:59Z")
	rig.wantStarts(0, "a second early")
	rig.fire("2027-01-14T09:00:00Z")
	rig.wantStarts(1, "when due")
	start := rig.starter.starts[0]
	if start.Prompt != cachePrompt || start.Dir != alphaDir || start.Host != testHostName || start.Model != "opus" ||
		start.Effort != "high" || start.ID == alphaSession {
		t.Fatalf("started = %+v", start)
	}
	got := rig.get(made.GetId())
	run := got.GetRuns()[0]
	if got.GetSchedule().GetStatus() != schedule.Completed || got.GetSchedule().GetNextRun() != 0 ||
		run.GetSession() != start.ID || run.GetTrigger() != "scheduled" || run.GetTitle() != "Evaluate caching experiment" ||
		run.GetState() != "working" || run.GetDue() != rig.clock.Now().Unix() {
		t.Fatalf("after its run = %v", got)
	}
	rig.restart()
	rig.fire("2028-01-14T09:00:00Z")
	rig.wantStarts(1, "a year after it completed")
}

// A weekly schedule starts a distinct conversation each week, past the seven days a session cron job lasts.
func TestScheduleWeeklyRunsUntilCancelled(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 9 * * 1")}).GetId()
	for _, day := range []string{"11", "18", "25"} {
		rig.fire("2027-01-" + day + "T08:59:00Z")
		rig.fire("2027-01-" + day + "T09:00:10Z")
	}
	rig.wantStarts(3, "three Mondays")
	got := rig.get(id)
	seen := map[string]bool{}
	for i, run := range got.GetRuns() {
		if run.GetNumber() != int64(3-i) || run.GetMissed() != 0 {
			t.Fatalf("run %d = %v", i, run)
		}
		seen[run.GetSession()] = true
	}
	if len(seen) != 3 || got.GetSchedule().GetStatus() != schedule.Scheduled ||
		got.GetSchedule().GetNextRunText() != "Mon 2027-02-01 09:00 UTC" {
		t.Fatalf("history = %v", got)
	}
	page, err := as(t.Context(), "", &orreryv1.SchedulesGetRequest{Id: id, RunsBefore: 3, RunsLimit: 1}, rig.Get)
	if err != nil || len(page.GetRuns()) != 1 || page.GetRuns()[0].GetNumber() != 2 {
		t.Fatalf("page before run 3 = %v, %v", page, err)
	}
	for range 2 {
		if _, err = as(t.Context(), "", &orreryv1.SchedulesCancelRequest{Id: id}, rig.Cancel); err != nil {
			t.Fatal(err)
		}
	}
	rig.fire("2027-02-01T09:00:00Z")
	rig.wantStarts(3, "after the cancel")
	if len(rig.get(id).GetRuns()) != 3 {
		t.Fatal("the cancel dropped the history")
	}
}

// Each override reaches the schedule, the start and the stored run, and dropping it goes back to the creator's value. How
// overrides combine is TestEffective's.
func TestScheduleSelectionInheritsAndOverrides(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	remote, sonnet, codex, none := otherHost, "sonnet", "codex", ""
	cases := []struct {
		name                 string
		overrides            *orreryv1.ScheduleOverrides
		host, harness, model string
		id                   string
	}{
		{"nothing", nil, testHostName, "claude", "opus", ""},
		{"host", &orreryv1.ScheduleOverrides{Host: &remote}, otherHost, "claude", "opus", ""},
		{"model", &orreryv1.ScheduleOverrides{Model: &sonnet}, testHostName, "claude", "sonnet", ""},
		{"both", &orreryv1.ScheduleOverrides{Host: &remote, Model: &sonnet}, otherHost, "claude", "sonnet", ""},
		{"harness", &orreryv1.ScheduleOverrides{Harness: &codex}, testHostName, "codex", "", ""},
	}
	want := func(i int) *orreryv1.ScheduleSelection {
		tc := cases[i]
		return &orreryv1.ScheduleSelection{Host: tc.host, Dir: alphaDir, Harness: tc.harness, Model: tc.model}
	}
	for i, tc := range cases {
		made := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
			Title: tc.name, Overrides: tc.overrides, Timing: &orreryv1.ScheduleTiming{After: "1h"},
		})
		cases[i].id = made.GetId()
		if !proto.Equal(made.GetEffective(), want(i)) {
			t.Errorf("%s: effective = %v, want %v", tc.name, made.GetEffective(), want(i))
		}
	}
	// One at a time, since the starter that stands in for the Manager takes its starts in turn.
	rig.at("2027-01-04T10:00:00Z")
	started := map[string]StartRequest{}
	for _, tc := range cases {
		if _, err := rig.start(t.Context(), tc.id, ""); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	for _, start := range rig.starter.starts {
		started[start.Title] = start
	}
	for i, tc := range cases {
		if run := rig.get(tc.id).GetRuns()[0].GetSelection(); !proto.Equal(run, want(i)) {
			t.Errorf("%s: run = %v, want %v", tc.name, run, want(i))
		}
		start := started[tc.name]
		if start.Host != tc.host || start.Dir != alphaDir || start.Harness != tc.harness || start.Model != tc.model {
			t.Errorf("%s: started = %+v", tc.name, start)
		}
		back := rig.update(&orreryv1.SchedulesUpdateRequest{
			Id: tc.id, Overrides: &orreryv1.ScheduleOverrides{Host: &none, Harness: &none, Model: &none},
		})
		if back.GetEffective().GetHost() != testHostName || back.GetEffective().GetModel() != "opus" {
			t.Errorf("%s: without overrides = %v", tc.name, back.GetEffective())
		}
	}
}

// A run whose selection is unavailable starts nowhere, says so once, and starts once the cause is gone or edited away.
func TestScheduleHoldsUpAnUnavailableRun(t *testing.T) {
	t.Parallel()
	remote := otherHost
	for _, tc := range []struct {
		name    string
		broken  func(*scheduleRig)
		problem string
		fix     func(*scheduleRig, string)
	}{
		{
			"host comes back", func(r *scheduleRig) { r.starter.away[otherHost] = true }, "host remote is not answering",
			func(r *scheduleRig, _ string) { delete(r.starter.away, otherHost) },
		},
		{
			"directory is made", func(r *scheduleRig) { r.starter.gone[alphaDir] = true }, "does not exist",
			func(r *scheduleRig, _ string) { delete(r.starter.gone, alphaDir) },
		},
		{
			"host is edited", func(r *scheduleRig) { r.starter.away[otherHost] = true }, "host remote is not answering",
			func(r *scheduleRig, id string) {
				none := ""
				got := r.update(&orreryv1.SchedulesUpdateRequest{
					Id: id, Overrides: &orreryv1.ScheduleOverrides{Host: &none},
				})
				if got.GetProblem() != "" || got.GetNextRun() == 0 {
					r.t.Errorf("after the edit = %v", got)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newScheduleRig(t)
			id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
				Timing: &orreryv1.ScheduleTiming{After: "1h"}, Overrides: &orreryv1.ScheduleOverrides{Host: &remote},
			}).GetId()
			tc.broken(rig)
			rig.fire("2027-01-04T10:00:00Z")
			rig.fire("2027-01-04T10:01:00Z")
			rig.restart()
			rig.fire("2027-01-04T10:02:00Z")
			rig.wantStarts(0, "while unavailable")
			got := rig.get(id).GetSchedule()
			if !strings.Contains(got.GetProblem(), tc.problem) || got.GetStatus() != schedule.Scheduled ||
				got.GetProblemSince() != rig.clock.Now().Add(-2*time.Minute).Unix() ||
				got.GetNextRun() != rig.clock.Now().Add(-2*time.Minute).Unix() {
				t.Fatalf("held-up schedule = %v", got)
			}
			if len(rig.router.notices) != 1 || rig.router.notices[0].State != stateFailed {
				t.Fatalf("notices = %+v, want one failure", rig.router.notices)
			}
			desk, err := rig.router.notices[0].Desk(t.Context())
			if err != nil || !strings.Contains(desk.Body, tc.problem) {
				t.Fatalf("notice = %+v, %v", desk, err)
			}
			tc.fix(rig, id)
			rig.fire("2027-01-04T10:03:00Z")
			rig.wantStarts(1, "once fixed")
			if got = rig.get(id).GetSchedule(); got.GetProblem() != "" || got.GetStatus() != schedule.Completed {
				t.Fatalf("after its run = %v", got)
			}
			if len(rig.router.seens) == 0 || rig.router.seens[0].key != rig.router.notices[0].Key {
				t.Fatalf("withdrawn notices = %+v", rig.router.seens)
			}
		})
	}
}

// A new title leaves the owner's notice about a held-up run in place, and the notice ends when the run starts.
func TestScheduleRenameKeepsTheNotice(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}).GetId()
	rig.starter.gone[alphaDir] = true
	rig.fire("2027-01-04T10:00:00Z")
	title := "Renamed"
	if got := rig.update(&orreryv1.SchedulesUpdateRequest{Id: id, Title: &title}); got.GetProblem() == "" {
		t.Fatalf("renamed = %v, want it still held up", got)
	}
	rig.fire("2027-01-04T10:01:00Z")
	if len(rig.router.notices) != 1 || len(rig.router.seens) != 0 {
		t.Fatalf("notices = %+v, withdrawn = %+v, want the one still standing", rig.router.notices, rig.router.seens)
	}
	delete(rig.starter.gone, alphaDir)
	rig.fire("2027-01-04T10:02:00Z")
	rig.wantStarts(1, "once fixed")
	if len(rig.router.seens) != 1 || rig.router.seens[0].key != rig.router.notices[0].Key {
		t.Fatalf("withdrawn = %+v, want %+v", rig.router.seens, rig.router.notices[0].Key)
	}
}

// A schedule whose host has left the configuration can still be postponed and corrected. Only a new selection is checked.
func TestScheduleEditsLeaveAnUnresolvableSelectionAlone(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	remote, title, prompt, unknown := otherHost, "Later", "Look later.", "nowhere"
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: recurring("0 9 * * 1"), Overrides: &orreryv1.ScheduleOverrides{Host: &remote},
	}).GetId()
	rig.starter.dropped[otherHost] = true
	got := rig.update(&orreryv1.SchedulesUpdateRequest{
		Id: id, Title: &title, Prompt: &prompt, Timing: &orreryv1.ScheduleTiming{After: "7d", TimeZone: "UTC"},
		Overrides: &orreryv1.ScheduleOverrides{},
	})
	if got.GetPrompt() != prompt || got.GetNextRunText() != "Mon 2027-01-11 09:00 UTC" ||
		got.GetEffective().GetHost() != otherHost {
		t.Fatalf("edited = %v", got)
	}
	_, err := as(t.Context(), "", &orreryv1.SchedulesUpdateRequest{
		Id: id, Overrides: &orreryv1.ScheduleOverrides{Host: &unknown},
	}, rig.Update)
	wantScheduleCode(t, "an unknown host", err, connect.CodeInvalidArgument)
}

// Runs missed while orreryd was away become one conversation that says how many it stands in for.
func TestScheduleCatchesUpWithOneRun(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 * * * *")}).GetId()
	rig.restart()
	rig.fire("2027-01-04T15:30:00Z")
	rig.fire("2027-01-04T15:31:00Z")
	rig.wantStarts(1, "six missed matches")
	got := rig.get(id)
	due, err := time.Parse(time.RFC3339, "2027-01-04T15:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if run := got.GetRuns()[0]; run.GetMissed() != 5 || run.GetDue() != due.Unix() {
		t.Fatalf("run = %v, want the 15:00 run standing in for 5", run)
	}
	if got.GetSchedule().GetNextRunText() != "Mon 2027-01-04 16:00 UTC" {
		t.Fatalf("next run = %s", got.GetSchedule().GetNextRunText())
	}
}

// A start that fails before it is stored leaves the run due, and one that the scheduler cannot confirm is not reported to
// the owner as a problem of the schedule.
func TestScheduleRetriesAFailedStart(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}).GetId()
	rig.starter.failing = errManagerClosed
	rig.fire("2027-01-04T10:00:00Z")
	if got := rig.get(id).GetSchedule(); got.GetProblem() != "" || got.GetNextRun() == 0 {
		t.Fatalf("while orreryd stops = %v", got)
	}
	rig.starter.failing = errors.New("no slot for this session")
	rig.fire("2027-01-04T10:01:00Z")
	if got := rig.get(id).GetSchedule(); !strings.Contains(got.GetProblem(), "no slot") || got.GetNextRun() == 0 {
		t.Fatalf("after a failed start = %v", got)
	}
	rig.starter.failing = nil
	rig.restart()
	rig.fire("2027-01-04T10:02:00Z")
	rig.wantStarts(1, "after the restart")
}

func TestSchedulePauseResumeEditAndRunNow(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 9 * * *")}).GetId()
	rig.pause(id)
	rig.pause(id)
	rig.fire("2027-01-05T09:00:00Z")
	rig.wantStarts(0, "while paused")

	runNow := func(session string) *orreryv1.SchedulesRunNowResponse {
		t.Helper()
		resp, err := as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id, Session: session}, rig.RunNow)
		if err != nil {
			t.Fatalf("RunNow: %v", err)
		}
		return resp
	}
	const byHand = "cccccccccccccccccccccccccccccccc"
	first, again := runNow(byHand), runNow(byHand)
	rig.wantStarts(1, "one run by hand, asked for twice")
	if first.GetRun().GetTrigger() != "manual" || again.GetRun().GetNumber() != 1 ||
		first.GetSchedule().GetStatus() != schedule.Paused {
		t.Fatalf("run by hand = %v then %v", first, again)
	}
	_, err := as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id, Session: betaSession}, rig.RunNow)
	wantScheduleCode(t, "a session id in use", err, connect.CodeInvalidArgument)

	if got := rig.resume(id); got.GetNextRunText() != "Wed 2027-01-06 09:00 UTC" {
		t.Fatalf("resumed = %v, want the missed matches skipped", got)
	}
	title, prompt := "Second look", "Look again."
	edited := rig.update(&orreryv1.SchedulesUpdateRequest{Id: id, Title: &title, Prompt: &prompt})
	if edited.GetNextRunText() != "Wed 2027-01-06 09:00 UTC" {
		t.Fatalf("a new prompt moved the next run to %s", edited.GetNextRunText())
	}
	_, err = as(t.Context(), "", &orreryv1.SchedulesPauseRequest{Id: id, Version: edited.GetVersion() - 1}, rig.Pause)
	wantScheduleCode(t, "a stale version", err, connect.CodeFailedPrecondition)
	runNow("")
	if got := rig.get(id).GetSchedule(); got.GetNextRunText() != "Wed 2027-01-06 09:00 UTC" {
		t.Fatalf("a run by hand moved the next run to %s", got.GetNextRunText())
	}
	rig.fire("2027-01-06T09:00:00Z")
	rig.wantStarts(3, "after the edit")
	if start := rig.starter.starts[2]; start.Title != title || start.Prompt != prompt {
		t.Fatalf("run after the edit = %+v", start)
	}
	if rig.starter.starts[0].Prompt != cachePrompt {
		t.Fatal("the edit reached an earlier run")
	}
	got := rig.update(&orreryv1.SchedulesUpdateRequest{Id: id, Timing: recurring("30 12 * * *")})
	if got.GetNextRunText() != "Wed 2027-01-06 12:30 UTC" {
		t.Fatalf("new timing = %v", got)
	}

	if _, err = as(t.Context(), "", &orreryv1.SchedulesCancelRequest{Id: id}, rig.Cancel); err != nil {
		t.Fatal(err)
	}
	_, err = as(t.Context(), "", &orreryv1.SchedulesResumeRequest{Id: id}, rig.Resume)
	wantScheduleCode(t, "resume of a cancelled schedule", err, connect.CodeFailedPrecondition)
	_, err = as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id}, rig.RunNow)
	wantScheduleCode(t, "run of a cancelled schedule", err, connect.CodeFailedPrecondition)
	_, err = as(t.Context(), "", &orreryv1.SchedulesUpdateRequest{Id: id, Title: &title}, rig.Update)
	wantScheduleCode(t, "edit of a cancelled schedule", err, connect.CodeFailedPrecondition)
}

// A one-shot paused past its time runs when it resumes, and a completed one runs again only with a new time.
func TestScheduleOneShotResumesAndIsGivenANewTime(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}).GetId()
	rig.pause(id)
	rig.fire("2027-01-05T09:00:00Z")
	rig.wantStarts(0, "while paused")
	rig.resume(id)
	rig.fire("2027-01-05T09:00:01Z")
	rig.wantStarts(1, "resumed after its time")
	_, err := as(t.Context(), "", &orreryv1.SchedulesPauseRequest{Id: id}, rig.Pause)
	wantScheduleCode(t, "pause of a completed schedule", err, connect.CodeFailedPrecondition)

	got := rig.update(&orreryv1.SchedulesUpdateRequest{
		Id: id, Timing: &orreryv1.ScheduleTiming{At: "2027-01-07 09:00", TimeZone: "UTC"},
	})
	if got.GetStatus() != schedule.Scheduled {
		t.Fatalf("with a new time = %v", got)
	}
	rig.fire("2027-01-07T09:00:00Z")
	rig.wantStarts(2, "at the new time")
}

// Starting a held-up run by hand is that run, so the owner does not get a second conversation from the scheduler.
func TestScheduleRunNowTakesTheHeldUpRun(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}).GetId()
	rig.starter.gone[alphaDir] = true
	rig.fire("2027-01-04T10:00:00Z")
	_, err := as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id}, rig.RunNow)
	wantScheduleCode(t, "run by hand while unavailable", err, connect.CodeFailedPrecondition)
	delete(rig.starter.gone, alphaDir)
	resp, err := as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id}, rig.RunNow)
	if err != nil || resp.GetRun().GetTrigger() != "scheduled" || resp.GetSchedule().GetStatus() != schedule.Completed {
		t.Fatalf("run by hand once available = %v, %v", resp, err)
	}
	rig.fire("2027-01-04T10:01:00Z")
	rig.wantStarts(1, "the pass after the run by hand")
}

// A session id that is already a run of another schedule is refused, although that conversation has been pruned.
func TestScheduleRunNowRefusesAnotherSchedulesRun(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	const session = "cccccccccccccccccccccccccccccccc"
	first := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 9 * * *")}).GetId()
	second := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 9 * * *")}).GetId()
	runNow := func(id string) (*orreryv1.SchedulesRunNowResponse, error) {
		return as(t.Context(), "", &orreryv1.SchedulesRunNowRequest{Id: id, Session: session}, rig.RunNow)
	}
	if _, err := runNow(first); err != nil {
		t.Fatal(err)
	}
	if err := rig.st.Prune(t.Context(), time.Now().Add(store.EventRetention)); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.EngineSession(t.Context(), session); !errors.Is(err, store.ErrNoEngineSession) {
		t.Fatalf("the run's session after the prune: %v", err)
	}
	_, err := runNow(second)
	wantScheduleCode(t, "another schedule's run", err, connect.CodeInvalidArgument)
	if again, err := runNow(first); err != nil || again.GetRun().GetNumber() != 1 {
		t.Fatalf("the same run asked for again = %v, %v", again, err)
	}
	rig.wantStarts(1, "one run")
}

// A change that lands while the scheduler looks at the host is what the run follows.
func TestScheduleChangeDuringTheHostCheckWins(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	moved := rig.create(betaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "30m"},
	}).GetId()
	rig.starter.checking = func() {
		rig.starter.checking = nil
		remote := otherHost
		rig.update(&orreryv1.SchedulesUpdateRequest{Id: moved, Overrides: &orreryv1.ScheduleOverrides{Host: &remote}})
	}
	rig.fire("2027-01-04T09:30:00Z")
	rig.wantStarts(1, "moved during the check")
	if host := rig.starter.starts[0].Host; host != otherHost {
		t.Fatalf("started on %s, want the host it was moved to", host)
	}

	id := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}).GetId()
	rig.starter.checking = func() {
		rig.starter.checking = nil
		rig.pause(id)
	}
	rig.fire("2027-01-04T10:30:00Z")
	rig.wantStarts(1, "paused during the check")
	if got := rig.get(id).GetSchedule(); got.GetStatus() != schedule.Paused {
		t.Fatalf("schedule = %v, want it paused", got)
	}
}

// A conversation reaches the schedules of its own project alone, and the owner those of every project.
func TestScheduleProjectsAreDistinct(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	hourly := recurring("0 * * * *")
	alpha := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Title: "Alpha", Timing: hourly})
	beta := rig.create(betaSession, &orreryv1.SchedulesCreateRequest{Title: "Beta", Timing: hourly})
	// The same directory on another host is another project.
	remote := rig.create("", &orreryv1.SchedulesCreateRequest{
		Title: "Remote alpha", Timing: hourly, Project: &orreryv1.ScheduleProject{Host: otherHost, Dir: alphaDir},
	})
	if remote.GetCreator() != "" || remote.GetEffective().GetHost() != otherHost ||
		remote.GetEffective().GetHarness() != "claude" {
		t.Fatalf("made by the owner without a creator = %v", remote)
	}
	// Neither project keeps a conversation that a page would show.
	for _, id := range []string{alphaSession, betaSession} {
		if err := rig.st.ArchiveRow(t.Context(), "headless", id, time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	list := func(session string, project *orreryv1.ScheduleProject) (*orreryv1.SchedulesListResponse, []string) {
		t.Helper()
		resp, err := as(t.Context(), session, &orreryv1.SchedulesListRequest{Project: project}, rig.List)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		titles := make([]string, 0, len(resp.GetSchedules()))
		for _, row := range resp.GetSchedules() {
			titles = append(titles, row.GetTitle()+" of "+row.GetProject().GetHost()+":"+row.GetProject().GetDir())
		}
		return resp, titles
	}
	pauseAll := func(want ...string) {
		t.Helper()
		resp, titles := list("", nil)
		if resp.GetProject() != nil || len(titles) != len(want) {
			t.Fatalf("owner's list of every project = %v (%v), want %v", titles, resp.GetProject(), want)
		}
		for _, title := range want {
			if !strings.Contains(strings.Join(titles, "\n"), title) {
				t.Fatalf("owner's list of every project = %v, want %v", titles, want)
			}
		}
	}
	rig.pause(beta.GetId())
	pauseAll(
		"Alpha of "+testHostName+":"+alphaDir, "Beta of "+testHostName+":"+betaDir, "Remote alpha of remote:"+alphaDir,
	)
	rig.starter.linked = map[string]string{alphaDir + ".worktrees/topic": alphaDir}
	resp, titles := list("", &orreryv1.ScheduleProject{Dir: alphaDir + ".worktrees/topic"})
	if len(titles) != 1 || resp.GetSchedules()[0].GetId() != alpha.GetId() ||
		resp.GetProject().GetDir() != alphaDir || resp.GetProject().GetHost() != testHostName {
		t.Fatalf("owner's list of alpha = %v of %v", titles, resp.GetProject())
	}
	for _, project := range []*orreryv1.ScheduleProject{nil, {Dir: alphaDir}} {
		if resp, titles = list(alphaSession, project); len(titles) != 1 ||
			resp.GetSchedules()[0].GetId() != alpha.GetId() || resp.GetProject().GetDir() != alphaDir {
			t.Fatalf("alpha's list = %v of %v", titles, resp.GetProject())
		}
	}
	for _, project := range []*orreryv1.ScheduleProject{{Dir: betaDir}, {Host: otherHost, Dir: alphaDir}} {
		_, err := as(t.Context(), alphaSession, &orreryv1.SchedulesListRequest{Project: project}, rig.List)
		wantScheduleCode(t, "alpha's list of "+project.String(), err, connect.CodePermissionDenied)
		_, err = as(t.Context(), alphaSession, &orreryv1.SchedulesCreateRequest{
			Project: project, Title: "x", Prompt: "x", Timing: hourly,
		}, rig.Create)
		wantScheduleCode(t, "alpha's create in "+project.String(), err, connect.CodePermissionDenied)
	}
	title := "taken over"
	for what, call := range map[string]func(context.Context, string, string) error{
		"Get": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesGetRequest{Id: id}, rig.Get)
			return err
		},
		"Update": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesUpdateRequest{Id: id, Title: &title}, rig.Update)
			return err
		},
		"Pause": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesPauseRequest{Id: id}, rig.Pause)
			return err
		},
		"Resume": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesResumeRequest{Id: id}, rig.Resume)
			return err
		},
		"Cancel": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesCancelRequest{Id: id}, rig.Cancel)
			return err
		},
		"RunNow": func(ctx context.Context, session, id string) error {
			_, err := as(ctx, session, &orreryv1.SchedulesRunNowRequest{Id: id}, rig.RunNow)
			return err
		},
	} {
		theirs := call(t.Context(), alphaSession, beta.GetId())
		wantScheduleCode(t, what+" of another project's schedule", theirs, connect.CodeNotFound)
		unknown := call(t.Context(), alphaSession, "dddddddddddddddddddddddddddddddd")
		if theirs.Error() != unknown.Error() {
			t.Errorf("%s tells another project's schedule %q from an unknown one %q", what, theirs, unknown)
		}
	}
	rig.wantStarts(0, "after the refused calls")
	if got := rig.get(beta.GetId()).GetSchedule(); got.GetTitle() != "Beta" || got.GetStatus() != schedule.Paused {
		t.Fatalf("beta's schedule = %v", got)
	}
	_, err := as(t.Context(), alphaSession, &orreryv1.SchedulesCreateRequest{
		Creator: betaSession, Title: "x", Prompt: "x", Timing: hourly,
	}, rig.Create)
	wantScheduleCode(t, "a create as another conversation", err, connect.CodePermissionDenied)
}

// A caller that claims a conversation and is not verified gets nothing, although the same peer would pass as the owner.
func TestScheduleUnverifiedCallerGetsNothing(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: recurring("0 * * * *")})
	call := func(set map[string]string) error {
		req := connect.NewRequest(&orreryv1.SchedulesListRequest{})
		for name, value := range set {
			req.Header().Set(name, value)
		}
		_, err := rig.List(t.Context(), req)
		return err
	}
	for name, header := range map[string]map[string]string{
		"another session's id": {protocol.HeaderSession: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"},
		"a pane orrery does not track": {
			protocol.HeaderTmux: "/tmp/tmux-1000/default,1,0", protocol.HeaderTmuxPane: "%7", protocol.HeaderHost: testHostName,
		},
	} {
		wantScheduleCode(t, name, call(header), connect.CodePermissionDenied)
	}
	rig.cfg.Owner = func(context.Context) bool { return false }
	wantScheduleCode(t, "a peer that is not the owner", call(nil), connect.CodePermissionDenied)
}

// A conversation in a tmux pane reaches the project of the pane it runs in, whichever way its server was named.
func TestScheduleCallerInAPane(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	for server, dir := range map[string]string{"-L orrery": alphaDir, "-S /run/other": betaDir} {
		panes := []store.Pane{{ID: "pane of " + dir, Pane: "%3", Fields: store.Fields{Dir: dir}}}
		if err := rig.st.SyncServer(t.Context(), testHostName, server, panes, time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	for tmux, dir := range map[string]string{"/tmp/tmux-1000/orrery,1,0": alphaDir, "/run/other,1,0": betaDir} {
		req := connect.NewRequest(&orreryv1.SchedulesListRequest{})
		req.Header().Set(protocol.HeaderTmux, tmux)
		req.Header().Set(protocol.HeaderTmuxPane, "%3")
		req.Header().Set(protocol.HeaderHost, testHostName)
		resp, err := rig.List(t.Context(), req)
		if err != nil || resp.Msg.GetProject().GetDir() != dir {
			t.Errorf("project of the pane in %s = %v, %v, want %s", tmux, resp, err, dir)
		}
	}
}

func TestScheduleRefusesWhatCannotRun(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	unknownHost, badModel, relative := "nowhere", "no such model", "alpha"
	for name, change := range map[string]func(*orreryv1.SchedulesCreateRequest){
		"no title":          func(m *orreryv1.SchedulesCreateRequest) { m.Title = " " },
		"no prompt":         func(m *orreryv1.SchedulesCreateRequest) { m.Prompt = "\n" },
		"no timing":         func(m *orreryv1.SchedulesCreateRequest) { m.Timing = nil },
		"two timings":       func(m *orreryv1.SchedulesCreateRequest) { m.Timing.After = "1h" },
		"bad cron":          func(m *orreryv1.SchedulesCreateRequest) { m.Timing.Cron = "every monday" },
		"cron with no time": func(m *orreryv1.SchedulesCreateRequest) { m.Timing.Cron = "0 0 31 2 *" },
		"bad zone":          func(m *orreryv1.SchedulesCreateRequest) { m.Timing.TimeZone = "Mars/Olympus" },
		"a time in the past": func(m *orreryv1.SchedulesCreateRequest) {
			m.Timing = &orreryv1.ScheduleTiming{At: "2026-01-01 09:00"}
		},
		"unknown host": func(m *orreryv1.SchedulesCreateRequest) {
			m.Overrides = &orreryv1.ScheduleOverrides{Host: &unknownHost}
		},
		"bad model": func(m *orreryv1.SchedulesCreateRequest) {
			m.Overrides = &orreryv1.ScheduleOverrides{Model: &badModel}
		},
		"bad id":           func(m *orreryv1.SchedulesCreateRequest) { m.Id = "mine" },
		"relative project": func(m *orreryv1.SchedulesCreateRequest) { m.Project.Dir = relative },
		"unknown creator":  func(m *orreryv1.SchedulesCreateRequest) { m.Creator = "ffffffffffffffffffffffffffffffff" },
	} {
		msg := &orreryv1.SchedulesCreateRequest{
			Project: &orreryv1.ScheduleProject{
				Dir: alphaDir,
			},
			Title:  "Weekly look",
			Prompt: "Look.",
			Timing: recurring("0 9 * * 1"),
		}
		change(msg)
		_, err := as(t.Context(), "", msg, rig.Create)
		wantScheduleCode(t, name, err, connect.CodeInvalidArgument)
	}
	if rows, err := rig.st.AllSchedules(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("refused creates stored %v, %v", rows, err)
	}
}

// A create that is sent again with its id makes one schedule, and the id of another project's schedule is refused.
func TestScheduleCreateIsRepeatable(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	const id = "12121212121212121212121212121212"
	first := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Id: id, Timing: recurring("0 9 * * 1")})
	again := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Id: id, Timing: recurring("0 9 * * 1")})
	if first.GetId() != id || again.GetVersion() != 1 {
		t.Fatalf("created %v then %v", first, again)
	}
	_, err := as(t.Context(), betaSession, &orreryv1.SchedulesCreateRequest{
		Id: id, Title: "x", Prompt: "x", Timing: recurring("0 9 * * 1"),
	}, rig.Create)
	wantScheduleCode(t, "another project's id", err, connect.CodeInvalidArgument)
}

// A create whose answer was lost is answered with what was saved, although its time has passed, its host is gone from the
// configuration and its creator is no longer stored.
func TestScheduleCreateIsRepeatableLater(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	const id = "12121212121212121212121212121212"
	remote := otherHost
	msg := &orreryv1.SchedulesCreateRequest{
		Id: id, Title: "Look once", Prompt: "Look.", Creator: alphaSession,
		Timing:    &orreryv1.ScheduleTiming{At: "2027-01-04T10:00:00Z"},
		Overrides: &orreryv1.ScheduleOverrides{Host: &remote},
	}
	rig.create("", msg)
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "when due")
	rig.starter.dropped[otherHost] = true
	if err := rig.st.Prune(t.Context(), time.Now().Add(store.EventRetention)); err != nil {
		t.Fatal(err)
	}
	rig.at("2027-01-04T10:00:10Z")
	again, err := as(t.Context(), "", msg, rig.Create)
	if err != nil || !proto.Equal(again.GetSchedule(), rig.get(id).GetSchedule()) {
		t.Fatalf("repeated create = %v, %v", again, err)
	}
}

// Run itself starts a run when its time comes, and a new schedule wakes it from the longer wait it is in.
func TestScheduleLoopWakesForDueRunsAndChanges(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	driver, err := clock.NewDriver(t.TempDir(), time.Date(2027, 1, 4, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = driven.Close() })
	rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "1d"}})
	// Start with a persisted schedule and no pending wake from creating it.
	rig.restart()
	rig.cfg.Clock = driven
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); rig.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	if err = driver.AwaitWaitOf(ctx, scheduleRecheck); err != nil {
		t.Fatal(err)
	}
	soon := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "30s"}})
	if err = driver.AwaitWaitOf(ctx, 30*time.Second); err != nil {
		t.Fatalf("the change did not shorten the wait: %v", err)
	}
	if err = driver.Advance(30 * time.Second); err != nil {
		t.Fatal(err)
	}
	waittest.Until(t, nil, "Run starts the due run", func() bool {
		return rig.get(soon.GetId()).GetSchedule().GetStatus() == schedule.Completed
	})
}

// The page's list of every project keeps the schedules still to run or paused and the newest scheduleRecentEnded that
// ended. A list that does not ask for that gets every schedule.
func TestScheduleListTrimsEnded(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	open := map[string]bool{}
	for range 3 {
		made := rig.create(
			alphaSession,
			&orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "10d"}},
		)
		open[made.GetId()] = true
	}
	for range scheduleRecentEnded + 5 {
		made := rig.create(
			alphaSession,
			&orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "10d"}},
		)
		if _, err := as(t.Context(), "", &orreryv1.SchedulesCancelRequest{Id: made.GetId()}, rig.Cancel); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
	}
	all, err := as(t.Context(), "", &orreryv1.SchedulesListRequest{}, rig.List)
	if err != nil || len(all.GetSchedules()) != 3+scheduleRecentEnded+5 {
		t.Fatalf("unasked list = %d schedules, %v; want all of them", len(all.GetSchedules()), err)
	}
	page, err := as(t.Context(), "", &orreryv1.SchedulesListRequest{TrimEnded: true}, rig.List)
	if err != nil {
		t.Fatalf("List trimmed: %v", err)
	}
	kept, ended := 0, 0
	for _, s := range page.GetSchedules() {
		if open[s.GetId()] {
			kept++
		} else {
			ended++
		}
	}
	if kept != 3 || ended != scheduleRecentEnded {
		t.Fatalf("trimmed list keeps %d open and %d ended, want 3 and %d", kept, ended, scheduleRecentEnded)
	}
	// The MCP index is scoped before ordering and paging, and offers every ended row.
	rig.create(betaSession, &orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "10d"}})
	seen := map[string]bool{}
	for offset := int64(0); offset < int64(len(all.Schedules)); {
		part, readErr := as(t.Context(), alphaSession, &orreryv1.SchedulesListRequest{IndexOffset: &offset}, rig.List)
		if readErr != nil || part.GetIndexTotal() != int64(len(all.Schedules)) || len(part.Schedules) == 0 ||
			len(part.Schedules) > scheduleRecentEnded {
			t.Fatalf("page at %d: %v %v", offset, part, readErr)
		}
		for _, item := range part.Schedules {
			if seen[item.Id] || open[item.Id] != (offset < int64(len(open))) {
				t.Fatalf("wrong schedule at %d: %v", offset, item)
			}
			seen[item.Id] = true
			offset++
		}
	}
}

// A run whose host does not answer is held up while it is tried, and a run on another host that comes due meanwhile starts
// on time: the pass does not wait for the held one.
func TestScheduleHeldRunDoesNotHoldUpAnother(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	release := make(chan struct{})
	var once sync.Once
	releaseHeld := func() { once.Do(func() { close(release) }) }
	rig.starter.away[otherHost] = true
	rig.starter.blocked = map[string]chan struct{}{otherHost: release}
	remote := otherHost
	held := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing:    &orreryv1.ScheduleTiming{At: "2027-01-04T10:00:00Z"},
		Overrides: &orreryv1.ScheduleOverrides{Host: &remote},
	})
	free := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing: &orreryv1.ScheduleTiming{At: "2027-01-04T10:00:01Z"},
	})

	// Start from the saved schedules. A pending create wake can cancel the
	// wait that AwaitWaitOf sees just before the clock's only advance.
	rig.restart()
	entered := make(chan struct{})
	rig.starter.checking = sync.OnceFunc(func() { close(entered) })
	driver, err := clock.NewDriver(t.TempDir(), time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = driven.Close() })
	rig.cfg.Clock = driven
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); rig.Run(ctx) }()
	t.Cleanup(func() { stop(); releaseHeld(); <-done })

	// The held run is tried at once and waits on its host. Run must still wake for the run due a second later.
	waitCtx, cancelWait := context.WithTimeout(ctx, 10*time.Second)
	defer cancelWait()
	if err = driver.AwaitWaitOf(waitCtx, time.Second); err != nil {
		t.Fatalf("Run does not wait for the next due run while the held one waits: %v", err)
	}
	select {
	case <-entered:
	case <-waitCtx.Done():
		t.Fatal("the remote run did not reach its host check")
	}
	if err = driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	waittest.Until(t, nil, "the run on the local host starts while the held one waits", func() bool {
		return rig.get(free.GetId()).GetSchedule().GetStatus() == schedule.Completed
	})

	releaseHeld()
	waittest.Until(t, nil, "the held run is held up once its host answers no", func() bool {
		return rig.get(held.GetId()).GetSchedule().GetProblem() != ""
	})
	if got := rig.get(held.GetId()).GetSchedule().GetStatus(); got != schedule.Scheduled {
		t.Fatalf("held run's schedule status = %q, want it still scheduled", got)
	}
}

// A start held up on its host ends with the scheduler's shutdown: Run returns without the host answering and starts
// nothing. A scheduler started again then starts the run once, and no more.
func TestScheduleHeldStartEndsWithShutdown(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	rig.starter.away[otherHost] = true
	rig.starter.blocked = map[string]chan struct{}{otherHost: make(chan struct{})}
	remote := otherHost
	held := rig.create(alphaSession, &orreryv1.SchedulesCreateRequest{
		Timing:    &orreryv1.ScheduleTiming{At: "2027-01-04T10:00:00Z"},
		Overrides: &orreryv1.ScheduleOverrides{Host: &remote},
	})

	driver, err := clock.NewDriver(t.TempDir(), time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = driven.Close() })
	rig.cfg.Clock = driven
	entered := make(chan struct{})
	var enterOnce sync.Once
	rig.starter.checking = func() { enterOnce.Do(func() { close(entered) }) }

	waitCtx, cancelWait := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelWait()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); rig.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	select {
	case <-entered:
	case <-waitCtx.Done():
		t.Fatal("the held start never reached its host")
	}

	stop()
	select {
	case <-done:
	case <-waitCtx.Done():
		t.Fatal("Run does not return while a start is held on its host")
	}
	rig.wantStarts(0, "a held start that the shutdown ended")
	if got := rig.get(held.GetId()).GetSchedule().GetStatus(); got != schedule.Scheduled {
		t.Fatalf("held run's schedule status = %q after shutdown, want it still scheduled", got)
	}

	rig.starter.away[otherHost] = false
	rig.starter.blocked = nil
	ctx2, stop2 := context.WithCancel(t.Context())
	done2 := make(chan struct{})
	go func() { defer close(done2); rig.Run(ctx2) }()
	t.Cleanup(func() { stop2(); <-done2 })
	waittest.Until(t, nil, "the restarted scheduler starts the held run", func() bool {
		return rig.get(held.GetId()).GetSchedule().GetStatus() == schedule.Completed
	})
	stop2()
	<-done2
	rig.wantStarts(1, "the held run, started once after a restart")
}

// A conversation holds a session cron job and has made a project schedule. The owner's stop takes the job with it, as it
// always has, and archiving the conversation leaves the schedule, which starts a conversation of its own.
func TestScheduleAndSessionCronAreSeparate(t *testing.T) {
	t.Parallel()
	rig := newCronDeliverRig(t)
	dir := t.TempDir()
	creator, err := rig.m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, creator, "the first reply", func(h store.EngineHistory) bool {
		return lastState(t, h) == string(protocol.StateDone)
	})
	clk := &scheduleClock{}
	clk.at.Store(cronTestNow().Unix())
	schedules := NewSchedules(SchedulesConfig{
		Store: rig.st, Starter: rig.m, Host: testHostName, Clock: clk, Route: &fakeRouter{},
		Session: func(context.Context, string) error { return nil },
	})
	storeFireJob(t, rig.st, deliverJob(creator, cronFireJob, cronFireDaily))
	made, err := as(t.Context(), creator, &orreryv1.SchedulesCreateRequest{
		Title: "Look again", Prompt: cachePrompt, Timing: &orreryv1.ScheduleTiming{After: "10d"},
	}, schedules.Create)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	requireStoredJobs(t, rig.st, cronFireJob)

	if err = rig.m.Stop(t.Context(), creator); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	requireStoredJobs(t, rig.st)
	if err = rig.st.ArchiveRow(t.Context(), "headless", creator, cronTestNow()); err != nil {
		t.Fatalf("ArchiveRow: %v", err)
	}
	clk.at.Store(cronTestNow().AddDate(0, 0, 10).Unix())
	schedules.pass(t.Context())
	schedules.starting.Wait()
	runs, err := rig.st.ScheduleRuns(t.Context(), made.GetSchedule().GetId(), 0, 10)
	if err != nil || len(runs) != 1 || runs[0].Session == creator {
		t.Fatalf("runs = %+v (%v), want one in a conversation of its own", runs, err)
	}
	waitHistory(t, engineOf(rig.m), rig.path, runs[0].Session, "the run's reply", func(h store.EngineHistory) bool {
		return lastState(t, h) == string(protocol.StateDone)
	})
	if got := enginePromptsOf(
		t,
		historyOf(t, rig.path, creator),
	); !reflect.DeepEqual(
		got,
		[]deliveredPrompt{{Text: "hi"}},
	) {
		t.Fatalf("the creator's prompts = %+v, want only its first", got)
	}
}

func TestScheduleInheritsSolWithoutDaybreak(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	const creator = "director"
	rig.verified[creator] = true
	err := rig.st.ApplyEngine(t.Context(), []store.EngineOp{store.EngineAdd{
		ID: creator, Dir: alphaDir, State: "idle", Kind: store.KindEngine, Host: testHostName,
		Harness: "codex", Model: "gpt-6-sol+daybreak",
	}}, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	made := rig.create(creator, &orreryv1.SchedulesCreateRequest{Timing: &orreryv1.ScheduleTiming{After: "1h"}})
	if got := made.GetEffective(); got.GetHarness() != "codex" || got.GetModel() != "gpt-6-sol" {
		t.Fatalf("inherited %v", got)
	}
}

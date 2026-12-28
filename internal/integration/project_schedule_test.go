package integration_test

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/deskstream"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const experimentPrompt = "Compare the control group with the cached one and recommend whether to keep the cache."

// scheduledProject is a project whose orreryd reads a clock the test drives.
func scheduledProject(t *testing.T) (*deliveryProject, *clock.Driver) {
	t.Helper()
	t.Parallel()
	p := newPeerProject(t)
	driver := newClockDriver(t) // starts at 09:00 UTC on Tue 2026-12-08
	p.env = clockEnv(p.env, driver)
	return p, driver
}

// shownSchedule is the part of a schedule that the tools show and the journeys read.
type shownSchedule struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	NextRun   string `json:"nextRun"`
	RunCount  int64  `json:"runCount"`
	Schedules []struct {
		ID string `json:"id"`
	} `json:"schedules"`
	Runs []struct {
		Session string `json:"session"`
		Missed  int64  `json:"missed"`
	} `json:"runs"`
}

// schedules calls a schedule tool from the conversation d.
func (d *deliveryPeer) schedules(t *testing.T, tool string, input fields) shownSchedule {
	t.Helper()
	var shown shownSchedule
	raw := d.run(t, fields{"tool": tool, "input": input}, true)
	if err := json.Unmarshal([]byte(raw), &shown); err != nil {
		t.Fatalf("%s: %s: %v", tool, raw, err)
	}
	return shown
}

// noOtherConversation fails when a conversation other than the ones the test has taken is waiting, or when schedule runs
// other than want are stored.
func (p *deliveryProject) noOtherConversation(t *testing.T, want int64) {
	t.Helper()
	if got := rowCount(t, p.dbPath, "project_schedule_runs"); got != want || len(p.requests) != 0 {
		t.Fatalf("%d runs stored and %d conversations waiting, want %d and none", got, len(p.requests), want)
	}
}

func advance(t *testing.T, driver *clock.Driver, by time.Duration) {
	t.Helper()
	if err := driver.Advance(by); err != nil {
		t.Fatal(err)
	}
}

// A conversation schedules an evaluation, is archived, and orreryd is away when the time comes. The report still reaches
// the owner as an ordinary conversation, which the owner's page and tools show and which takes a reply.
func TestProjectScheduleTenDays(t *testing.T) {
	p, driver := scheduledProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	creator := p.conversation(t, "Set up the caching experiment")
	made := creator.schedules(t, "schedule_create", fields{
		"title": "Evaluate caching experiment", "prompt": experimentPrompt, "after": "10d", "timeZone": "Asia/Tokyo",
	})
	if made.NextRun != "Fri 2026-12-18 18:00 JST" {
		t.Fatalf("resolved to %q", made.NextRun)
	}
	creator.send(t, fields{"prose": "Scheduled"})
	engine := enginev1connect.NewEngineClient(p.client, "http://orrery")
	waittest.Until(t, nil, "the creator stops", func() bool {
		return p.orrery(t, "session", "stop", creator.Session).code == 0
	})
	if _, err := engine.ArchiveRow(t.Context(), connect.NewRequest(&enginev1.ArchiveRowRequest{
		Kind: "headless", Id: creator.Session,
	})); err != nil {
		t.Fatal(err)
	}
	wantExit(t, daemon.stop(t), 0)
	advance(t, driver, 11*24*time.Hour)

	daemon = p.startOrreryd(t, true)
	run := p.goalPeer(t)
	if run.Session == creator.Session || !strings.Contains(run.Prompt, experimentPrompt) || run.Cwd != p.repo {
		t.Fatalf("run = %+v", run)
	}
	desk := p.desk(t)
	run.send(t, fields{"prose": "Keep the cache: p95 fell by a third."})
	for {
		line := nextDeskLine(t, desk)
		if line.Kind == deskstream.KindNotice {
			if line.State != "done" || !strings.Contains(line.Title, run.Session[:8]) {
				t.Fatalf("notice = %+v", line)
			}
			break
		}
	}

	page := p.page(t)
	list, err := page.List(t.Context(), withHeaders(&orreryv1.SchedulesListRequest{}, guardHeaders(exampleLogin)))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Msg.GetSchedules()) != 1 {
		t.Fatalf("the page lists %v", list.Msg)
	}
	shown := list.Msg.GetSchedules()[0]
	if shown.GetId() != made.ID || shown.GetStatus() != "completed" || shown.GetProject().GetDir() != p.repo ||
		shown.GetProject().GetHost() != testHost || shown.GetPrompt() != experimentPrompt ||
		shown.GetLatestRun().GetSession() != run.Session || shown.GetLatestRun().GetTitle() != shown.GetTitle() {
		t.Fatalf("the page shows %v", shown)
	}

	wantExit(t, p.orrery(t, "session", "say", run.Session, "Now compare the error rates"), 0)
	reply := p.goalPeer(t)
	if reply.Session != run.Session || !strings.Contains(reply.Prompt, "error rates") {
		t.Fatalf("reply reached %+v", reply)
	}
	reply.send(t, fields{"prose": "Error rates are equal."})
	if _, err = engine.ArchiveRow(t.Context(), connect.NewRequest(&enginev1.ArchiveRowRequest{
		Kind: "headless", Id: run.Session,
	})); err != nil {
		t.Fatal(err)
	}
	wantExit(t, daemon.stop(t), 0)
	advance(t, driver, 30*24*time.Hour)
	daemon = p.startOrreryd(t, true)
	p.probe(t, driver, page)
	p.noOtherConversation(t, 2)
}

// A weekly schedule starts a fresh conversation each week for longer than a session cron job lasts. Its runs do not see
// each other. The agent and the page manage the same schedule.
func TestProjectScheduleWeekly(t *testing.T) {
	p, driver := scheduledProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	creator := p.conversation(t, "Look at the dashboard weekly")
	made := creator.schedules(t, "schedule_create", fields{
		"title": "Weekly look", "prompt": "Read the dashboard and report.", "cron": "0 9 * * 2", "timeZone": "UTC",
	})
	const week = 7 * 24 * time.Hour
	seen := map[string]bool{creator.Session: true}
	for number := range 3 {
		advance(t, driver, week)
		run := p.goalPeer(t)
		if seen[run.Session] || !strings.Contains(run.Prompt, "Read the dashboard") ||
			strings.Contains(run.Prompt, "secret finding") {
			t.Fatalf("run %d = %+v", number+1, run)
		}
		seen[run.Session] = true
		run.send(t, fields{"prose": "secret finding"})
	}
	got := creator.schedules(t, "schedule_get", fields{"id": made.ID})
	if len(got.Runs) != 3 || got.Status != "scheduled" || got.NextRun != "Tue 2027-01-05 09:00 UTC" {
		t.Fatalf("after three weeks = %+v", got)
	}

	page, headers := p.page(t), guardHeaders(exampleLogin)
	if _, err := page.Pause(
		t.Context(),
		withHeaders(&orreryv1.SchedulesPauseRequest{Id: made.ID}, headers),
	); err != nil {
		t.Fatal(err)
	}
	if got = creator.schedules(t, "schedule_get", fields{"id": made.ID}); got.Status != "paused" || got.NextRun != "" {
		t.Fatalf("paused on the page = %+v", got)
	}
	advance(t, driver, week)
	p.probe(t, driver, page)
	p.noOtherConversation(t, 4)
	creator.schedules(t, "schedule_control", fields{"id": made.ID, "action": "run_now"})
	byHand := p.goalPeer(t)
	byHand.send(t, fields{"prose": "Done by hand."})
	creator.schedules(t, "schedule_control", fields{"id": made.ID, "action": "cancel"})
	shown, err := page.Get(t.Context(), withHeaders(&orreryv1.SchedulesGetRequest{Id: made.ID}, headers))
	if err != nil {
		t.Fatal(err)
	}
	if schedule := shown.Msg.GetSchedule(); schedule.GetStatus() != "cancelled" || len(shown.Msg.GetRuns()) != 4 ||
		shown.Msg.GetRuns()[0].GetSession() != byHand.Session || shown.Msg.GetRuns()[0].GetTrigger() != "manual" {
		t.Fatalf("the page shows %v", shown.Msg)
	}
	advance(t, driver, week)
	p.probe(t, driver, page)
	p.noOtherConversation(t, 6)

	_, err = page.Create(t.Context(), withHeaders(&orreryv1.SchedulesCreateRequest{
		Project: &orreryv1.ScheduleProject{Dir: "/etc"}, Title: "Out of reach", Prompt: "x",
		Timing: &orreryv1.ScheduleTiming{After: "1d"},
	}, headers))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("the page scheduled outside the home directory: %v", err)
	}
	creator.send(t, fields{"prose": "Done"})
}

// orreryd is killed with the run's write held open, and again as soon as the write is stored. Neither leaves the run
// undone or does it twice.
func TestProjectScheduleKilledAroundTheLaunch(t *testing.T) {
	p, driver := scheduledProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	creator := p.conversation(t, "Schedule two checks")
	for _, after := range []string{"1h", "3h"} {
		creator.schedules(t, "schedule_create", fields{
			"title": "Check after " + after, "prompt": "Check after " + after, "after": after,
		})
	}
	creator.send(t, fields{"prose": "Scheduled"})

	holder, watcher := pgtest.Admin(t, p.dbPath), pgtest.Admin(t, p.dbPath)
	defer holder.Close()
	defer watcher.Close()
	held, err := holder.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = held.ExecContext(t.Context(), "LOCK TABLE project_schedule_runs IN EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	advance(t, driver, time.Hour)
	waittest.Until(t, nil, "the run's write reaches the store", func() bool {
		var waiting int
		if err := watcher.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_locks JOIN pg_class ON pg_class.oid = relation
			WHERE relname = 'project_schedule_runs' AND NOT granted`).
			Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		return waiting > 0
	})
	killOrreryd(t, daemon)
	if err = held.Rollback(); err != nil {
		t.Fatal(err)
	}
	p.noOtherConversation(t, 0)
	daemon = p.startOrreryd(t, true)
	first := p.goalPeer(t)
	if !strings.Contains(first.Prompt, "Check after 1h") {
		t.Fatalf("first run = %+v", first)
	}
	first.send(t, fields{"prose": "Checked"})

	advance(t, driver, 2*time.Hour)
	waittest.Until(t, nil, "the second run is stored", func() bool {
		return rowCount(t, p.dbPath, "project_schedule_runs") == 2
	})
	killOrreryd(t, daemon)
	daemon = p.startOrreryd(t, true)
	second := p.goalPeer(t)
	if !strings.Contains(second.Prompt, "Check after 3h") || second.Session == first.Session {
		t.Fatalf("second run = %+v", second)
	}
	second.send(t, fields{"prose": "Checked"})
	p.probe(t, driver, p.page(t))
	p.noOtherConversation(t, 3)
}

// A run whose directory is gone tells the owner and starts nowhere until the owner points it elsewhere.
func TestProjectScheduleUnavailable(t *testing.T) {
	p, driver := scheduledProject(t)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	creator := p.conversation(t, "Schedule in a checkout")
	desk := p.desk(t)
	missing := filepath.Join(filepath.Dir(p.repo), "gone")
	made := creator.schedules(t, "schedule_create", fields{
		"title": "Look at the checkout", "prompt": "Look.", "after": "1h", "dir": missing,
	})
	advance(t, driver, time.Hour)
	for {
		line := nextDeskLine(t, desk)
		if line.Kind == deskstream.KindNotice {
			if line.State != "failed" || !strings.Contains(line.Title, "Look at the checkout") ||
				!strings.Contains(line.Body, missing) {
				t.Fatalf("notice = %+v", line)
			}
			break
		}
	}
	p.noOtherConversation(t, 0)
	creator.schedules(t, "schedule_update", fields{"id": made.ID, "dir": ""})
	run := p.goalPeer(t)
	if run.Cwd != p.repo {
		t.Fatalf("run = %+v", run)
	}
	run.send(t, fields{"prose": "Looked"})
	creator.send(t, fields{"prose": "Done"})
	p.noOtherConversation(t, 1)
}

// desk opens the owner's desk stream and reads past its greeting.
func (p *deliveryProject) desk(t *testing.T) *bufio.Reader {
	t.Helper()
	conn, err := net.Dial("unix", deskstream.SocketPath(p.socket))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	reader := bufio.NewReader(conn)
	if hello := nextDeskLine(t, reader); hello.Kind != deskstream.KindHello {
		t.Fatalf("hello = %+v", hello)
	}
	return reader
}

// page starts serve and returns its Schedules client, which stands in for the project's page.
func (p *deliveryProject) page(t *testing.T, extra ...string) orreryv1connect.SchedulesClient {
	t.Helper()
	args := []string{"-L", p.server, "--socket", p.socket,
		"serve", "--listen", loopbackListen(t), "--push-host", servePushHost, "--allow-login", exampleLogin}
	serve := startBinary(t, "orrery", withoutEnv(p.env, clock.Env), slices.Concat(args, extra)...)
	base := "http://" + serve.serveAddr(t)
	registerServeDevices(t, base, exampleLogin)
	return orreryv1connect.NewSchedulesClient(&http.Client{}, base)
}

// probe schedules a run a minute ahead and takes it. The scheduler starts runs in the order they were due, so the next
// conversation being the probe's shows that no earlier run was left to start.
func (p *deliveryProject) probe(t *testing.T, driver *clock.Driver, page orreryv1connect.SchedulesClient) {
	t.Helper()
	const prompt = "Probe the scheduler."
	_, err := page.Create(t.Context(), withHeaders(&orreryv1.SchedulesCreateRequest{
		Project: &orreryv1.ScheduleProject{Dir: p.repo}, Title: "Probe", Prompt: prompt,
		Timing: &orreryv1.ScheduleTiming{After: "1m"},
	}, guardHeaders(exampleLogin)))
	if err != nil {
		t.Fatal(err)
	}
	advance(t, driver, time.Minute)
	run := p.goalPeer(t)
	if !strings.Contains(run.Prompt, prompt) {
		t.Fatalf("a run other than the probe started: %+v", run)
	}
	run.send(t, fields{"prose": "Probed"})
}

// The page names the selected checkout on B. Its name looks like a linked
// worktree of app, but these are two independent Git repositories.
func TestRemoteScheduleCheckout(t *testing.T) {
	p, driver := scheduledProject(t)
	main := filepath.Join(p.root, "destination", "work", "app")
	checkout := main + ".worktrees/demo"
	p.git(t, "init", "-q", main)
	p.git(t, "init", "-q", checkout)
	linked := main + "-worktrees/topic"
	p.git(t, "-C", main, "commit", "--allow-empty", "-qm", "Main")
	p.git(t, "-C", main, "worktree", "add", "--detach", linked, "HEAD")
	child := filepath.Join(linked, "src")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	followWallClock(t, driver, daemon)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	// Save while B is offline. Discard the response as if the connection
	// dropped after commit. Only the original page request survives.
	page := p.page(t, "--fleet-secret", secret)
	req := checkoutSchedule(linked)
	req.Id = "abcdef0123456789abcdef0123456789"
	if _, err := page.Create(t.Context(), guardedRequest(req)); err != nil {
		t.Fatal(err)
	}
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	waittest.Until(t, node.done, "destination heartbeat", func() bool {
		for _, r := range p.hostReports(t) {
			if r.Host == "destination" {
				return true
			}
		}
		return false
	})
	// An ordinary conversation in the selected checkout can read the saved
	// schedule even before the owner retries.
	out := p.orrery(t, "session", "start", "--host", "destination", linked, "Read the schedule")
	wantExit(t, out, 0)
	reader := p.startedConversation(t, strings.TrimSpace(out.stdout))
	if got := reader.schedules(t, "schedule_get", fields{"id": req.Id}); got.ID != req.Id || got.RunCount != 0 {
		t.Errorf("remote conversation got %+v before retry", got)
	}
	reader.send(t, fields{"prose": "Read"})
	childReq := checkoutSchedule(child)
	for i, request := range []*orreryv1.SchedulesCreateRequest{req, checkoutSchedule(checkout), childReq} {
		request.Id = p.scheduleCheckout(t, driver, page, request)
		p.noOtherConversation(t, int64(i+1))
	}
	for dir, want := range map[string]*orreryv1.SchedulesCreateRequest{
		main: req, linked: req, filepath.Join(main, "src"): childReq,
	} {
		project := &orreryv1.ScheduleProject{Host: "destination", Dir: dir}
		listed, err := page.List(t.Context(), guardedRequest(&orreryv1.SchedulesListRequest{Project: project}))
		if err != nil || !proto.Equal(listed.Msg.Project, project) || len(listed.Msg.Schedules) != 1 ||
			listed.Msg.Schedules[0].Id != want.Id || !proto.Equal(listed.Msg.Schedules[0].Project, want.Project) {
			t.Errorf("list of %s: %v, %v", dir, listed, err)
		}
	}
}

func checkoutSchedule(dir string) *orreryv1.SchedulesCreateRequest {
	return &orreryv1.SchedulesCreateRequest{
		Project: &orreryv1.ScheduleProject{Host: "destination", Dir: dir},
		Title:   "Inspect demo", Prompt: experimentPrompt,
		Timing: &orreryv1.ScheduleTiming{After: "1h"},
	}
}

func (p *deliveryProject) scheduleCheckout(
	t *testing.T,
	driver *clock.Driver,
	page orreryv1connect.SchedulesClient,
	req *orreryv1.SchedulesCreateRequest,
) string {
	t.Helper()
	ctx := t.Context()
	project, checkout := req.Project, req.Project.Dir
	made, err := page.Create(ctx, guardedRequest(req))
	id := req.Id
	if err != nil {
		if id == "" {
			t.Fatal(err)
		}
		t.Errorf("replaying %s after reconnect: %v", checkout, err)
	} else if id == "" {
		id = made.Msg.Schedule.Id
	}
	got, err := page.Get(ctx, guardedRequest(&orreryv1.SchedulesGetRequest{Id: id}))
	if err != nil {
		t.Fatal(err)
	}
	s := got.Msg.Schedule
	if made != nil && !proto.Equal(made.Msg.Schedule, s) {
		t.Errorf("Create returned %v, saved %v", made.Msg.Schedule, s)
	}
	if !proto.Equal(s.Project, project) || s.Effective.Host != project.Host || s.Effective.Dir != checkout ||
		s.Version != 1 {
		t.Errorf("saved %v, want original schedule in %v", s, project)
	}
	advance(t, driver, time.Hour)
	run := p.goalPeer(t)
	if run.Cwd != checkout || !strings.Contains(run.Prompt, experimentPrompt) {
		t.Errorf("run %s launched in %s, want %s with scheduled prompt", run.Session, run.Cwd, checkout)
	}
	witness, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	if err != nil || !slices.Contains(strings.Fields(string(witness)), run.Session) {
		t.Errorf("missing destination launch %s: %s, %v", run.Session, witness, err)
	}
	run.send(t, fields{"prose": "Inspected"})
	return id
}

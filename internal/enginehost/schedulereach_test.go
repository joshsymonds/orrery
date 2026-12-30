package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	enginev1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/holderhost"
	"github.com/joshsymonds/vada/internal/hostrelay"
	"github.com/joshsymonds/vada/internal/hosts"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/schedule"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/waittest"
)

// A conversation that a schedule started elsewhere belongs to the schedule's project. It manages that project's schedules
// and leaves those of the place it runs in alone.
func TestScheduleRunElsewhereReachesItsProject(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	elsewhere := "/srv/checkout"
	made := rig.create(alphaSession, &vadav1.SchedulesCreateRequest{
		Timing: recurring("0 10 * * *"), Overrides: &vadav1.ScheduleOverrides{Dir: &elsewhere},
	})
	there := rig.create("", &vadav1.SchedulesCreateRequest{
		Timing: recurring("0 9 * * 1"), Project: &vadav1.ScheduleProject{Dir: elsewhere},
	})
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "when due")
	run := rig.starter.starts[0].ID
	rig.verified[run] = true
	list, err := as(t.Context(), run, &vadav1.SchedulesListRequest{}, rig.List)
	if err != nil || len(list.GetSchedules()) != 1 || list.GetSchedules()[0].GetId() != made.GetId() ||
		list.GetProject().GetDir() != alphaDir || list.GetProject().GetHost() != testHostName {
		t.Fatalf("the run's list = %v, %v", list, err)
	}
	_, err = as(t.Context(), run, &vadav1.SchedulesGetRequest{Id: there.GetId()}, rig.Get)
	wantScheduleCode(t, "a schedule of the place it runs in", err, connect.CodeNotFound)

	// What the run schedules inherits where the run executes, and stays in the project.
	next := rig.create(run, &vadav1.SchedulesCreateRequest{Timing: &vadav1.ScheduleTiming{After: "1d"}})
	if next.GetProject().GetDir() != alphaDir || next.GetProject().GetHost() != testHostName ||
		next.GetEffective().GetDir() != elsewhere || next.GetInherited().GetDir() != elsewhere {
		t.Fatalf("made by the run = %v", next)
	}
	// The page shows the run under the place it runs in, and may schedule from it there.
	shown := rig.create("", &vadav1.SchedulesCreateRequest{
		Creator: run, Project: &vadav1.ScheduleProject{Dir: elsewhere}, Timing: &vadav1.ScheduleTiming{After: "1d"},
	})
	if shown.GetProject().GetDir() != elsewhere || shown.GetEffective().GetDir() != elsewhere {
		t.Fatalf("made on the page of the place it runs in = %v", shown)
	}
	if _, err = as(t.Context(), run, &vadav1.SchedulesCancelRequest{Id: made.GetId()}, rig.Cancel); err != nil {
		t.Fatalf("the run cancels its own schedule: %v", err)
	}
	if got := rig.get(made.GetId()).GetSchedule(); got.GetStatus() != schedule.Cancelled {
		t.Fatalf("after the cancel = %v", got)
	}
}

// callWith calls method with msg and header.
func callWith[Req, Resp any](
	ctx context.Context, header map[string]string, msg *Req,
	method func(context.Context, *connect.Request[Req]) (*connect.Response[Resp], error),
) (*Resp, error) {
	req := connect.NewRequest(msg)
	for name, value := range header {
		req.Header().Set(name, value)
	}
	resp, err := method(ctx, req)
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// Vada cannot see what a conversation in a tmux pane runs, so its schedule names a harness and a model rather than take
// the default in silence.
func TestScheduleFromAPaneNamesItsModel(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	panes := []store.Pane{{ID: "pane", Pane: "%3", Fields: store.Fields{Dir: alphaDir}}}
	if err := rig.st.SyncServer(t.Context(), testHostName, "-L vada", panes, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	header := map[string]string{
		protocol.HeaderTmux:     "/tmp/tmux-1000/vada,1,0",
		protocol.HeaderTmuxPane: "%3",
		protocol.HeaderHost:     testHostName,
	}
	harness, model := "codex", "gpt-5.1"
	create := func(overrides *vadav1.ScheduleOverrides) (*vadav1.SchedulesCreateResponse, error) {
		return callWith(t.Context(), header, &vadav1.SchedulesCreateRequest{
			Title: "x", Prompt: "x", Timing: recurring("0 9 * * 1"), Overrides: overrides,
		}, rig.Create)
	}
	for _, overrides := range []*vadav1.ScheduleOverrides{nil, {Model: &model}, {Harness: &harness}} {
		_, err := create(overrides)
		wantScheduleCode(t, fmt.Sprintf("a create with %v", overrides), err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "harness and model") {
			t.Errorf("refusal = %v, want it to ask for them", err)
		}
	}
	made, err := create(&vadav1.ScheduleOverrides{Harness: &harness, Model: &model})
	if err != nil || made.GetSchedule().GetEffective().GetHarness() != harness ||
		made.GetSchedule().GetEffective().GetModel() != model || made.GetSchedule().GetProject().GetDir() != alphaDir {
		t.Fatalf("made from the pane = %v, %v", made, err)
	}
}

// relayWhoIs says that every address is the node of otherHost, signed in as the relay's own login.
type relayWhoIs struct{}

func (relayWhoIs) WhoIs(context.Context, string) (*apitype.WhoIsResponse, error) {
	return &apitype.WhoIsResponse{
		Node: &tailcfg.Node{Name: otherHost + "."}, UserProfile: &tailcfg.UserProfile{LoginName: "me@example.com"},
	}, nil
}

// relayed returns a Schedules client whose calls reach the rig through the controller's relay, as calls that the node of
// otherHost forwards do.
func (r *scheduleRig) relayed() vadav1connect.SchedulesClient {
	r.t.Helper()
	relay, err := hostrelay.Listen(r.t.Context(), hostrelay.Config{
		Address:  "127.0.0.1:0",
		Hosts:    []hosts.Host{{Name: otherHost, Address: otherHost + ":1"}},
		WhoIs:    relayWhoIs{},
		Sessions: r.st,
		Handler:  NewHandler(ServeConfig{Schedules: r.Schedules}),
		Secret:   relaySecret,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	ctx, stop := context.WithCancel(r.t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(ctx) }()
	client := &http.Client{Transport: &http.Transport{}}
	r.t.Cleanup(func() {
		client.CloseIdleConnections()
		stop()
		if serveErr := <-served; serveErr != nil {
			r.t.Error(serveErr)
		}
	})
	return vadav1connect.NewSchedulesClient(client, "http://"+relay.Addr().String())
}

const relaySecret = "relay test secret"

// A conversation on another host is known by what its node vouches for: the pane it runs in, or its session. A directory
// it names is on its own host. A run that a schedule placed there still belongs to the schedule's project.
func TestScheduleCallersOnAnotherHost(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	panes := []store.Pane{{ID: "pane", Pane: "%3", Fields: store.Fields{Dir: alphaDir}}}
	if err := rig.st.SyncServer(t.Context(), otherHost, "-L vada", panes, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	remote := otherHost
	made := rig.create(alphaSession, &vadav1.SchedulesCreateRequest{
		Timing: recurring("0 10 * * *"), Overrides: &vadav1.ScheduleOverrides{Host: &remote},
	})
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "when due")
	run := rig.starter.starts[0].ID
	// Nothing on the other host is a process that the controller can check.
	rig.cfg.Owner = func(context.Context) bool { return false }
	client := rig.relayed()

	pane := map[string]string{
		protocol.HeaderSecret:   relaySecret,
		protocol.HeaderTmux:     "/tmp/tmux-1000/vada,1,0",
		protocol.HeaderTmuxPane: "%3",
	}
	here := &vadav1.SchedulesListRequest{Project: &vadav1.ScheduleProject{Dir: alphaDir}}
	_, err := callWith(t.Context(), pane, here, client.List)
	wantScheduleCode(t, "a pane its node does not vouch for", err, connect.CodePermissionDenied)
	pane["Vada-Verified-Pane"] = "%3"
	list, err := callWith(t.Context(), pane, here, client.List)
	if err != nil || list.GetProject().GetHost() != otherHost || list.GetProject().GetDir() != alphaDir ||
		len(list.GetSchedules()) != 0 {
		t.Fatalf("list from the pane = %v, %v, want none of %s on %s", list, err, alphaDir, otherHost)
	}

	session := map[string]string{
		protocol.HeaderSecret: relaySecret, protocol.HeaderSession: run, "Vada-Verified-Session": run,
	}
	list, err = callWith(t.Context(), session, &vadav1.SchedulesListRequest{}, client.List)
	if err != nil || list.GetProject().GetHost() != testHostName || len(list.GetSchedules()) != 1 {
		t.Fatalf("list from the run = %v, %v, want the project of its schedule", list, err)
	}
	cancelled, err := callWith(t.Context(), session, &vadav1.SchedulesCancelRequest{Id: made.GetId()}, client.Cancel)
	if err != nil || cancelled.GetSchedule().GetStatus() != schedule.Cancelled {
		t.Fatalf("the run cancels its own schedule: %v, %v", cancelled, err)
	}
}

// countingRuns counts the reads of runs.
type countingRuns struct {
	*store.Store
	reads atomic.Int64
}

func (c *countingRuns) ScheduleRuns(
	ctx context.Context,
	id string,
	before int64,
	limit int32,
) ([]store.ScheduleRun, error) {
	c.reads.Add(1)
	return c.Store.ScheduleRuns(ctx, id, before, limit)
}

func (c *countingRuns) LatestScheduleRuns(ctx context.Context, ids []string) (map[string]store.ScheduleRun, error) {
	c.reads.Add(1)
	return c.Store.LatestScheduleRuns(ctx, ids)
}

// A list reads its schedules' newest runs together, however many schedules there are.
func TestScheduleListReadsRunsOnce(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	const schedules = 12
	for i := range schedules {
		id := rig.create(alphaSession, &vadav1.SchedulesCreateRequest{
			Title: fmt.Sprintf("Look %d", i), Timing: recurring("0 9 * * 1"),
		}).GetId()
		for range i % 3 {
			if _, err := as(t.Context(), "", &vadav1.SchedulesRunNowRequest{Id: id}, rig.RunNow); err != nil {
				t.Fatal(err)
			}
		}
	}
	counting := &countingRuns{Store: rig.st}
	rig.cfg.Store = counting
	list, err := as(t.Context(), "", &vadav1.SchedulesListRequest{}, rig.List)
	if err != nil || len(list.GetSchedules()) != schedules {
		t.Fatalf("list = %v, %v", list, err)
	}
	if got := counting.reads.Load(); got != 1 {
		t.Errorf("a list of %d schedules read runs %d times, want once", schedules, got)
	}
	for _, listed := range list.GetSchedules() {
		if listed.GetLatestRun().GetNumber() != listed.GetRunCount() {
			t.Errorf("%s has %d runs and shows run %d as its newest", listed.GetTitle(), listed.GetRunCount(),
				listed.GetLatestRun().GetNumber())
		}
	}
}

// The page's schedules run only where the page could start a conversation: the folder checked is the one the run uses, on
// the host it uses. A conversation's own schedules and the folder a conversation already runs in have no such bound.
func TestSchedulePageIsHeldToItsFolders(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	rig.outside[otherHost+":"+alphaDir] = true
	rig.outside[testHostName+":"+betaDir] = true
	const worktree, gammaDir = "dddddddddddddddddddddddddddddddd", "/home/me/gamma"
	rig.outside[testHostName+":"+gammaDir] = true
	rig.starter.linked = map[string]string{betaDir + ".worktrees/x": betaDir, gammaDir + ".worktrees/topic": gammaDir}
	if err := rig.st.ApplyEngine(t.Context(), []store.EngineOp{store.EngineAdd{
		ID: worktree, Dir: gammaDir + ".worktrees/topic", State: "idle", Kind: store.KindEngine, Host: testHostName,
	}}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	remote, beta, checkout, none := otherHost, betaDir, "/srv/checkout", ""
	page := map[string]string{protocol.HeaderPage: "1"}
	project := func(host, dir string) *vadav1.ScheduleProject {
		return &vadav1.ScheduleProject{Host: host, Dir: dir}
	}
	create := func(header map[string]string, msg *vadav1.SchedulesCreateRequest) (*vadav1.Schedule, error) {
		msg.Title, msg.Prompt, msg.Timing = "Look", "Look.", recurring("0 9 * * *")
		resp, err := callWith(t.Context(), header, msg, rig.Create)
		return resp.GetSchedule(), err
	}
	for name, tc := range map[string]struct {
		msg  *vadav1.SchedulesCreateRequest
		pass bool
	}{
		"its own folder":              {&vadav1.SchedulesCreateRequest{Project: project("", alphaDir)}, true},
		"a folder outside":            {&vadav1.SchedulesCreateRequest{Project: project("", betaDir)}, false},
		"a worktree of one outside":   {&vadav1.SchedulesCreateRequest{Project: project("", betaDir+".worktrees/x")}, false},
		"a conversation's own folder": {&vadav1.SchedulesCreateRequest{Creator: betaSession}, true},
		// Its runs use the project's folder, which is not the one it runs in.
		"the project of a worktree's conversation": {&vadav1.SchedulesCreateRequest{Creator: worktree}, false},
		"the project's path on another host": {&vadav1.SchedulesCreateRequest{
			Project: project("", alphaDir), Overrides: &vadav1.ScheduleOverrides{Host: &remote},
		}, false},
		"a conversation's folder on another host": {&vadav1.SchedulesCreateRequest{
			Creator: alphaSession, Overrides: &vadav1.ScheduleOverrides{Host: &remote},
		}, false},
		"a folder of another host": {&vadav1.SchedulesCreateRequest{
			Creator: alphaSession, Overrides: &vadav1.ScheduleOverrides{Host: &remote, Dir: &checkout},
		}, true},
		"another folder": {&vadav1.SchedulesCreateRequest{
			Creator: alphaSession, Overrides: &vadav1.ScheduleOverrides{Dir: &beta},
		}, false},
	} {
		if made, err := create(page, tc.msg); tc.pass != (err == nil) ||
			!tc.pass && connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, %v", name, made, err)
		}
	}

	kept, err := create(page, &vadav1.SchedulesCreateRequest{
		Project: project("", alphaDir), Overrides: &vadav1.ScheduleOverrides{Host: &remote, Dir: &checkout},
	})
	if err != nil {
		t.Fatal(err)
	}
	update := func(header map[string]string, overrides *vadav1.ScheduleOverrides) error {
		_, updateErr := callWith(t.Context(), header, &vadav1.SchedulesUpdateRequest{
			Id: kept.GetId(), Overrides: overrides,
		}, rig.Update)
		return updateErr
	}
	wantScheduleCode(t, "dropping the directory for the page", update(page, &vadav1.ScheduleOverrides{Dir: &none}),
		connect.CodeInvalidArgument)
	if got := rig.get(kept.GetId()).GetSchedule(); got.GetVersion() != kept.GetVersion() {
		t.Fatalf("a refused edit stored %v", got)
	}
	if err = update(nil, &vadav1.ScheduleOverrides{Dir: &none}); err != nil {
		t.Fatalf("the owner's own shell: %v", err)
	}
}

// The bound follows the place that runs execute in. An edit that leaves the place alone keeps what was stored, so the page
// can move a conversation's schedule to another model, and a tool that does the same frees no run that the page placed.
func TestScheduleEditKeepsTheBoundOfItsPlace(t *testing.T) {
	t.Parallel()
	page := map[string]string{protocol.HeaderPage: "1"}
	model, harness, here, away := "opus", "codex", testHostName, otherHost
	for name, tc := range map[string]struct {
		msg       *vadav1.SchedulesCreateRequest
		editor    map[string]string
		overrides *vadav1.ScheduleOverrides
		away      bool
		starts    int
	}{
		"the page changes the model": {
			&vadav1.SchedulesCreateRequest{Creator: betaSession}, page,
			&vadav1.ScheduleOverrides{Model: &model}, false, 1,
		},
		"the page changes the harness": {
			&vadav1.SchedulesCreateRequest{Creator: betaSession}, page,
			&vadav1.ScheduleOverrides{Harness: &harness}, false, 1,
		},
		"the page names the host it runs on": {
			&vadav1.SchedulesCreateRequest{Creator: betaSession}, page,
			&vadav1.ScheduleOverrides{Host: &here}, false, 1,
		},
		"the page changes the model while the host is away": {
			&vadav1.SchedulesCreateRequest{Creator: betaSession}, page,
			&vadav1.ScheduleOverrides{Model: &model}, true, 1,
		},
		"a tool changes the model of what the page placed": {
			&vadav1.SchedulesCreateRequest{Project: &vadav1.ScheduleProject{Host: away, Dir: "/etc"}}, nil,
			&vadav1.ScheduleOverrides{Model: &model}, true, 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rig := newScheduleRig(t)
			rig.outside[testHostName+":"+betaDir] = true
			rig.outside[otherHost+":/etc"] = true
			rig.starter.away[testHostName], rig.starter.away[otherHost] = tc.away, tc.away
			tc.msg.Title, tc.msg.Prompt, tc.msg.Timing = "Look", "Look.", &vadav1.ScheduleTiming{After: "1h"}
			made, err := callWith(t.Context(), page, tc.msg, rig.Create)
			if err != nil {
				t.Fatalf("create: %v", err)
			}
			id := made.GetSchedule().GetId()
			if _, err = callWith(t.Context(), tc.editor, &vadav1.SchedulesUpdateRequest{
				Id: id, Overrides: tc.overrides,
			}, rig.Update); err != nil {
				t.Fatalf("edit: %v", err)
			}
			clear(rig.starter.away)
			rig.fire("2027-01-04T10:00:00Z")
			got := rig.get(id).GetSchedule()
			rig.wantStarts(tc.starts, got.GetProblem())
			if tc.starts == 0 {
				if !strings.Contains(got.GetProblem(), "/etc is not the page's") {
					t.Fatalf("schedule = %v, want it held up", got)
				}
				return
			}
			start := rig.starter.starts[0]
			if start.Dir != betaDir || tc.overrides.Model != nil && start.Model != model ||
				tc.overrides.Harness != nil && start.Harness != harness {
				t.Fatalf("started = %+v", start)
			}
		})
	}
}

// Work on a host that is away is saved at once. Its folder is judged when the run is due, on the host, and the run starts
// in the folder that the host resolved.
func TestSchedulePageSavesForAnAwayHost(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	rig.starter.away[otherHost] = true
	page := map[string]string{protocol.HeaderPage: "1"}
	create := func(dir string) string {
		t.Helper()
		made, err := callWith(t.Context(), page, &vadav1.SchedulesCreateRequest{
			Project: &vadav1.ScheduleProject{Host: otherHost, Dir: dir}, Title: dir, Prompt: "Look.",
			Timing: &vadav1.ScheduleTiming{After: "1h"},
		}, rig.Create)
		if err != nil {
			t.Fatalf("create on a host that is away: %v", err)
		}
		return made.GetSchedule().GetId()
	}
	inside, outside := create("/srv/link/alpha"), create("/etc")
	delete(rig.starter.away, otherHost)
	rig.outside[otherHost+":/etc"] = true
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "one of the two may start")
	if start := rig.starter.starts[0]; start.Host != otherHost || start.Dir != "/srv/real/alpha" {
		t.Fatalf("started = %+v", start)
	}
	if got := rig.get(inside).GetSchedule(); got.GetStatus() != schedule.Completed {
		t.Fatalf("the admitted one = %v", got)
	}
	got := rig.get(outside).GetSchedule()
	if !strings.Contains(got.GetProblem(), "/etc is not the page's") || got.GetStatus() != schedule.Scheduled {
		t.Fatalf("the other = %v, want it held up", got)
	}
}

// folderWork answers check_folder Work as a host whose one root is root.
type folderWork struct {
	PaneWork
	root string
	err  error
}

func (w folderWork) Call(_ context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	folder, err := node.CheckFolder([]string{w.root}, work.GetCheckFolder().GetDir())
	if err != nil {
		return &fleetv1.Result{Detail: err.Error()}, w.err
	}
	return &fleetv1.Result{Ok: true, Folder: folder}, w.err
}

type removedCheckout struct{}

func (removedCheckout) Project(
	_ context.Context,
	req *connect.Request[enginev1.ProjectRequest],
) (*connect.Response[enginev1.ProjectResponse], error) {
	key := "old"
	if dir := req.Msg.Directories[0]; dir.Checked && dir.Checkout == "" && dir.Root == "" {
		key = "ordinary"
	}
	return connect.NewResponse(&enginev1.ProjectResponse{DirectoryKeys: []string{key}}), nil
}

// PageFolders judges a folder on the controller against the home directory and on another host by that host's answer.
func TestPageFoldersAdmit(t *testing.T) {
	t.Parallel()
	home, root := t.TempDir(), t.TempDir()
	for _, dir := range []string{filepath.Join(home, "alpha"), filepath.Join(root, "alpha")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(home, "link")
	if err := os.Symlink(filepath.Join(root, "alpha"), link); err != nil {
		t.Fatal(err)
	}
	remote := newScheduleAwayHost()
	remote.Flip(true)
	folders := PageFolders{
		Controller: testHostName, Home: home, Work: folderWork{root: root},
		Hosts: map[string]holderhost.Host{otherHost: remote},
	}
	admit := func(host, dir string) (string, error) { return folders.Admit(t.Context(), host, dir) }
	for _, tc := range []struct{ host, dir, want string }{
		{testHostName, filepath.Join(home, "alpha"), filepath.Join(home, "alpha")},
		{testHostName, filepath.Join(root, "alpha"), ""},
		{testHostName, link, ""},
		{testHostName, filepath.Join(home, "gone"), ""},
		{otherHost, link, filepath.Join(root, "alpha")},
		{otherHost, filepath.Join(home, "alpha"), ""},
	} {
		got, err := admit(tc.host, tc.dir)
		if got != tc.want || (err != nil) != (tc.want == "") || err != nil && !errors.Is(err, ErrBadDir) {
			t.Errorf("Admit(%s, %s) = %q, %v, want %q", tc.host, tc.dir, got, err, tc.want)
		}
	}
	guard := projectGuard{expected: "old", threads: removedCheckout{}}
	if got, err := folders.admit(t.Context(), otherHost, link, guard); err == nil || got != "" {
		t.Errorf("accepted stale checkout: %q, %v", got, err)
	}
	guard.expected = "ordinary"
	if got, err := folders.admit(
		t.Context(),
		otherHost,
		link,
		guard,
	); err != nil ||
		got != filepath.Join(root, "alpha") {
		t.Errorf("ordinary folder: %q, %v", got, err)
	}
	folders.Work = folderWork{root: root, err: connect.NewError(connect.CodeUnavailable, errors.New("offline"))}
	if _, err := admit(otherHost, link); !errors.Is(err, ErrHostUnreachable) {
		t.Errorf("a host that goes away while asked: %v", err)
	}
	remote.Flip(false)
	folders.Work = nil
	if _, err := admit(otherHost, link); !errors.Is(err, ErrHostUnreachable) {
		t.Errorf("a host that is away: %v", err)
	}
	rootLink := filepath.Join(home, "root")
	if err := os.Symlink("/", rootLink); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", ".", "/", rootLink} {
		folders.Home = invalid
		if _, err := admit(testHostName, root); !errors.Is(err, ErrBadDir) {
			t.Errorf("a home that holds everything: %v", err)
		}
	}
}

// A resolver judges every selection by the routing it read first, so a list reads routing.toml once.
func TestSelectionResolverReadsRoutingOnce(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	m := newHostedManager(t, Config{
		Shell: "/bin/sh", Claude: "claude", Environ: []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, Now: fixedClock,
	})
	rolesPath, err := roles.Path(m.getenv)
	if err != nil {
		t.Fatal(err)
	}
	route := func(native string) {
		t.Helper()
		if err = os.MkdirAll(filepath.Dir(rolesPath), 0o700); err != nil {
			t.Fatal(err)
		}
		text := "[models]\n\"chatgpt/fast\" = \"" + native + "\"\n"
		if err = os.WriteFile(filepath.Join(filepath.Dir(rolesPath), "routing.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	selection := schedule.Selection{Dir: home, Harness: "claude", Model: "chatgpt/fast"}
	resolve := m.SelectionResolver()
	for _, native := range []string{"gpt-5.1", "gpt-5.2"} {
		route(native)
		got, resolveErr := resolve(selection)
		if resolveErr != nil || got.Harness != roles.HarnessCodex || got.Model != "gpt-5.1" {
			t.Fatalf("with %s routed = %+v, %v, want the first reading", native, got, resolveErr)
		}
	}
	if got, resolveErr := m.ResolveSelection(selection); resolveErr != nil || got.Model != "gpt-5.2" {
		t.Fatalf("a new resolution = %+v, %v", got, resolveErr)
	}
}

type disconnectedFolder struct {
	PaneWork
	remote *scheduleAwayHost
}

func (w disconnectedFolder) Call(ctx context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	w.remote.Flip(false)
	synctest.Wait()
	return nil, ctx.Err()
}

// A keyed start outlives its RPC. Losing the node before folder admission
// must release the key so the owner can retry on a different host.
func TestPageFoldersDisconnect(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		remote := newScheduleAwayHost()
		remote.Flip(true)
		folders := PageFolders{
			Hosts: map[string]holderhost.Host{otherHost: remote},
			Work:  disconnectedFolder{remote: remote},
		}
		if _, err := folders.Admit(
			context.WithoutCancel(t.Context()),
			otherHost,
			"/workspace",
		); !errors.Is(
			err,
			ErrHostUnreachable,
		) {
			t.Fatal(err)
		}
	})
}

type stalledFolder struct {
	PaneWork
	entered chan struct{}
}

func (w stalledFolder) Call(ctx context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	close(w.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestStartAbandonsStalledFolder(t *testing.T) {
	t.Parallel()
	m, path := newTestManager(t, fakeClaudePath(t))
	remote := newScheduleAwayHost()
	remote.Flip(true)
	defer remote.Flip(false)
	work := stalledFolder{entered: make(chan struct{})}
	m.hosts[otherHost] = remote
	m.placement = NewPlacement(PlacementConfig{
		Controller: testHostName, Default: otherHost,
		Hosts: map[string]Reacher{otherHost: fakePlacementHost{reachable: true}},
	})
	m.folders = PageFolders{Hosts: m.hosts, Work: work}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := StartRequest{ID: chosenID, Dir: t.TempDir(), Prompt: "hi"}
	done := make(chan error, 1)
	go func() {
		_, err := m.Start(ctx, req)
		done <- err
	}()
	receive(t, work.entered)
	m.attemptMu.Lock()
	finished := m.attempts[attemptKey{session: chosenID}].done
	m.attemptMu.Unlock()
	cancel()
	if err := receive(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-finished:
	case <-guard:
		t.Fatal("stalled folder still holds the start key after cancellation")
	}
	req.Host = testHostName
	if id, err := m.Start(t.Context(), req); err != nil || id != chosenID {
		t.Fatalf("retry on controller: %s %v", id, err)
	}
	// A keyed start returns before the holder is running. Wait for the
	// actual retry before tearing down the session and its directory.
	waitHistory(t, engineOf(m), path, chosenID, "the retry on the controller", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1") && h.State == "done"
	})
	if err := m.Stop(t.Context(), chosenID); err != nil {
		t.Fatal(err)
	}
}

// Only a genuine linked worktree shares the primary's schedule permissions.
// Even then, selecting a checkout on the page selects the actual run directory.
func TestScheduleCheckoutReach(t *testing.T) {
	t.Parallel()
	rig := newScheduleRig(t)
	ctx := t.Context()
	original := stepGitTestRepo(t)
	repo := filepath.Join(t.TempDir(), "team-worktrees", "alice", "app")
	if err := os.MkdirAll(filepath.Dir(repo), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(original, repo); err != nil {
		t.Fatal(err)
	}
	linked, other := repo+".worktrees/topic", repo+".worktrees/demo"
	// An existing schedule saved before registration was visible has the raw
	// checkout as its stored project. Overrides change only the run location.
	page := map[string]string{protocol.HeaderPage: "1"}
	req := &vadav1.SchedulesCreateRequest{
		Id: chosenID, Project: &vadav1.ScheduleProject{Host: testHostName, Dir: linked},
		Title: "Before verification", Prompt: cachePrompt, Timing: recurring("0 10 * * *"),
		Overrides: &vadav1.ScheduleOverrides{Dir: &other},
	}
	if _, err := callWith(ctx, page, req, rig.Create); err != nil {
		t.Fatal(err)
	}
	rig.restart()
	stepGitTestRun(t, repo, "worktree", "add", "--detach", linked, "HEAD")
	stepGitTestRun(t, repo, "init", "-q", other)
	copied := repo + ".worktrees/copied"
	marker, err := os.ReadFile(filepath.Join(linked, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	stepGitTestWrite(t, copied, ".git", string(marker))
	checkouts := map[string]string{"main": repo, "topic": linked, "demo": other, "copied": copied}
	sessions := make([]store.EngineOp, 0, len(checkouts))
	for id, dir := range checkouts {
		sessions = append(
			sessions,
			store.EngineAdd{ID: id, Dir: dir, Host: testHostName, Kind: store.KindEngine, State: "idle"},
		)
		rig.verified[id] = true
	}
	if err := rig.st.ApplyEngine(ctx, sessions, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	checkSaved := func(session string, reachable bool) {
		t.Helper()
		got, err := as(ctx, session, &vadav1.SchedulesGetRequest{Id: chosenID}, rig.Get)
		if !reachable {
			wantScheduleCode(t, session+" reading saved checkout", err, connect.CodeNotFound)
			return
		}
		if err != nil || got.Schedule.Project.Dir != linked || got.Schedule.Effective.Dir != other {
			t.Errorf("%s reading saved checkout: %v, %v", session, got, err)
		}
	}
	checkSaved("topic", true)
	checkSaved("main", true)
	checkSaved("demo", false)
	checkSaved("copied", false)
	delete(checkouts, "copied")
	for _, project := range []*vadav1.ScheduleProject{{Host: testHostName, Dir: other}, {Host: otherHost, Dir: linked}} {
		_, err := callWith(ctx, page, &vadav1.SchedulesCreateRequest{Id: chosenID, Project: project}, rig.Create)
		wantScheduleCode(t, "unrelated ID collision", err, connect.CodeInvalidArgument)
	}
	rig.fire("2027-01-04T10:00:00Z")
	rig.wantStarts(1, "overridden run")
	run := rig.starter.starts[0]
	if run.Dir != other {
		t.Fatalf("override launched in %s, want %s", run.Dir, other)
	}
	rig.verified[run.ID] = true
	for _, dir := range []string{linked, other} {
		req := &vadav1.SchedulesCreateRequest{
			Project: &vadav1.ScheduleProject{Host: testHostName, Dir: dir},
			Title:   "Read", Prompt: cachePrompt, Timing: recurring("0 10 * * *"),
		}
		made, err := callWith(ctx, page, req, rig.Create)
		if err != nil {
			t.Fatal(err)
		}
		row := rig.get(made.Schedule.Id).Schedule
		if row.Project.Dir != dir || row.Effective.Dir != dir {
			t.Errorf("selected %s, read back %v", dir, row)
		}
		for id := range checkouts {
			_, err = as(ctx, id, &vadav1.SchedulesGetRequest{Id: row.Id}, rig.Get)
			if (dir == other) == (id == "demo") {
				if err != nil {
					t.Errorf("%s cannot reach %s: %v", id, dir, err)
				}
			} else {
				wantScheduleCode(t, id+" reading "+dir, err, connect.CodeNotFound)
			}
		}
		if dir == linked {
			for _, session := range []string{"topic", "main", run.ID} {
				skip := int64(1)
				list, listErr := as(ctx, session, &vadav1.SchedulesListRequest{IndexOffset: &skip}, rig.List)
				if listErr != nil || list.GetIndexTotal() != 2 || len(list.GetSchedules()) != 1 {
					t.Errorf("%s paged index over both checkouts: %v, %v", session, list, listErr)
				}
			}
			// Unlinking ends shared access but preserves each saved receipt.
			stepGitTestRun(t, repo, "worktree", "remove", linked)
			checkSaved("main", false)
			checkSaved("topic", true)
			req.Id = row.Id
			retry, e := callWith(ctx, page, req, rig.Create)
			if e != nil || retry.GetSchedule().GetEffective().GetDir() != linked {
				t.Errorf("replay after unlink: %v, %v", retry, e)
			}
			_, e = as(ctx, "topic", &vadav1.SchedulesGetRequest{Id: row.Id}, rig.Get)
			wantScheduleCode(t, "unlinked checkout", e, connect.CodeNotFound)
		}
	}
	_, err = as(ctx, "demo", &vadav1.SchedulesListRequest{Project: &vadav1.ScheduleProject{Dir: repo}}, rig.List)
	wantScheduleCode(t, "demo listing main", err, connect.CodePermissionDenied)
}

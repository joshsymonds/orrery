package delivery

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	api "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestThreadAliases(t *testing.T) {
	y := newYard(t)
	main := y.repo
	y.agree()
	linked := y.target("work")
	y.git("worktree", "add", "-q", "--detach", linked, y.base)
	y.repo = linked
	y.design("list", y.base, y.to("app"))
	y.tell("list", "demo", &v1.ShippingInstruction{Text: "Wait for demo", Hold: true})
	ctx := t.Context()
	for id, path := range map[string]string{"main": main, "linked": linked} {
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(path, alias); err != nil {
			t.Fatal(err)
		}
		if err := y.db.ApplyEngine(
			ctx,
			[]store.EngineOp{store.EngineAdd{ID: id, Dir: path}, store.EngineAdd{ID: id + "alias", Dir: alias}},
			time.Now(),
		); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := y.Project(ctx, connect.NewRequest(&v1.ProjectRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows.Msg.Threads) != 2 || !strings.Contains(rows.Msg.Threads[1].RoleStatus, "Wait for demo") {
		t.Fatal(rows.Msg)
	}
	for _, id := range []string{"main", "mainalias", "linked", "linkedalias"} {
		if rows.Msg.Repositories[id] != (projectLocation{dir: main}).key() ||
			rows.Msg.Threads[1].RepositoryId != rows.Msg.Repositories[id] {
			t.Error(rows.Msg)
		}
	}
}

func TestThreadSchedulerIndependent(t *testing.T) {
	t.Parallel()
	y := newStoreYard(t)
	ctx := t.Context()
	if err := y.db.SaveDeliveryVersion(
		ctx,
		store.DeliveryRecord{ID: "shipping/damaged", Version: 1, Data: []byte{0x80}},
		nil,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	web, phone, _ := threadClients(t, y, true)
	for _, client := range []threadClient{web, phone} {
		rows := client.list(t)
		if len(rows) != 1 || rows[0].Id != schedulerID() {
			t.Fatal("Scheduler not discoverable", rows)
		}
	}
	result, err := y.Project(ctx, connect.NewRequest(&v1.ProjectRequest{Id: schedulerID()}))
	if err != nil || len(result.Msg.Threads) != 1 || result.Msg.Threads[0].ServiceRole != "scheduler" {
		t.Fatal(result, err)
	}
}

func TestThreadPanes(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	data, err := proto.Marshal(
		&fleetv1.Heartbeat{
			Panes: []*fleetv1.HostPane{{Pane: &public.Pane{Id: "%3", Cwd: y.repo, ClaudeSession: "claude"}}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = y.db.SaveHostReport(ctx, "local", time.Now(), data); err != nil {
		t.Fatal(err)
	}
	web, _, _ := threadClients(t, y, true)
	list := web.list(t)
	if len(list) != 2 || list[1].ServiceRole != "shipper" || list[1].RepositoryId == "" {
		t.Fatal(list)
	}
	req := connect.NewRequest(&public.PanesListRequest{})
	web.headers(req)
	panes, err := api.NewPanesClient(http.DefaultClient, web.origin).List(ctx, req)
	if err != nil || len(panes.Msg.Panes) != 1 || panes.Msg.Panes[0].RepositoryId != list[1].RepositoryId {
		t.Fatal(panes, err)
	}
	if err = y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "mixed", Dir: y.repo}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	if both := web.list(t); len(both) != 3 || both[2].RepositoryId != list[1].RepositoryId {
		t.Fatal(both)
	}
}

func TestThreadQuotedExample(t *testing.T) {
	for _, text := range []string{"Example:'lift that one'", "Example:’lift that one’", "Example:'Give me builder'"} {
		if !quotedTurn(text) {
			t.Errorf("accepted %q", text)
		}
	}
	if quotedTurn("I’ll need this held until I'm ready") {
		t.Fatal("contraction")
	}
}

func TestThreadDelayedFollowup(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	ctx := t.Context()
	web, phone, _ := threadClients(t, y, true)
	watch := phone.open(t, id)
	nextThread(t, watch)
	for seq, msg := range []string{"seen", "other", "delayed", "missing"} {
		if msg == "other" {
			y.tell("list", "gone", &v1.ShippingInstruction{Text: "withdraw A", Withdraw: "demo"})
			y.tell("list", "new", &v1.ShippingInstruction{Text: "Wait for demo B", Hold: true})
		}
		var err error
		if seq < 2 {
			err = web.say(ctx, id, msg, "Why is publication held?", int64(seq+1))
		} else {
			anchor := ""
			if seq == 2 {
				anchor = "seen"
			}
			err = phone.follow(ctx, id, msg, "lift that one", int64(seq-1), anchor)
		}
		if err != nil {
			t.Fatal(err)
		}
		var reply string
		for reply == "" {
			for _, item := range nextThread(t, watch).Items {
				if item.Kind == "reply" {
					reply = item.Text
				}
			}
		}
		if seq >= 2 && (!strings.Contains(reply, "No change") || len(y.state("list").Instructions) != 3) {
			t.Fatal(msg, reply)
		}
	}
}

func TestThreadProjectedChanges(t *testing.T) {
	y := newYard(t)
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	id := threadHold(t, y)
	wakes = nil
	y.edit("list", func(s *state) { y.history(s, "engineer", "note", "note", "still working", nil) })
	if len(wakes) != 0 {
		t.Error("internal note woke Shipper", wakes)
	}
	wakes = nil
	y.tell("list", "lift", &v1.ShippingInstruction{Text: "resume", Withdraw: "demo"})
	if len(wakes) != 1 || wakes[0] != id {
		t.Fatal("lost visible change", wakes)
	}
}

func TestThreadRemoteWorkspace(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	const child = "d311beeff00000000000000000000000" // Ordinary session from before role IDs were reserved.
	root := "/work/app"
	host := "worker"
	data, err := proto.Marshal(&fleetv1.Heartbeat{Checkouts: map[string]string{root: root}})
	if err != nil {
		t.Fatal(err)
	}
	if err = y.db.SaveHostReport(ctx, host, time.Now(), data); err != nil {
		t.Fatal(err)
	}
	if err = y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{
			store.EngineAdd{ID: "parent", Dir: root, Host: host},
			store.EngineAdd{ID: child, Dir: root + "/src", Host: host},
		},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	check := func(c *Controller, want string) {
		t.Helper()
		for _, id := range []string{"", child} {
			rows, readErr := c.Project(ctx, connect.NewRequest(&v1.ProjectRequest{Id: id}))
			if readErr != nil || rows.Msg.Repositories[child] != want ||
				id == "" && rows.Msg.Repositories["parent"] != want {
				t.Fatal(rows, readErr)
			}
		}
	}
	check(y.Controller, projectLocation{host, root}.key())
	y.agree()
	y.design("list", y.base, func(d *v1.Design) { d.Invocations[0].Host = host; d.Invocations[0].Workspace = root })
	lane := y.lane()
	lane.Repository = y.repo
	lane.PolicyVersion = "v1"
	if err = y.saveLane(ctx, lane); err != nil {
		t.Fatal(err)
	}
	want := projectLocation{dir: y.repo}.key()
	check(y.Controller, want)
	y.edit("list", func(s *state) { s.Execution = withdrawn })
	if !y.state("list").rowClosed {
		t.Fatal("expected closed Design")
	}
	check(y.restarted(), want)
}

type holdClock struct {
	clock.System
	after  time.Duration
	expire func()
}

func (h *holdClock) AfterFunc(d time.Duration, fn func()) func() bool {
	h.after = d
	h.expire = fn
	return func() bool { h.expire = nil; return true }
}

func TestThreadHoldBoundary(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	now := time.Now().Truncate(time.Millisecond)
	y.now = func() time.Time { return now }
	h := new(holdClock)
	y.intervals = h
	y.edit("list", func(s *state) { s.Instructions[0].Until = now.Add(time.Hour).UnixMilli() })
	version := y.state("list").version
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	status := func() string {
		t.Helper()
		res, err := y.Project(t.Context(), connect.NewRequest(&v1.ProjectRequest{Id: id}))
		if err != nil || len(res.Msg.Threads) != 1 {
			t.Fatal(res, err)
		}
		return res.Msg.Threads[0].RoleStatus
	}
	if !strings.Contains(status(), "Wait for demo") || h.expire == nil || h.after != time.Hour || len(wakes) != 0 {
		t.Fatal("bad hold timer", h.after, wakes)
	}
	now = now.Add(time.Hour)
	h.expire()
	if len(wakes) != 1 || wakes[0] != id || strings.Contains(status(), "Wait for demo") ||
		y.state("list").version != version {
		t.Fatal("expiry lost or mutated Design", wakes)
	}
}

func TestThreadModelContext(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	ctx := t.Context()
	web, _, sender := threadClients(t, y, true)
	watch := web.open(t, id)
	nextThread(t, watch)
	for i, token := range []string{"first", "second", "third"} {
		if err := web.say(ctx, id, token, "Why is publication held?", int64(i+1)); err != nil {
			t.Fatal(err)
		}
		for {
			d := nextThread(t, watch)
			if len(d.Items) != 0 && d.Items[len(d.Items)-1].Kind == "reply" {
				break
			}
		}
	}
	sender.Close()
	y.Controller = y.restarted()
	observed := make(chan []store.ServiceTurn, 1)
	y.ShipperChat = chatScript(func(input string) string {
		var turn struct{ History []store.ServiceTurn }
		if json.Unmarshal([]byte(strings.TrimPrefix(input, shipPrompt)), &turn) != nil {
			return ""
		}
		observed <- turn.History
		return shipDiscussion(input)
	})
	desktop, _, _ := threadClients(t, y, true)
	reopened := desktop.open(t, id)
	if len(nextThread(t, reopened).Items) != 6 {
		t.Fatal("lost durable history")
	}
	if err := desktop.follow(ctx, id, "fourth", "lift that one", 4, "third"); err != nil {
		t.Fatal(err)
	}
	select {
	case history := <-observed:
		if len(history) != 1 || !strings.Contains(history[0].References, "list/demo") {
			t.Fatal("expected only referenced exchange", history)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no role dispatch")
	}
	for {
		d := nextThread(t, reopened)
		if len(d.Items) != 0 && d.Items[len(d.Items)-1].Kind == "reply" {
			if !strings.Contains(d.Items[len(d.Items)-1].Text, "Lifted hold list/demo") {
				t.Fatal(d)
			}
			break
		}
	}
}

func TestThreadRemoteWatchRecovery(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	const prior = "d311beeff00000000000000000000000"
	const root = "/work/app"
	const dir = root + "/src"
	if err := y.db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: prior, Dir: dir, Host: "worker"},
		store.EngineAdd{ID: "elsewhere", Dir: "/another", Host: "other"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Temporarily make the private projection unavailable to the real public watch.
	record := store.DeliveryRecord{ID: "shipping/damaged", Version: 1, Data: []byte{0x80}}
	if err := y.db.SaveDeliveryVersion(ctx, record, nil, nil); err != nil {
		t.Fatal(err)
	}
	web, _, _ := threadClients(t, y, true)
	watch := web.open(t, prior)
	if first := nextThread(t, watch).GetState().GetSession(); first.Id != prior || first.RepositoryId != "" {
		t.Fatal(first)
	}
	roots := map[string]string{root: root}
	data, err := proto.Marshal(&fleetv1.Heartbeat{Checkouts: roots})
	if err != nil {
		t.Fatal(err)
	}
	if err = y.db.SaveHostReport(ctx, "worker", time.Now(), data); err != nil {
		t.Fatal(err)
	}
	// An Opened refresh may run between any two commits. Make the
	// heartbeat available before restoring the private projection.
	record.Version, record.Closed, record.Data = 2, true, nil
	if err = y.db.SaveDeliveryVersion(ctx, record, nil, nil); err != nil {
		t.Fatal(err)
	}
	notify := y.ThreadChanges
	var wakes [][]string
	y.ThreadChanges = func(seq int64, ids []string) {
		wakes = append(wakes, ids)
		notify(seq, ids)
	}
	for range 2 {
		dirs, failure := y.ReportCheckouts(ctx, "worker", roots)
		if failure != nil || len(dirs) != 1 || dirs[0] != dir {
			t.Fatal(dirs, failure)
		}
	}
	if len(wakes) != 1 || len(wakes[0]) != 2 || !slices.Contains(wakes[0], prior) {
		t.Fatal("expected one directory and ordinary watch refresh", wakes)
	}
	want := projectLocation{"worker", root}.key()
	row := nextThread(t, watch).GetState().GetSession()
	if row.Id != prior || row.ServiceRole != "" || row.RepositoryId != want {
		t.Fatal(row)
	}
	for _, listed := range web.list(t) {
		if listed.Id == prior && listed.RepositoryId == want {
			return
		}
	}
	t.Fatal("ordinary list row missing after recovery")
}

// The clients decide what was visible. A stale A or absent anchor cannot
// borrow a more recent focused B from the shared transcript, even on retry.
func TestThreadBackscrollAuthority(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	y.tell("list", "second", &v1.ShippingInstruction{Text: "Wait for B", Hold: true})
	before := y.state("list").version
	y.ShipperChat = chatScript(func(input string) string {
		var turn struct{ CurrentOwner string }
		if json.Unmarshal([]byte(strings.TrimPrefix(input, shipPrompt)), &turn) != nil {
			return ""
		}
		switch turn.CurrentOwner {
		case "Why list/demo":
			return `{"action":"status","target":"list/demo","intent":""}`
		case "Why list/second":
			return `{"action":"status","target":"list/second","intent":""}`
		default:
			return shipDiscussion(input)
		}
	})
	web, phone, _ := threadClients(t, y, true)
	watch := phone.open(t, id)
	nextThread(t, watch)
	reply := func(want string) {
		t.Helper()
		for {
			for _, item := range nextThread(t, watch).Items {
				if item.Kind == "reply" {
					if !strings.Contains(item.Text, want) {
						t.Fatalf("expected %q, got %q", want, item.Text)
					}
					return
				}
			}
		}
	}
	ctx := t.Context()
	if err := web.say(ctx, id, "seen-a", "Why list/demo", 1); err != nil {
		t.Fatal(err)
	}
	reply("Regarding list/demo")
	for i, tc := range []struct{ msg, focus, anchor string }{
		{"stale", "unseen-b", "seen-a"},
		{"missing", "unseen-again", ""},
		{"valid", "visible-b", "visible-b"},
	} {
		if err := web.say(ctx, id, tc.focus, "Why list/second", int64(i+2)); err != nil {
			t.Fatal(err)
		}
		reply("Regarding list/second")
		for range 2 {
			if err := phone.follow(ctx, id, tc.msg, "lift that one", int64(i+1), tc.anchor); err != nil {
				t.Fatal(err)
			}
		}
		if tc.anchor != tc.focus {
			reply(shipClarification)
			if y.state("list").version != before {
				t.Fatal("unseen reply authorized withdrawal", tc.msg)
			}
		} else {
			reply("Lifted hold list/second")
		}
	}
	s := y.state("list")
	if len(s.Instructions) != 3 || s.Instructions[2].Withdraw != "list/second" || s.version != before+1 {
		t.Fatal(s.Instructions, s.version)
	}
}

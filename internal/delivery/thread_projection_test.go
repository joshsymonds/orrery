package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		if rows.Msg.Repositories[id] != (projectLocation{dir: main}).key() {
			t.Error(rows.Msg)
		}
	}
}
func TestThreadSchedulerIndependent(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	if err := y.db.SaveDeliveryVersion(
		ctx,
		store.DeliveryRecord{ID: "shipping/damaged", Version: 1, Data: []byte{0x80}},
		nil,
		nil,
	); err != nil {
		t.Fatal(err)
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
		if seq >= 2 && (!strings.Contains(reply, "No change") || len(y.state("list").Instructions) != 1) {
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
			store.EngineAdd{ID: "child", Dir: root + "/src", Host: host},
		},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	check := func(c *Controller, want string) {
		t.Helper()
		for _, id := range []string{"", "child"} {
			rows, readErr := c.Project(ctx, connect.NewRequest(&v1.ProjectRequest{Id: id}))
			if readErr != nil || rows.Msg.Repositories["child"] != want ||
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

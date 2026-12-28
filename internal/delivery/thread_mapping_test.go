package delivery

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	public "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const remoteRepo = "/work/team/product/app"
const remoteChild = remoteRepo + "/src"

func remoteThreadRows(t *testing.T, y *yard, ops ...store.EngineOp) {
	t.Helper()
	if err := y.db.ApplyEngine(t.Context(), ops, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func remoteRoots(t *testing.T, y *yard, roots map[string]string) {
	t.Helper()
	data, err := proto.Marshal(&fleetv1.Heartbeat{Checkouts: roots})
	if err != nil {
		t.Fatal(err)
	}
	if err = y.db.SaveHostReport(t.Context(), "worker", time.Now(), data); err != nil {
		t.Fatal(err)
	}
	if _, err = y.ReportCheckouts(t.Context(), "worker", roots); err != nil {
		t.Fatal(err)
	}
}

func oneProject(t *testing.T, client threadClient, loc projectLocation, sessions int) string {
	t.Helper()
	rows := client.list(t)
	var ship *public.HeadlessSession
	for _, r := range rows {
		if r.ServiceRole == "scheduler" {
			continue
		}
		if r.RepositoryId != loc.key() {
			t.Fatalf("split project: %v", rows)
		}
		if r.ServiceRole == "shipper" {
			ship = r
		}
	}
	if len(rows) != sessions+2 || ship.GetId() != loc.threadID() {
		t.Fatalf("want one Shipper and %d ordinary sessions: %v", sessions, rows)
	}
	return ship.Id
}

func TestThreadEarlySend(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild})
	web, phone, sender := threadClients(t, y, true)
	early := oneProject(t, web, projectLocation{"worker", remoteChild}, 1)
	stream := phone.open(t, early)
	nextThread(t, stream)
	if err := web.say(ctx, early, "early", "lift that one", 1); err != nil {
		t.Fatal(err)
	}
	var history []*public.ConversationItem
	for len(history) < 2 {
		history = append(history, nextThread(t, stream).Items...)
	}
	if !strings.Contains(history[1].Text, "no verified mapping") {
		t.Fatal(history)
	}
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
	root := oneProject(t, phone, projectLocation{"worker", remoteRepo}, 1)
	check := func(c threadClient, id string, n int) {
		t.Helper()
		d := nextThread(t, c.open(t, id))
		if len(d.Items) != n || d.Items[0].PromptId != "early" || d.Items[1].Text != history[1].Text {
			t.Fatal(d)
		}
	}
	check(web, root, 2)
	id := threadHold(t, y)
	mapRemoteThread(t, y)
	oneProject(t, web, localProject(y.repo), 3)
	check(phone, id, 2)
	stream.Close()
	sender.Close()
	y.Controller = y.restarted()
	y.ShipperChat = chatScript(shipDiscussion)
	desktop, android, _ := threadClients(t, y, true)
	oneProject(t, android, localProject(y.repo), 3)
	check(desktop, id, 2)
	check(android, early, 2)
	if err := desktop.say(ctx, early, "early", "lift that one", 1); err != nil {
		t.Fatal(err)
	}
	if err := desktop.say(ctx, id, "ask", "Why is publication held?", 2); err != nil {
		t.Fatal(err)
	}
	watch := android.open(t, id)
	for len(history) < 4 {
		delta := nextThread(t, watch)
		if delta.GetReset_() {
			history = nil
		}
		history = append(history, delta.Items...)
	}
	if len(history) != 4 || !strings.Contains(history[3].Text, "Wait for demo") {
		t.Fatal(history)
	}
	for range 2 {
		if err := android.follow(ctx, id, "lift", "lift that one", 1, "ask"); err != nil {
			t.Fatal(err)
		}
	}
	for len(history) < 6 {
		history = append(history, nextThread(t, watch).Items...)
	}
	if len(history) != 6 || !strings.Contains(history[5].Text, "Lifted") || len(y.state("list").Instructions) != 2 {
		t.Fatal(history)
	}
	check(desktop, early, 6)
}

// The controller knows the worker checkout from a recorded invocation.
// Move placement back to A after the invocation ends, leaving B open.
func mapRemoteThread(t *testing.T, y *yard) {
	t.Helper()
	y.steps = placementSteps(hostexec.Map{"worker": hostexec.NewLocal()})
	move := func(host string) {
		t.Helper()
		y.edit("list", func(s *state) {
			if err := y.Controller.move(t.Context(), s, host, new(v1.ControlResponse)); err != nil {
				t.Fatal(err)
			}
		})
		if got := y.placementHost(y.state("list")); got != host {
			t.Fatal(got)
		}
	}
	move("worker")
	y.edit("list", func(s *state) { s.Invocations[0].Host = "worker"; s.Invocations[0].Workspace = remoteRepo })
	linked := y.target("linked")
	y.git("worktree", "add", "-q", "--detach", linked, y.base)
	remoteThreadRows(t, y, store.EngineAdd{ID: "local", Dir: y.repo}, store.EngineAdd{ID: "linked", Dir: filepath.Join(linked, "src")})

	move("local")
}

// Neither the order of Design IDs nor a heartbeat linking to the path
// of a recorded workspace is evidence that two queues are interchangeable.
func TestThreadAmbiguousWorkspace(t *testing.T) {
	y := newYard(t)
	threadHold(t, y)
	const unrelated = "/other/app"
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild}, store.EngineAdd{ID: "unrelated", Host: "worker", Dir: unrelated})
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo, unrelated: remoteRepo})
	y.edit("list", func(s *state) { s.Invocations[0].Host = "worker"; s.Invocations[0].Workspace = remoteRepo })
	d, err := y.directory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d.repositories["unrelated"] != (projectLocation{"worker", unrelated}).key() {
		t.Error("heartbeat borrowed a recorded address", d.repositories)
	}

	other := independentProject(t, y)
	other.edit("second", func(s *state) { s.Invocations[0].Host = "worker"; s.Invocations[0].Workspace = remoteRepo })
	d, err = y.directory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d.repositories["child"] != (projectLocation{"worker", remoteRepo}).key() {
		t.Error("ambiguous assignment selected a queue", d.repositories)
	}
}

func independentProject(t *testing.T, y *yard) *yard {
	t.Helper()
	other := &yard{Controller: y.Controller, t: t, dir: t.TempDir()}
	other.repo = other.target("repo")
	y.git("clone", "-q", y.repo, other.repo)
	other.git("config", "--local", "orrery.environment", "host")
	other.policy = map[string]any{"stages": []any{other.stage("local", "app")}}
	other.agree()
	other.design("second", other.commit(other.base, map[string]string{"list": shippedList}), other.to("app"))

	return other
}

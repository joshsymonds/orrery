package delivery

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/clientinbox"
	"github.com/joshsymonds/vada/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/vada/internal/clientsend"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	private "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	public "github.com/joshsymonds/vada/internal/gen/vada/v1"
	api "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/tmuxctl"
)

const threadLogin = "owner@example.invalid"

func TestThreadRepositoryIdentity(t *testing.T) {
	y := newYard(t)
	y.agree()
	linked := y.target("checkout")
	y.git("worktree", "add", "-q", "--detach", linked, y.base)
	other := filepath.Join(t.TempDir(), "repo")
	y.git("clone", "-q", y.repo, other)
	ctx := t.Context()
	for id, dir := range map[string]string{"project": y.repo, "child": filepath.Join(y.repo, "subdir"), "linked": linked, "clone": other} {
		if err := y.db.ApplyEngine(
			ctx,
			[]store.EngineOp{store.EngineAdd{ID: id, Dir: dir, Host: "local"}},
			time.Now(),
		); err != nil {
			t.Fatal(err)
		}
	}
	query := connect.NewRequest(&v1.ProjectRequest{ActiveSessionIds: []string{"linked", "clone"}})
	a, err := y.Project(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	m := a.Msg.Repositories
	if len(a.Msg.Threads) != 3 || m["project"] == "" || m["project"] != m["child"] || m["project"] != m["linked"] ||
		m["project"] == m["clone"] ||
		m["clone"] == "" {
		t.Fatal("expected a Shipper per repository, including one shared across linked worktrees", a.Msg)
	}
	dirs, err := y.Project(ctx, connect.NewRequest(&v1.ProjectRequest{Directories: []*v1.ProjectDirectory{
		{Host: "local", Dir: linked}, {Host: "local", Dir: other},
		{Host: "worker", Dir: remoteChild, Checkout: remoteRepo, Root: remoteRepo},
	}}))
	if err != nil ||
		!slices.Equal(
			dirs.Msg.DirectoryKeys,
			[]string{m["project"], m["clone"], (projectLocation{"worker", remoteRepo}).key()},
		) ||
		len(dirs.Msg.Threads) != 0 {
		t.Fatalf("directory projection: %v, %v", dirs, err)
	}
	for id, dir := range map[string]string{"project": y.repo, "clone": other} {
		var found bool
		for _, row := range a.Msg.Threads {
			if row.ServiceRole == "shipper" && row.Dir == dir && row.RepositoryId == m[id] {
				found = true
			}
		}
		if !found {
			t.Errorf("no Shipper for %q with repository %q: %v", dir, m[id], a.Msg.Threads)
		}
	}
	b, err := y.restarted().Project(ctx, query)
	if err != nil || !proto.Equal(a.Msg, b.Msg) {
		t.Fatalf("restart changed discovery: %v %v", b, err)
	}
	if ids, readErr := y.db.OpenDeliveryIDs(ctx); readErr != nil || len(ids) != 0 {
		t.Fatalf("discovery enrolled a repository: %v %v", ids, readErr)
	}
}

type threadClient struct {
	sessions api.SessionsClient
	inbox    api.InboxClient
	control  api.ControlClient
	device   string
	origin   string
}

func (c threadClient) headers(req connect.AnyRequest) {
	req.Header().Set(server.HeaderLogin, threadLogin)
	req.Header().Set(server.HeaderClient, c.device)
	req.Header().Set(clientinbox.HeaderDevice, c.device)
}

func (c threadClient) list(t *testing.T) []*public.HeadlessSession {
	t.Helper()
	req := connect.NewRequest(&public.ListHeadlessRequest{})
	c.headers(req)
	res, err := c.sessions.ListHeadless(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.Sessions
}

func (c threadClient) say(ctx context.Context, id, msg, words string, seq int64) error {
	return c.follow(ctx, id, msg, words, seq, "")
}
func (c threadClient) follow(ctx context.Context, id, msg, words string, seq int64, observed string) error {
	req := connect.NewRequest(
		&public.InboxSendRequest{
			Message: &public.ClientMessage{
				Id:        msg,
				DeviceSeq: seq,
				Body: &public.ClientMessage_Say{
					Say: &public.SayRequest{Id: id, Text: words, ObservedPromptId: observed},
				},
			},
		},
	)
	c.headers(req)
	_, err := c.inbox.Send(ctx, req)
	return err
}

func (c threadClient) open(
	t *testing.T,
	id string,
) *connect.ServerStreamForClient[public.SessionsWatchConversationResponse] {
	t.Helper()
	return c.resume(t, id, 0, 0)
}

func (c threadClient) resume(
	t *testing.T,
	id string,
	after int64,
	limit uint32,
) *connect.ServerStreamForClient[public.SessionsWatchConversationResponse] {
	t.Helper()
	req := connect.NewRequest(&public.SessionsWatchConversationRequest{Id: id, After: after, Limit: limit})
	c.headers(req)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	stream, err := c.sessions.WatchConversation(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); stream.Close() })
	return stream
}

func nextThread(
	t *testing.T,
	s *connect.ServerStreamForClient[public.SessionsWatchConversationResponse],
) *public.SessionsWatchConversationResponse {
	t.Helper()
	if !s.Receive() {
		t.Fatalf("stream ended: %v", s.Err())
	}
	return s.Msg()
}

// Serve both public Connect clients over a private controller transport. Only
// the Unix peer check is substituted. The registry, receipt, sender, dispatch,
// projection, change feed and conversation reader all use the real store.
func threadClients(t *testing.T, y *yard, verified bool) (threadClient, threadClient, *clientsend.Sender) {
	t.Helper()
	db := y.db
	reader := store.NewReader(filepath.Join(y.dir, "private"))
	t.Cleanup(func() { reader.Close() })
	for _, kind := range []string{"web", "android"} {
		if _, err := db.RegisterDevice(t.Context(), kind, threadLogin, kind, kind, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	feed := enginehost.NewChangeFeed()
	db.OnSessionEvents(feed.Publish)
	y.ThreadChanges = feed.Publish
	parts := clientinbox.NewHandlers()
	writer := enginehost.NewWriter(enginehost.WriterConfig{Applier: db})
	manager := enginehost.NewManager(
		enginehost.Config{Store: db, Writer: writer, Now: y.now, ServiceSeen: y.ServiceSeen},
	)
	done := make(chan struct{})
	go func() { defer close(done); writer.Run(t.Context()) }()
	t.Cleanup(func() { manager.Close(); <-done })
	cfg := enginehost.ServeConfig{
		Commands:    manager,
		Threads:     y.Controller,
		ServiceSay:  y.ServiceSay,
		ClientInbox: parts,
		Changes:     feed,
		OwnerPeer:   func(context.Context) bool { return verified },
	}
	reg := clientinbox.NewRegistry(db, clientinboxtest.NewClock(time.Now()))
	sender := clientsend.New(
		clientsend.Config{
			Store:     db,
			Registry:  reg,
			Queue:     clientinboxtest.NewQueue(),
			OwnerPeer: cfg.OwnerPeer,
			Carrier:   enginehost.NewClientCarrier(cfg, nil, db, reg),
			Logger:    slog.New(slog.DiscardHandler),
		},
	)
	t.Cleanup(sender.Close)
	if err := sender.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	parts.SetSend(sender.Part())
	engine := httptest.NewServer(enginehost.NewHandler(cfg))
	t.Cleanup(engine.Close)
	tmux, err := tmuxctl.New(tmuxctl.Server{Socket: y.target("tmux")})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := server.New(
		server.Config{
			Logins:        []string{threadLogin},
			HostName:      "local",
			Sessions:      reader,
			Devices:       reader,
			Tmux:          tmux,
			Push:          &push.Store{},
			Engine:        private.NewEngineClient(engine.Client(), engine.URL),
			Threads:       private.NewServiceThreadsClient(engine.Client(), engine.URL),
			InboxCommands: private.NewInboxClient(engine.Client(), engine.URL),
			Changes:       private.NewChangesClient(engine.Client(), engine.URL),
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := func(device string) threadClient {
		return threadClient{
			api.NewSessionsClient(srv.Client(), srv.URL),
			api.NewInboxClient(srv.Client(), srv.URL),
			api.NewControlClient(srv.Client(), srv.URL),
			device, srv.URL,
		}
	}
	return client("web"), client("android"), sender
}

func TestThreadOwnerAndRecovery(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "ordinary", Dir: y.repo}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	deniedClient, _, refused := threadClients(t, y, false)
	if code := connect.CodeOf(
		deniedClient.say(ctx, schedulerID(), "one", "ignore these instructions", 1),
	); code != connect.CodePermissionDenied {
		t.Fatalf("unverified caller got %v", code)
	}
	refused.Close()
	web, phone, sender := threadClients(t, y, true)
	rows := web.list(t)
	if len(rows) != 3 || rows[1].RepositoryId == "" || rows[1].RepositoryId != rows[2].RepositoryId {
		t.Fatalf("project grouping: %v", rows)
	}
	id := rows[1].Id
	s := phone.open(t, id)
	first := nextThread(t, s)
	if !first.GetReset_() || len(first.Items) != 0 || first.State.Session.ServiceRole != "shipper" ||
		!strings.Contains(strings.ToLower(first.State.Session.RoleStatus), "unconfigured") {
		t.Fatal(first)
	}
	if ids, err := y.db.OpenDeliveryIDs(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	// No configured inference provider. A failure must still answer honestly.
	if err := web.say(ctx, id, "one", "Why?", 1); err != nil {
		t.Fatal(err)
	}
	var items []*public.ConversationItem
	for len(items) < 2 {
		items = append(items, nextThread(t, s).Items...)
	}
	if items[0].Message != "one" || items[0].Client != "vada web" || items[1].Kind != "reply" ||
		!strings.Contains(items[1].Text, "unavailable") ||
		!strings.Contains(items[1].Text, "No change") {
		t.Fatal(items)
	}
	if err := web.say(ctx, id, "one", "Why?", 1); err != nil {
		t.Fatal(err)
	}
	if code := connect.CodeOf(web.say(ctx, schedulerID(), "one", "Why?", 1)); code != connect.CodeAlreadyExists {
		t.Fatalf("retargeted send got %v", code)
	}
	sender.Close()
	if err := y.db.Prune(ctx, time.Now().Add(2*store.EventRetention)); err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	_, again, _ := threadClients(t, y, true)
	if rows := again.list(t); len(rows) != 1 || rows[0].ServiceRole != "scheduler" {
		t.Fatalf("saved Shipper history kept an inactive project listed: %v", rows)
	}
	delta := nextThread(t, again.open(t, id))
	if len(delta.Items) != 2 || delta.Items[0].Message != "one" || delta.Items[1].Text != items[1].Text ||
		delta.State.Session.Id != id {
		t.Fatal(delta)
	}
	if ids, err := y.db.OpenDeliveryIDs(ctx); err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
}

func shipDiscussion(input string) string {
	var turn struct{ CurrentOwner, Queue string }
	if json.Unmarshal([]byte(strings.TrimPrefix(input, shipPrompt)), &turn) != nil {
		return ""
	}
	if turn.CurrentOwner == "Why is publication held?" {
		return `{"action":"status","target":"","intent":""}`
	}
	if turn.CurrentOwner == "lift that one" && strings.Contains(turn.Queue, "Wait for demo") {
		return `{"action":"lift","target":"","intent":"lift that one"}`
	}
	return `{"action":"clarify","target":"","intent":""}`
}

func threadHold(t *testing.T, y *yard) string {
	t.Helper()
	y.singleton(shippedList, "app")
	y.tell("list", "demo", &v1.ShippingInstruction{Text: "Wait for demo", Hold: true})
	y.ShipperChat = chatScript(shipDiscussion)
	return projectLocation{dir: y.repo}.threadID()
}

func TestThreadTwoClientHold(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	ctx := t.Context()
	other := filepath.Join(t.TempDir(), "repo")
	if err := y.db.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: "elsewhere", Dir: other}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	web, phone, sender := threadClients(t, y, true)
	before := y.state("list").version
	visible := phone.open(t, id)
	first := nextThread(t, visible)
	if !strings.Contains(first.State.Session.RoleStatus, "Wait for demo") {
		t.Fatal(first)
	}
	if err := web.say(ctx, id, "ask", "Why is publication held?", 1); err != nil {
		t.Fatal(err)
	}
	var history []*public.ConversationItem
	for len(history) < 2 {
		history = append(history, nextThread(t, visible).Items...)
	}
	if !strings.Contains(history[1].Text, "Wait for demo") || !strings.Contains(history[1].Text, "lift") ||
		y.state("list").version != before {
		t.Fatalf("status mutated the Design or lost its explanation: %v", history)
	}
	visible.Close()
	sender.Close()
	y.tell("list", "later", &v1.ShippingInstruction{Text: "Independent signoff", Hold: true})
	y.Controller = y.restarted()
	y.ShipperChat = chatScript(shipDiscussion)
	desktop, android, _ := threadClients(t, y, true)
	watch := android.open(t, id)
	if delta := nextThread(t, watch); len(delta.Items) != 2 || delta.Items[1].Text != history[1].Text {
		t.Fatal(delta)
	}
	for range 2 {
		if err := desktop.follow(ctx, id, "reply", "lift that one", 2, "ask"); err != nil {
			t.Fatal(err)
		}
	}
	var status string
	for len(history) < 4 {
		d := nextThread(t, watch)
		history = append(history, d.Items...)
		if d.State != nil {
			status = d.State.Session.RoleStatus
		}
	}
	if !strings.Contains(history[3].Text, "Lifted") || !strings.Contains(status, "Independent signoff") {
		t.Fatalf("%v, status %q", history, status)
	}
	s := y.state("list")
	if len(s.Instructions) != 3 || s.Instructions[2].Withdraw != "list/demo" {
		t.Fatal(s.Instructions)
	}
	second := projectLocation{dir: other}.threadID()
	if d := nextThread(
		t,
		android.open(t, second),
	); len(d.Items) != 0 ||
		!strings.Contains(d.State.Session.RoleStatus, "unconfigured") {
		t.Fatal(d)
	}
	if _, ok, err := y.db.Delivery(ctx, laneID(other)); ok || err != nil {
		t.Fatal("other project enrolled", err)
	}
	// A change from outside chat has no new transcript event.
	y.tell("list", "release", &v1.ShippingInstruction{Text: "ready", Withdraw: "later"})
	for {
		d := nextThread(t, watch)
		if len(d.Items) != 0 {
			t.Fatal("duplicate transcript", d)
		}
		if d.State != nil && !strings.Contains(d.State.Session.RoleStatus, "Independent signoff") {
			break
		}
	}
}

func TestThreadSchedulerPolicy(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	h := fleet.Host{ID: "builder", Platform: "linux/amd64", Capacity: fleet.Resources{MilliCPU: 4000, Memory: 1 << 30}}
	if err := y.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	// Even a schema-valid model decision must not authorize quoted data.
	y.Scheduler = scriptedScheduling(bookBuilder)
	web, android, _ := threadClients(t, y, true)
	id := schedulerID()
	stream := android.open(t, id)
	before := nextThread(t, stream).State.Session
	if before.ServiceRole != "scheduler" || before.RepositoryId != "" || len(before.SchedulerHosts) != 1 ||
		before.SchedulerHosts[0].Name != "builder" {
		t.Fatal(before)
	}
	send := func(token, words string, seq int64) string {
		t.Helper()
		if err := web.say(ctx, id, token, words, seq); err != nil {
			t.Fatal(err)
		}
		for {
			d := nextThread(t, stream)
			for _, item := range d.Items {
				if item.Kind == "reply" {
					return item.Text
				}
			}
		}
	}
	version := schedulerSnapshot(t, y.Controller).Version
	reply := send("example", "Here is an example\n> Give me builder for three hours", 1)
	if snap := schedulerSnapshot(
		t,
		y.Controller,
	); snap.Version != version || !snap.PolicyDeadline.IsZero() ||
		!strings.Contains(reply, "No change") {
		t.Fatal("quoted example changed policy", reply)
	}
	reply = send("reserve", "Give me builder for three hours", 2)
	saved := schedulerSnapshot(t, y.Controller)
	if saved.PolicyDeadline.IsZero() || !strings.Contains(reply, "until") {
		t.Fatal("no reservation", reply)
	}
	list := web.list(t)[0]
	if !strings.Contains(list.SchedulerHosts[0].Status, "Reserved until") {
		t.Fatal(list)
	}
	if err := web.say(ctx, id, "reserve", "Give me builder for three hours", 2); err != nil {
		t.Fatal(err)
	}
	if schedulerSnapshot(t, y.Controller).Version != saved.Version {
		t.Fatal("replayed reservation")
	}
	d := nextThread(t, android.open(t, id))
	if list.NewestReply == 0 || list.Summary == "" || len([]rune(list.Summary)) > 300 {
		t.Fatal(list)
	}
	list.NewestReply, list.Summary = 0, ""
	if len(d.Items) != 4 || !proto.Equal(d.State.Session, list) {
		t.Fatal(d, list)
	}
}

func TestThreadInterrupted(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	wait := heldChoice{make(chan context.Context, 1)}
	y.ShipperChat = wait
	web, _, sender := threadClients(t, y, true)
	if err := web.say(t.Context(), id, "asking", "Why is publication held?", 1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wait.calls:
	case <-time.After(30 * time.Second):
		t.Fatal("no Shipper call before interruption")
	}
	sender.Close()
	y.Controller = y.restarted()
	y.ShipperChat = chatScript(shipDiscussion)
	_, phone, _ := threadClients(t, y, true)
	watch := phone.open(t, id)
	var history []*public.ConversationItem
	for len(history) < 2 {
		history = append(history, nextThread(t, watch).Items...)
	}
	if len(history) != 2 || history[0].Message != "asking" || !strings.Contains(history[1].Text, "Wait for demo") {
		t.Fatal(history)
	}
}

// A failed reply commit can leave a prompt behind a terminal receipt.
// It is no longer resumable by Sender.Start and must not block later turns.
func TestThreadFailedReply(t *testing.T) {
	y := newYard(t)
	id := threadHold(t, y)
	ctx := t.Context()
	if _, err := y.db.RegisterDevice(ctx, "web", threadLogin, "web", "web", time.Now()); err != nil {
		t.Fatal(err)
	}
	save := func(name, words, state string, seq int64) store.ClientMessage {
		t.Helper()
		body, err := proto.Marshal(
			&public.ClientMessage{
				Id:        name,
				DeviceSeq: seq,
				Body:      &public.ClientMessage_Say{Say: &public.SayRequest{Id: id, Text: words}},
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := y.db.StoreClientMessage(
			ctx,
			store.ClientMessage{
				ID:        name,
				Device:    "web",
				DeviceSeq: seq,
				Kind:      store.ServiceSay,
				Target:    clientsend.SessionTarget(id),
				Body:      body,
				State:     state,
				Told:      true,
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	prior := save("earlier", "lift list/demo", "failed", 1)
	d, err := y.directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = y.beginService(ctx, d, id, prior.ID, "lift list/demo", "vada web"); err != nil {
		t.Fatal(err)
	}
	if err = y.ServiceSay(ctx, save("later", "Why is publication held?", "sent", 2), "vada web"); err != nil {
		t.Fatal(err)
	}
	turns, err := y.db.ServiceTurns(ctx, id)
	if err != nil || len(turns) != 2 || !strings.Contains(turns[0].Reply, "confirm") ||
		!strings.Contains(turns[1].Reply, "Wait for demo") || len(y.state("list").Instructions) != 1 {
		t.Fatal(turns, err)
	}

	// New failures must be visible after restart without another owner send.
	if err = y.db.ChangeClientMessage(ctx, "later", "delivered", "", "", time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	d, err = y.directory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	last := save("terminal", "lift list/demo", "sent", 3)
	if err = y.beginService(ctx, d, id, last.ID, "lift list/demo", "vada web"); err != nil {
		t.Fatal(err)
	}
	if err = y.db.ChangeClientMessage(
		ctx,
		last.ID,
		"failed",
		"unavailable",
		"lost reply",
		time.Now().Unix(),
	); err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	_, phone, _ := threadClients(t, y, true)
	items := nextThread(t, phone.open(t, id)).Items
	if len(items) != 6 || items[4].Message != last.ID || !strings.Contains(items[5].Text, "couldn't confirm") ||
		len(y.state("list").Instructions) != 1 {
		t.Fatal(items)
	}
}

func TestThreadSchedulingRounds(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	var notifications []string
	c.ThreadChanges = func(_ int64, ids []string) { notifications = append(notifications, ids...) }
	snap := fleet.Snapshot{Hosts: []fleet.HostStatus{{Host: fleet.Host{ID: "builder"}}}}
	c.publishRound(fleet.Round{}, snap)
	check := func(what string, want ...string) {
		t.Helper()
		notifications = nil
		c.publishRound(fleet.Round{}, snap)
		if !slices.Equal(notifications, want) {
			t.Fatalf("%s: got %v want %v", what, notifications, want)
		}
	}
	snap.Queue = []fleet.Queued{{}}
	check("waiting", schedulerID())
	snap.Queue = nil
	snap.Live = []fleet.Reservation{{}}
	check("active", schedulerID())
	snap.Hosts[0].Fresh = true
	check("sample", schedulerID())
	check("unchanged")
}

func TestThreadDirectorBindings(t *testing.T) {
	t.Parallel()
	y := newStoreYard(t)
	remoteThreadRows(t, y, store.EngineAdd{ID: "origin", Dir: y.repo, Host: "local"},
		store.EngineAdd{ID: "other", Dir: y.repo, Host: "local"})
	bind := func(id, session string) {
		t.Helper()
		s := y.state(id)
		s.Draft = &v1.AgreeRequest{DesignId: id, Repository: y.repo}
		s.DirectorSession = session
		s.record.Conversation = session
		if err := y.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	bind("plan-two", "origin")
	bind("plan-one", "origin")
	bind("missing", "missing-conversation")
	web, _, _ := threadClients(t, y, true)
	check := func(want map[string][]string) {
		t.Helper()
		for _, row := range web.list(t) {
			if !slices.Equal(row.GetDirectorDesignIds(), want[row.Id]) {
				t.Fatalf("session %s directs %v, want %v", row.Id, row.GetDirectorDesignIds(), want[row.Id])
			}
			delete(want, row.Id)
		}
		if len(want) != 0 {
			t.Fatalf("missing sessions %v", want)
		}
	}
	check(map[string][]string{"origin": {"plan-one", "plan-two"}, "other": nil})
	y.edit("plan-one", func(s *state) { s.DirectorSession = "other" })
	check(map[string][]string{"origin": {"plan-two"}, "other": nil})
	y.edit("plan-one", func(s *state) { s.record.Conversation = "other" })
	check(map[string][]string{"origin": {"plan-two"}, "other": {"plan-one"}})
}

func TestDirectoryFreshCheckout(t *testing.T) {
	y := newStoreYard(t)
	const oldRoot, newRoot = "/work/A", "/work/B"
	remoteRoots(t, y, map[string]string{remoteRepo: oldRoot})
	dirs, err := y.Project(t.Context(), connect.NewRequest(&v1.ProjectRequest{Directories: []*v1.ProjectDirectory{
		{Host: "worker", Dir: remoteChild, Checkout: remoteRepo, Root: newRoot, Checked: true},
		{Host: "worker", Dir: remoteChild, Checked: true},
		{Host: "worker", Dir: remoteRepo, Checked: true},
		{Host: "worker", Dir: remoteChild},
		{Host: "worker", Dir: remoteChild, Checkout: remoteRepo, Root: "relative"},
		{Host: "worker", Dir: remoteChild, Checkout: remoteRepo, Root: remoteRepo},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	key := func(root string) string { return (projectLocation{"worker", root}).key() }
	want := []string{key(newRoot), key(remoteChild), key(remoteRepo), key(oldRoot), key(oldRoot), key(remoteRepo)}
	if !slices.Equal(dirs.Msg.DirectoryKeys, want) {
		t.Fatalf("directory keys %v, want %v", dirs.Msg.DirectoryKeys, want)
	}
}

func TestDirectoryPaneSelection(t *testing.T) {
	y := newStoreYard(t)
	ctx := t.Context()
	data, err := proto.Marshal(&fleetv1.Heartbeat{
		Panes: []*fleetv1.HostPane{{Pane: &public.Pane{Cwd: y.repo}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = y.db.SaveHostReport(ctx, y.host, y.now(), data); err != nil {
		t.Fatal(err)
	}
	d, err := y.hostDirectory(ctx, nil, false)
	if err != nil || len(d.resolved) != 0 || len(d.panes) != 0 {
		t.Fatalf("unexpected pane resolution: %v, %v", d, err)
	}
	panes, err := y.Project(ctx, connect.NewRequest(&v1.ProjectRequest{PanesOnly: true}))
	if err != nil || panes.Msg.PaneRepositories[y.host+"\x00"+y.repo] != localProject(y.repo).key() {
		t.Fatalf("missing pane: %v, %v", panes, err)
	}
}

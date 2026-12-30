package integration_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/waittest"
)

func TestSessionDefaultPlacement(t *testing.T) {
	p := newDeliveryProject(t)
	p.fakeClaude = os.Getenv(fakeClaudeEnv)
	secret := p.destinationWithDefault(t, "destination")
	stepReadoptWrite(
		t,
		filepath.Join(p.root, "config", "vada", "role-definitions.toml"),
		"[implementer]\nharness = \"claude\"\n",
	)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	startServe := func() *vadaProcess {
		return startBinary(t, vadaExe, p.env, "-L", p.server, "serve", "--listen", loopbackListen(t),
			"--allow-login", exampleLogin, "--fleet-secret", secret)
	}
	serve := startServe()
	defer func() { wantExit(t, serve.stop(t), 0) }()
	base := "http://" + serve.serveAddr(t)
	registerServeDevices(t, base, exampleLogin)
	host := vadav1connect.NewHostClient(&http.Client{}, base)
	for _, folders := range []bool{false, true} {
		status, err := host.Status(t.Context(), guardedRequest(&v1.HostStatusRequest{IncludeFolders: folders}))
		if err != nil {
			t.Fatal(err)
		}
		s := status.Msg
		if s.Host != testHost || s.DefaultHost != "destination" || len(s.Hosts) != 2 || s.Hosts[0].Name != testHost ||
			s.Hosts[1].Reachable {
			t.Errorf("offline inventory %v", s)
		}
	}
	control := vadav1connect.NewControlClient(&http.Client{}, base)
	send := func(id, name, dir string) error {
		resp, err := control.Start(
			t.Context(),
			guardedRequest(&v1.StartRequest{Host: name, Dir: dir, Prompt: "hello", Id: id}),
		)
		if err == nil && resp.Msg.GetId() != id {
			t.Fatalf("start returned %q, want %q", resp.Msg.GetId(), id)
		}
		return err
	}
	const ui = "1234567890abcdef1234567890abcdef"
	if err := send(ui, "", p.repo); err == nil || !strings.Contains(err.Error(), "destination") {
		t.Errorf("offline default: %v", err)
	}
	if out := p.vada(
		t,
		"session",
		"start",
		p.repo,
		"hello",
	); out.code == 0 ||
		!strings.Contains(out.stderr, "destination") {
		t.Errorf("offline CLI: %+v", out)
	}
	if t.Failed() {
		t.FailNow()
	}
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	waittest.Until(t, node.done, "destination report", func() bool {
		for _, r := range p.hostReports(t) {
			if r.Host == "destination" {
				return true
			}
		}
		return false
	})
	// Only the remote node can admit this directory, outside serve's home.
	dir := filepath.Join(p.root, "destination")
	keys := checkFieldDiscovery(t, p, host, dir)
	if err := send(ui, "", filepath.Join(dir, "missing")); err == nil ||
		!strings.Contains(err.Error(), "on host destination ") ||
		!strings.Contains(err.Error(), "no such file or directory") ||
		!strings.Contains(err.Error(), "choose another host") {
		t.Fatalf("missing folder: %v", err)
	}
	if err := send(ui, "", dir); err != nil {
		t.Fatal(err)
	}
	p.waitForBlock(t, ui, "fake reply 1")
	cli := p.start(t, dir, "hello")
	p.waitForBlock(t, cli, "fake reply 1")
	local := p.vada(t, "session", "start", "--host", testHost, p.repo, "here")
	wantExit(t, local, 0)
	localID := strings.TrimSpace(local.stdout)
	p.waitForBlock(t, localID, "fake reply 1")
	const named = "2234567890abcdef1234567890abcdef"
	if err := send(named, "destination", dir); err != nil {
		t.Fatal(err)
	}
	p.waitForBlock(t, named, "fake reply 1")
	stepID := p.defaultStep(t, daemon, localID)
	witness, err := os.ReadFile(filepath.Join(dir, "peers"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(witness)); !slices.Equal(got, []string{ui, cli, named, stepID}) {
		t.Fatalf("destination provider starts %v", got)
	}
	sessions := vadav1connect.NewSessionsClient(&http.Client{}, base)
	list, err := sessions.ListHeadless(t.Context(), guardedRequest(&v1.ListHeadlessRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{cli: "hosts.toml default", ui: "hosts.toml default", localID: "Explicit host", named: "Explicit host"} {
		name, folder := "destination", dir
		if id == localID {
			name, folder = testHost, p.repo
		}
		out := p.vada(t, "session", "inspect", id)
		wantExit(t, out, 0)
		var at engine.Placement
		if err = protojson.Unmarshal(
			[]byte(out.stdout),
			&at,
		); err != nil || at.GetActual().GetHost() != name || at.GetActual().GetDir() != folder ||
			at.PlacementReason != want {
			t.Fatalf("inspect %s: %s %v", id, out.stdout, err)
		}
		matches := func(row *v1.HeadlessSession) bool {
			return row.GetId() == id && row.Host == name && row.Dir == folder && row.PlacementReason == want &&
				row.RepositoryId == keys[name]
		}
		if !slices.ContainsFunc(list.Msg.Sessions, matches) {
			t.Fatalf("missing %s on %s (%s) from list", id, name, want)
		}
		stream, e := sessions.WatchConversation(
			t.Context(),
			guardedRequest(&v1.SessionsWatchConversationRequest{Id: id, Limit: 1}),
		)
		if e != nil {
			t.Fatal(e)
		}
		if !stream.Receive() || !matches(stream.Msg().GetState().GetSession()) {
			t.Fatalf("watch %s: %v %v", id, stream.Msg(), stream.Err())
		}
		stream.Close()
	}
	// Only serve reloads hosts.toml. The daemon still has a remote default.
	wantExit(t, serve.stop(t), 0)
	p.destination(t)
	serve = startServe()
	base = "http://" + serve.serveAddr(t)
	registerServeDevices(t, base, exampleLogin)
	control = vadav1connect.NewControlClient(&http.Client{}, base)
	if err := send(ui, testHost, dir); err != nil {
		t.Errorf("replay on explicit controller outside home: %v", err)
	}
	if err := send(ui, "destination", filepath.Join(dir, "missing")); err != nil {
		t.Errorf("replay on explicit remote after folder loss: %v", err)
	}
	if err := send(ui, "", dir); err != nil {
		t.Errorf("replay after removing default: %v", err)
	}
	const freshID = "3234567890abcdef1234567890abcdef"
	err = send(freshID, "", p.repo)
	if err == nil || !strings.Contains(err.Error(), "default host changed from "+testHost+" to destination") {
		t.Errorf("default disagreement: %v", err)
	}
	for _, target := range []struct{ host, path string }{
		{testHost, dir}, {"destination", filepath.Join(dir, "missing")},
	} {
		if err = send(freshID, target.host, target.path); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("new start on %s with invalid folder: %v", target.host, err)
		}
	}
}

// Start a standalone step from a caller pinned to the controller.
func (p *deliveryProject) defaultStep(t *testing.T, daemon *vadaProcess, caller string) string {
	t.Helper()
	dir := filepath.Join(p.root, "step")
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), "fakeclaude.*\n")
	p.git(t, "add", ".gitignore")
	p.git(t, "commit", "-qm", "Ignore provider scratch files")
	p.git(t, "worktree", "add", "--detach", dir, "HEAD")
	r := stepReadoptRig{f: p.engineFixture, caller: caller, worktree: dir}
	id := r.startStep(t, stepReadoptPrompt)
	stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
	step := r.awaitEnd(t, daemon, id)
	r.requireDone(t, step)
	if step.Host != "destination" || step.PlacementReason != "hosts.toml default" || step.Workspace != dir {
		t.Fatal(step)
	}
	return id
}

package integration_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Only the destination's provider
// writes the witness file, independent of what the controller reports.
func portableNode(t *testing.T, p *deliveryProject, addr, secret string) *orreryProcess {
	t.Helper()
	client, name := newServer(t)
	startPane(t, client, "sleep infinity")
	dir := filepath.Join(p.root, "destination")
	socket := filepath.Join(dir, "orreryd.sock")
	shim := filepath.Join(dir, "bin", "claude")
	stepReadoptWrite(t, shim, fmt.Sprintf("#!%s\necho \"$ORRERY_SESSION\" >>%q\nexec %q \"$@\"\n",
		p.shell, filepath.Join(dir, "peers"), p.fakeClaude))
	if err := os.Chmod(shim, 0o700); err != nil {
		t.Fatal(err)
	}
	env := withoutEnv(withoutEnv(withoutEnv(p.env, "XDG_STATE_HOME"), "PATH"), "ORRERY_SOCKET")
	env = append(env, "XDG_STATE_HOME="+dir, "PATH="+filepath.Dir(shim)+":"+envLookup(p.env)("PATH"), "ORRERY_SOCKET="+socket, "SHELL="+p.shell)
	node := launchProcess(t, "orrery", env, false, "-L", name, "--socket", socket, "node", "--controller", testHost, "--relay", addr, "--secret-file", secret, "--root", p.root)
	node.waitForListener(t, socket)
	return node
}

func TestDeliveryPortableRescue(t *testing.T) {
	p := boundedProject(t)
	writeFile(t, filepath.Join(p.root, "config", "orrery", "hosts.toml"), "name = \""+testHost+"\"\n[[hosts]]\nname = \"destination\"\naddress = \"fixture-node:1\"\n", 0o600)
	secret := filepath.Join(p.root, "fleet")
	writeFile(t, secret, "disposable fixture", 0o600)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	d := p.next(t, "Director", "agreement")
	d.act(t, "commission", "commission", fields{"id": "render", "objective": "Fix list", "blueprints": []string{"empty", "populated"}, "target": "Accepted", "owned": []string{"list"}})
	d.finish(t, "done", "Acceptance only")
	e := p.next(t, "Engineer", "commission")
	rev := e.commit(t, `sed -i 's/:-null/-/' list`)
	e.example(t, "prior", []string{"./list"}, 0, "[]")
	p.control(t, "pause", "execution", "EXECUTION_INTENT_PAUSED")
	p.control(t, "halt", "stop", e.Session)
	before := p.returned(t, e.Session)
	if before.Changes[0].Revision != rev {
		t.Fatalf("stopped Engineer lost %s: %v", rev, before.Changes[0])
	}
	node := portableNode(t, p, addr, secret)
	defer func() { wantExit(t, node.stop(t), 0) }()
	move := func(host string) outcome {
		return runCommand(t, "orrery", "", p.env, "delivery", "move", "list", "--host", host)
	}
	wantExit(t, move("destination"), 0)
	if bad := move("unknown"); bad.code == 0 {
		t.Fatal("accepted unknown host")
	}
	s := p.inspect(t, 0).Design
	if s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_PAUSED || len(s.Invocations) != 2 || s.Generation != 1 || s.Changes[0].Revision != rev {
		t.Fatalf("move changed paused work: %v", s)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = start()
	p.control(t, "replace", "replaceEngineer", "render")
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	verifyPortableAcceptance(t, p, rev)
}

func verifyPortableAcceptance(t *testing.T, p *deliveryProject, rev string) {
	t.Helper()
	e := p.next(t, "Engineer", "replacement")
	if head := e.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true); head != rev {
		t.Fatalf("lost correction %s, got %s", rev, head)
	}
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Correction retained")
	ids := []string{e.Session}
	for _, r := range wave(t, p, rev) {
		ids = append(ids, r.Session)
		r.finish(t, "done", "No gaps")
	}
	r := p.next(t, "Reviewer", "decision")
	r.finish(t, "accepted", "All challenges passed")
	d := p.next(t, "Director", "accepted")
	ids = append(ids, r.Session, d.Session)
	d.act(t, "fulfilled", "fulfill", fields{"explanation": "Both cases verified", "observations": []string{"prior"}})
	d.finish(t, "done", "Delivered")
	s := p.returned(t, d.Session)
	if s.Delivered == nil || s.Generation != 1 || len(s.Candidates) != 1 || s.Candidates[0].Revision != rev || len(s.Reviews) != 1 || len(s.Releases) != 0 || len(s.Candidates[0].Checks) != 1 {
		t.Fatal(s)
	}
	witness, err := os.ReadFile(filepath.Join(p.root, "destination", "peers"))
	got := strings.Fields(string(witness))
	slices.Sort(ids)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, ids) {
		t.Fatalf("destination ran %v, expected %v: %v", got, ids, err)
	}
	data, err := os.ReadFile(filepath.Join(p.root, "checks"))
	if err != nil || string(data) != "check\n" {
		t.Fatalf("expected one mandatory check, got %q: %v", data, err)
	}
}

// Keep the production binaries unmodified. The disposable controller uses
// the real node relay with a fixture for the external WhoIs service.
func portableController(t *testing.T, p *deliveryProject, secret string) (func() *orreryProcess, string) {
	t.Helper()
	buildDir := t.TempDir()
	src, err := filepath.Abs("../node/auth.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("testdata/loopback_identity.go")
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {src: fixture}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(buildDir, "overlay.json")
	writeFile(t, path, string(overlay), 0o600)
	const name = "test-relay-controller"
	bin := filepath.Join(os.Getenv(binDirEnv), name)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-overlay", path, "-o", bin, "../../cmd/orreryd")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test controller: %v: %s", err, b)
	}
	listener, err := net.Listen("tcp", loopbackListen(t))
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return func() *orreryProcess {
		args := []string{"-L", p.server, "--host", testHost, "--socket", p.socket, "--claude", p.fakeClaude, "--sessions", "--session-shell", p.shell, "--relay-listen", addr, "--fleet-secret", secret}
		daemon := startProcess(t, name, p.env, false, nil, args...)
		daemon.waitForListener(t, p.sessions)
		if local := startNodeBeside(t, daemon, p.socket, p.env, args); local != nil {
			t.Cleanup(func() { terminate(local) })
		}
		return daemon
	}, addr
}

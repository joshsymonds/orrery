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

	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Only the destination's provider
// writes the witness file, independent of what the controller reports.
func portableNode(t *testing.T, p *deliveryProject, addr, secret string) *orreryProcess {
	t.Helper()
	return portableNodeFrom(t, p, "orrery", addr, secret, "destination")
}

// portableNodeFrom runs the node of the canary host from the binary bin, which is named relative to the test binaries. The
// canary's directory under the project root is host, and extra is added to the node's environment.
func portableNodeFrom(
	t *testing.T,
	p *deliveryProject,
	bin, addr, secret, host string,
	extra ...string,
) *orreryProcess {
	t.Helper()
	client, name := newServer(t)
	startPane(t, client, "sleep infinity")
	dir := filepath.Join(p.root, host)
	socket := filepath.Join(dir, "orreryd.sock")
	shim := filepath.Join(dir, "bin", "claude")
	stepReadoptWrite(t, shim, fmt.Sprintf("#!%s\necho \"$ORRERY_SESSION\" >>%q\nexec %q \"$@\"\n",
		p.shell, filepath.Join(dir, "peers"), p.fakeClaude))
	if err := os.Chmod(shim, 0o700); err != nil {
		t.Fatal(err)
	}
	env := withoutEnv(withoutEnv(withoutEnv(p.env, "XDG_STATE_HOME"), "PATH"), "ORRERY_SOCKET")
	env = append(
		env,
		"XDG_STATE_HOME="+dir,
		"PATH="+filepath.Dir(shim)+":"+envLookup(p.env)("PATH"),
		"ORRERY_SOCKET="+socket,
		"SHELL="+p.shell,
	)
	env = append(env, extra...)
	node := startProcess(
		t,
		bin,
		env,
		false,
		nil,
		"-L",
		name,
		"--socket",
		socket,
		"node",
		"--controller",
		testHost,
		"--relay",
		addr,
		"--secret-file",
		secret,
		"--root",
		p.root,
	)
	node.waitForListener(t, socket)
	return node
}

func TestDeliveryPortableRescue(t *testing.T) {
	p := boundedProject(t)
	// Verify the process actually ran on the intended node with base history,
	// independently of any host labels carried by the receipt.
	check := filepath.Join(p.repo, "check")
	script, err := os.ReadFile(check)
	if err != nil {
		t.Fatal(err)
	}
	p.git(t, "tag", "-am", "Prior release", "v1.0.0", p.base)
	witness := fmt.Sprintf(`
test "$WORKSPACE" = "$PWD" || exit 76
test "$(git tag --merged HEAD --sort=-v:refname)" = v1.0.0 || exit 78
test "$(git cat-file -t refs/tags/v1.0.0)" = tag || exit 79
case "$PWD" in %q/*) git merge-base --is-ancestor %s HEAD ;; *) exit 77 ;; esac
`, filepath.Join(p.root, "destination"), p.base)
	script = append([]byte(strings.TrimSuffix(string(script), "\n")), []byte(" || exit 1"+witness)...)
	if err = os.WriteFile(check, script, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"devenv.nix", "devenv.yaml", "devenv.lock"} {
		stepReadoptWrite(t, filepath.Join(p.repo, file), "approved")
	}
	writeFile(t, filepath.Join(p.root, "devenv"), "#!"+p.shell+"\n"+`set -e
test "$1 $2" = "shell --"
test "$(cat devenv.lock)" = approved
shift 2
export WORKSPACE="$PWD"
exec "$@"
`, 0o700)
	// The host's own store has no part in this, and may be out of reach.
	writeFile(t, filepath.Join(p.root, "nix-store"), "#!"+p.shell+"\n"+`set -e
test "$1" = "-r"
test "$3" = "--add-root"
ln -s "$2" "$4"
`, 0o700)
	p.env = append(withoutEnv(p.env, "PATH"), "PATH="+p.root+":"+envLookup(p.env)("PATH"))
	p.git(t, "add", ".")
	p.git(t, "commit", "-qm", "Require activated destination check with ancestry")
	p.base = p.git(t, "rev-parse", "HEAD")
	secret := p.destination(t)
	start, addr := portableController(t, p, secret)
	daemon := start()
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	p.agree(t)
	p.control(t, "activate", "environment", fields{"activate": "devenv"})
	d := p.next(t, "Director", "agreement")
	d.act(
		t,
		"commission",
		"commission",
		fields{
			"id":         "render",
			"objective":  "Fix list",
			"blueprints": []string{"empty", "populated"},
			"target":     "Accepted",
			"owned":      []string{"list"},
		},
	)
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
	if s.Execution != v1.ExecutionIntent_EXECUTION_INTENT_PAUSED || len(s.Invocations) != 1 || s.Generation != 1 ||
		s.Changes[0].Revision != rev {
		t.Fatalf("move changed paused work: %v", s)
	}
	wantExit(t, daemon.stop(t), 0)
	daemon = start()
	p.control(t, "resume", "execution", "EXECUTION_INTENT_ACTIVE")
	p.control(t, "replace", "replaceEngineer", "render")
	verifyPortableAcceptance(t, p, rev)
}

func verifyPortableAcceptance(t *testing.T, p *deliveryProject, rev string) {
	t.Helper()
	e := p.next(t, "Engineer", "replacement")
	if head := e.run(t, fields{"argv": []string{"git", "rev-parse", "HEAD"}}, true); head != rev {
		t.Fatalf("lost correction %s, got %s", rev, head)
	}
	e.example(t, "resumed", []string{"./list", "3"}, 0, "[3]")
	e.act(t, "submit", "submit", fields{"id": "fixed", "changes": []string{"render"}})
	e.finish(t, "ready", "Correction retained")
	peers := wave(t, p, rev)
	ids := make([]string, 0, len(peers)+2) // The conversation stays on its original host.
	ids = append(ids, e.Session)
	for _, r := range peers {
		ids = append(ids, r.Session)
		r.finish(t, "done", "No gaps")
	}
	r := p.next(t, "Reviewer", "materiality")
	r.finish(t, "done", "All challenges passed")
	d := p.next(t, "Director", "accepted")
	ids = append(ids, r.Session)
	if d.Session != p.origins["list"] {
		t.Fatal("replaced the Director")
	}
	d.act(
		t,
		"fulfilled",
		"fulfill",
		fields{"explanation": "Both cases verified", "observations": []string{"prior", "resumed"}},
	)
	d.finish(t, "done", "Delivered")
	s := p.returned(t, d.Session)
	if s.Delivered == nil || s.Generation != 1 || len(s.Candidates) != 1 || s.Candidates[0].Revision != rev ||
		len(s.Reviews) != 1 ||
		len(s.Releases) != 0 ||
		len(s.Candidates[0].Checks) != 0 {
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
	if !os.IsNotExist(err) {
		t.Fatalf("unexpected mandatory check, got %q: %v", data, err)
	}
}

// Keep the production binaries unmodified. The disposable controller uses
// the real node relay with a fixture for the external WhoIs service.
func portableController(t *testing.T, p *deliveryProject, secret string) (func() *orreryProcess, string) {
	t.Helper()
	name := relayController(t)
	addr := unusedAddress(t)
	return func() *orreryProcess {
		args := []string{
			"-L",
			p.server,
			"--host",
			testHost,
			"--socket",
			p.socket,
			"--claude",
			p.fakeClaude,
			"--sessions",
			"--session-shell",
			p.shell,
			"--relay-listen",
			addr,
			"--fleet-secret",
			secret,
		}
		daemon := startProcess(t, name, p.env, false, nil, args...)
		daemon.waitForListener(t, p.sessions)
		if local := startNodeBeside(t, daemon, p.socket, p.env, args); local != nil {
			t.Cleanup(func() { terminate(local) })
		}
		return daemon
	}, addr
}

// relayController builds an orreryd that has the fixture identity, once for the test binaries, and returns its name among
// them.
func relayController(t *testing.T) string {
	t.Helper()
	const name = "test-relay-controller"
	bin := filepath.Join(os.Getenv(binDirEnv), name)
	// Parallel tests share the file, so the first one builds it while the others wait.
	lock, err := os.Create(bin + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(bin); err == nil {
		return name
	}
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
	path := filepath.Join(t.TempDir(), "overlay.json")
	writeFile(t, path, string(overlay), 0o600)
	cmd := exec.CommandContext(t.Context(), "go", "build", "-overlay", path, "-o", bin, "../../cmd/orreryd")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test controller: %v: %s", err, b)
	}
	return name
}

// unusedAddress returns a loopback address that nothing listens on.
func unusedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", loopbackListen(t))
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func (p *deliveryProject) destination(t *testing.T) string {
	t.Helper()
	return p.destinationWithDefault(t, "")
}

func (p *deliveryProject) destinationWithDefault(t *testing.T, name string) string {
	t.Helper()
	prefix := ""
	if name != "" {
		prefix = "default = \"" + name + "\"\n"
	}
	writeFile(
		t,
		filepath.Join(p.root, "config", "orrery", "hosts.toml"),
		prefix+"name = \""+testHost+"\"\n[[hosts]]\nname = \"destination\"\naddress = \"fixture-node:1\"\n",
		0o600,
	)
	secret := filepath.Join(p.root, "fleet")
	writeFile(t, secret, "disposable fixture", 0o600)
	return secret
}

package fixture

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// isolated is the environment the journey sandbox gives the fixture once it has entered the child.
func isolated() map[string]string {
	return map[string]string{
		"ORRERY_JOURNEY_CHILD": "1",
		"HOME":                 "/work/home",
		"XDG_RUNTIME_DIR":      "/run/user",
		"SHELL":                "/bin/bash",
		"PATH":                 "/nix/store/tools/bin:/bin",
	}
}

func lookup(env map[string]string) func(string) string {
	return func(key string) string { return env[key] }
}

func TestChildGuardRequiresTheIsolatedRuntime(t *testing.T) {
	t.Parallel()
	if err := checkChild(lookup(isolated())); err != nil {
		t.Fatalf("isolated child refused: %v", err)
	}
	for name, change := range map[string][2]string{
		"outside sandbox":    {"ORRERY_JOURNEY_CHILD", ""},
		"truthy but not one": {"ORRERY_JOURNEY_CHILD", "true"},
		"personal home":      {"HOME", "/home/owner"},
		"host runtime dir":   {"XDG_RUNTIME_DIR", "/run/user/1000"},
		"other shell":        {"SHELL", "/bin/zsh"},
	} {
		env := isolated()
		env[change[0]] = change[1]
		if err := checkChild(lookup(env)); !errors.Is(err, errNotChild) {
			t.Errorf("%s: got %v, want errNotChild", name, err)
		}
	}
}

// TestStartOutsideChildHasNoSideEffects checks that a direct invocation refuses before it records, creates or launches
// anything. It passes an empty environment, so it never reaches a real world even inside the sandbox.
func TestStartOutsideChildHasNoSideEffects(t *testing.T) {
	t.Parallel()
	_, before := os.Lstat("/work")
	rec := newRecorder()
	world, err := start(t.Context(), rec, func(string) string { return "" })
	if !errors.Is(err, errNotChild) || world != nil {
		t.Fatalf("start outside the child: world %v, err %v", world, err)
	}
	if got := rec.Snapshot(); len(got) != 0 {
		t.Fatalf("recorded %d events before refusing", len(got))
	}
	if _, after := os.Lstat("/work"); errors.Is(before, fs.ErrNotExist) != errors.Is(after, fs.ErrNotExist) {
		t.Fatal("refused start changed /work")
	}
}

// TestProcessEnvCarriesOnlyTheWorld checks that daemons get the world's runtime layout and the prepared tool PATH, and
// nothing inherited from whoever launched the sandbox: credentials, personal config and state, sockets and proxies.
func TestProcessEnvCarriesOnlyTheWorld(t *testing.T) {
	t.Parallel()
	decoys := map[string]string{
		"ANTHROPIC_API_KEY": "decoy", "OPENAI_API_KEY": "decoy", "GH_TOKEN": "decoy",
		"CLAUDE_CONFIG_DIR": "/home/owner/.claude", "CODEX_HOME": "/home/owner/.codex",
		"GIT_CONFIG_GLOBAL": "/home/owner/.gitconfig", "GIT_SSH_COMMAND": "ssh -i /home/owner/.ssh/id",
		"SSH_AUTH_SOCK": "/run/user/1000/ssh", "XDG_CONFIG_HOME": "/home/owner/.config",
		"XDG_STATE_HOME": "/home/owner/.local/state", "ORRERY_SOCKET": "/run/user/1000/orrery/orreryd.sock",
		"NOTIFY_SOCKET": "/run/systemd/notify", "PGHOST": "/run/postgresql", "HTTPS_PROXY": "http://proxy.example",
		"TMUX": "/tmp/tmux-1000/default,1,0",
	}
	parent := isolated()
	maps.Copy(parent, decoys)
	environ := make([]string, 0, len(parent))
	for k, v := range parent {
		environ = append(environ, k+"="+v)
	}
	slices.Sort(environ)

	got := map[string]string{}
	for _, kv := range processEnv(environ) {
		k, v, ok := strings.Cut(kv, "=")
		if _, seen := got[k]; !ok || seen {
			t.Fatalf("malformed or repeated entry %q", kv)
		}
		got[k] = v
	}
	for k, want := range map[string]string{
		"HOME": "/work/home", "XDG_RUNTIME_DIR": "/run/user", "SHELL": "/bin/bash", "PATH": parent["PATH"],
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	for k := range decoys {
		if v, ok := got[k]; ok {
			t.Errorf("inherited %s=%q", k, v)
		}
	}
}

func flagValues(args []string, name string) []string {
	var values []string
	for i, arg := range args {
		if arg == name && i+1 < len(args) {
			values = append(values, args[i+1])
		}
	}
	return values
}

func onlyValue(t *testing.T, args []string, name string) string {
	t.Helper()
	values := flagValues(args, name)
	if len(values) != 1 {
		t.Fatalf("%s given %d times in %q", name, len(values), args)
	}
	return values[0]
}

// TestLaunchesFormOneSyntheticController checks that the daemon, node and server agree on one synthetic controller and
// the session socket production derives from the world's runtime directory, admit only the synthetic owner, and name
// no production-only scope, relay, secret or gateway.
func TestLaunchesFormOneSyntheticController(t *testing.T) {
	t.Parallel()
	daemon, node, serve := daemonArgs(), nodeArgs(), serveArgs()

	if !slices.Contains(daemon, "--sessions") {
		t.Errorf("daemon is not the session host: %q", daemon)
	}
	if got := onlyValue(t, daemon, "--session-shell"); got != "/bin/bash" {
		t.Errorf("session shell %q", got)
	}
	controller := onlyValue(t, daemon, "--host")
	if controller == "" || controller != controllerName {
		t.Errorf("daemon host %q, want %q", controller, controllerName)
	}

	if len(node) == 0 || node[0] != "node" {
		t.Fatalf("node argv %q", node)
	}
	if got := onlyValue(t, node, "--controller"); got != controller {
		t.Errorf("node serves controller %q, daemon is %q", got, controller)
	}
	daemonSocket, err := protocol.SocketPath("", lookup(isolated()))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := onlyValue(t, node, "--session-socket"), protocol.SessionSocketPath(daemonSocket); got != want {
		t.Errorf("node dials %q, daemon binds %q", got, want)
	}

	if len(serve) == 0 || serve[0] != "serve" {
		t.Fatalf("serve argv %q", serve)
	}
	if got := "http://" + onlyValue(t, serve, "--listen"); got != serviceURL || serviceURL != "http://127.0.0.1:18181" {
		t.Errorf("serve listens at %q, world URL %q", got, serviceURL)
	}
	if got := flagValues(serve, "--allow-login"); !slices.Equal(got, []string{"owner@example.invalid"}) {
		t.Errorf("serve admits %q", got)
	}

	for _, args := range [][]string{daemon, node, serve} {
		for _, forbidden := range []string{
			"--holder-scope", "--gateway", "--fleet-secret", "--relay-listen", "--relay", "--secret-file",
		} {
			if slices.Contains(args, forbidden) {
				t.Errorf("%q names %s", args, forbidden)
			}
		}
	}
}

func TestFleetControlsRequireAnExistingPrivateMember(t *testing.T) {
	t.Parallel()
	for _, w := range []*World{{}, {fleet: &fleet{}}} {
		if err := w.Partition("other"); err == nil {
			t.Error("partitioned unknown worker")
		}
		if err := w.Restore("other"); err == nil {
			t.Error("restored unknown worker")
		}
	}
}

func TestControlledClockStillRequiresChild(t *testing.T) {
	t.Parallel()
	if w, err := StartControlled(t.Context(), nil, nil); err == nil || w != nil {
		t.Fatal("started controlled world without private runtime")
	}
}

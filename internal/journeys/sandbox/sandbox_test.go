package sandbox

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The devenv prepares these before the suite runs offline. Without them
// there is no trusted world to check, so the tests fail closed.
const (
	toolsEnv   = "ORRERY_JOURNEY_TOOLS"
	closureEnv = "ORRERY_JOURNEY_CLOSURE"
)

// world is a valid Config built from the prepared tools. The runner is the
// tools' own bash, so no test compiles a binary. The CLI and daemon are private
// copies of it in a host directory that the child must never see.
type world struct {
	cfg    Config
	roots  []string
	host   string
	secret string
}

func newWorld(t *testing.T) world {
	t.Helper()
	tools, closure := os.Getenv(toolsEnv), os.Getenv(closureEnv)
	if tools == "" || closure == "" {
		t.Fatalf("%s and %s must name the prepared journey tools and closure manifest", toolsEnv, closureEnv)
	}
	bash, err := filepath.EvalSymlinks(filepath.Join(tools, "bin", "bash"))
	if err != nil {
		t.Fatal(err)
	}
	host := t.TempDir()
	secret := filepath.Join(host, "credentials")
	if err = os.WriteFile(secret, []byte("journey-decoy-credential\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return world{
		cfg: Config{
			Runner:  bash,
			CLI:     copyBinary(t, bash, filepath.Join(host, "orrery")),
			Daemon:  copyBinary(t, bash, filepath.Join(host, "orreryd")),
			Tools:   tools,
			Closure: closure,
		},
		roots:  readManifest(t, closure),
		host:   host,
		secret: secret,
	}
}

func copyBinary(t *testing.T, src, dst string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(dst, data, 0o555); err != nil {
		t.Fatal(err)
	}
	return dst
}

func readManifest(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var roots []string
	for line := range strings.Lines(string(data)) {
		if root := strings.TrimSpace(line); root != "" && !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		t.Fatalf("closure manifest %s lists no store paths", path)
	}
	return roots
}

func writeManifest(t *testing.T, dir, name string, roots ...string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	var body strings.Builder
	for _, root := range roots {
		body.WriteString(root + "\n")
	}
	if err := os.WriteFile(path, []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// absentRoot names a host store entry that the closure does not list.
func absentRoot(t *testing.T, roots []string) string {
	t.Helper()
	store, err := os.Open("/nix/store")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for {
		entries, err := store.ReadDir(256)
		for _, entry := range entries {
			path := "/nix/store/" + entry.Name()
			if !strings.HasPrefix(entry.Name(), ".") && !slices.Contains(roots, path) {
				return path
			}
		}
		if err != nil {
			t.Fatalf("no host store entry outside the closure: %v", err)
		}
	}
}

func artifact(t *testing.T, name string) *os.File {
	t.Helper()
	file, err := os.Create(filepath.Join(t.ArtifactDir(), name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func TestCommandRefusesUnsafeInputs(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	base := w.cfg
	base.Args = []string{"-c", "true"}
	// Positive control: every case below differs from an accepted world by one field.
	if cmd, err := Command(t.Context(), base); err != nil || cmd == nil {
		t.Fatalf("valid world refused: %v", err)
	}
	if !slices.Contains(w.roots, w.cfg.Tools) {
		t.Fatalf("%s is not listed in %s", toolsEnv, closureEnv)
	}
	dir := t.TempDir()
	hostTools := filepath.Join(dir, "tools")
	if err := os.MkdirAll(filepath.Join(hostTools, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	copyBinary(t, w.cfg.Runner, filepath.Join(hostTools, "bin", "bash"))
	withoutTools := slices.DeleteFunc(slices.Clone(w.roots), func(root string) bool { return root == w.cfg.Tools })
	manifest := func(name string, extra ...string) string {
		return writeManifest(t, dir, name, append(slices.Clone(w.roots), extra...)...)
	}
	absent := filepath.Join(dir, "absent")
	cases := map[string]func(*Config){
		"empty runner":                func(c *Config) { c.Runner = "" },
		"relative runner":             func(c *Config) { c.Runner = "bin/journey" },
		"missing runner":              func(c *Config) { c.Runner = absent },
		"directory runner":            func(c *Config) { c.Runner = dir },
		"empty cli":                   func(c *Config) { c.CLI = "" },
		"relative cli":                func(c *Config) { c.CLI = "orrery" },
		"missing cli":                 func(c *Config) { c.CLI = absent },
		"empty daemon":                func(c *Config) { c.Daemon = "" },
		"relative daemon":             func(c *Config) { c.Daemon = "orreryd" },
		"missing daemon":              func(c *Config) { c.Daemon = absent },
		"empty tools":                 func(c *Config) { c.Tools = "" },
		"relative tools":              func(c *Config) { c.Tools = strings.TrimPrefix(w.cfg.Tools, "/") },
		"tools outside store":         func(c *Config) { c.Tools = hostTools },
		"whole store as tools":        func(c *Config) { c.Tools = "/nix/store" },
		"tools escaping store":        func(c *Config) { c.Tools = w.cfg.Tools + "/../.." },
		"tools outside closure":       func(c *Config) { c.Closure = writeManifest(t, dir, "without-tools", withoutTools...) },
		"empty closure":               func(c *Config) { c.Closure = "" },
		"relative closure":            func(c *Config) { c.Closure = "store-paths" },
		"missing closure":             func(c *Config) { c.Closure = absent },
		"empty manifest":              func(c *Config) { c.Closure = writeManifest(t, dir, "empty") },
		"manifest mounts host root":   func(c *Config) { c.Closure = manifest("root", "/") },
		"manifest mounts whole store": func(c *Config) { c.Closure = manifest("store", "/nix/store") },
		"manifest mounts user data":   func(c *Config) { c.Closure = manifest("user", w.host) },
		"manifest escapes store":      func(c *Config) { c.Closure = manifest("escape", w.cfg.Tools+"/../../../etc") },
		"manifest relative root":      func(c *Config) { c.Closure = manifest("relative", strings.TrimPrefix(w.cfg.Tools, "/")) },
		"manifest missing root":       func(c *Config) { c.Closure = manifest("missing", "/nix/store/00000000000000000000000000000000-absent") },
	}
	for name, mutate := range cases {
		cfg := base
		mutate(&cfg)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd, err := Command(t.Context(), cfg)
			if err == nil {
				t.Fatalf("accepted unsafe input: %+v", cfg)
			}
			if cmd != nil {
				t.Fatalf("returned a command alongside %v", err)
			}
		})
	}
}

// probe reports the child's view of its world using bash builtins, so it
// depends on nothing in the tools beyond bash. Each line is key=value.
const probe = `set -u
tools=$1 port=$2 spaced=$3
shift 3
argc=0
while IFS= read -r -d '' arg; do
	if (( argc == 0 )); then printf 'argv0=%s\n' "$arg"; fi
	argc=$((argc + 1))
done < /proc/$$/cmdline
printf 'argc=%d\n' "$argc"
printf 'spaced=%s\n' "$spaced"
printf 'pid=%s\n' "$$"
printf 'euid=%s\n' "$EUID"
printf 'cwd=%s\n' "$PWD"
for name in $(compgen -e); do printf 'env=%s=%s\n' "$name" "${!name}"; done
for entry in /proc/[0-9]*; do printf 'proc=%s\n' "${entry#/proc/}"; done
for entry in /nix/store/*; do printf 'store=%s\n' "$entry"; done
while read -r iface _; do
	case $iface in *:*) printf 'iface=%s\n' "${iface%%:*}" ;; esac
done < /proc/net/dev
if : <> "/dev/tcp/127.0.0.1/$port"; then echo hostloop=open; else echo hostloop=closed; fi
for dir in /tmp /work /run /work/home /run/user; do
	if [[ -e $dir/.journey-probe ]]; then printf 'leftover=%s\n' "$dir"; fi
	if : > "$dir/.journey-probe"; then printf 'writable=%s\n' "$dir"; fi
done
if : > "$tools/.journey-probe"; then echo storewrite=yes; fi
for link in /bin/sh /bin/bash; do
	if [[ -L $link && $link -ef $tools/bin/bash ]]; then printf 'shell=%s\n' "$link"; fi
done
printf 'ran=%s\n' "$(/bin/sh -c 'printf sh')" "$(/bin/orrery -c 'printf cli')" "$(/bin/orreryd -c 'printf daemon')"
if [[ -r /etc/passwd ]]; then
	while IFS= read -r line; do printf 'passwd=%s\n' "$line"; done < /etc/passwd
fi
for path in "$@"; do
	if [[ -e $path ]]; then printf 'visible=%s\n' "$path"; fi
done
echo done=yes
`

type view struct {
	facts  map[string][]string
	argc   int
	hidden []string
}

func runProbe(t *testing.T, w world, run int) view {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// Positive control: the host loopback listener accepts connections.
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	checkout, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	hostRuntime := os.Getenv("XDG_RUNTIME_DIR")
	if hostRuntime == "" {
		hostRuntime = fmt.Sprintf("/run/user/%d", os.Getuid())
	}
	hidden := []string{home, checkout, hostRuntime, w.host, w.secret, absentRoot(t, w.roots)}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cfg := w.cfg
	cfg.Args = append([]string{"-c", probe, "journey-probe", w.cfg.Tools, port, "two words"}, hidden...)
	cmd, err := Command(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Inherited credentials in the runner's own environment must not cross the boundary.
	cmd.Env = append(cmd.Environ(), "GH_TOKEN=journey-decoy", "SSH_AUTH_SOCK="+w.secret)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = io.MultiWriter(&stdout, artifact(t, fmt.Sprintf("probe-%d.out", run)))
	cmd.Stderr = io.MultiWriter(&stderr, artifact(t, fmt.Sprintf("probe-%d.err", run)))
	if err = cmd.Run(); err != nil {
		t.Fatalf("probe run %d: %v\n%s", run, err, stderr.String())
	}
	facts := map[string][]string{}
	for line := range strings.Lines(stdout.String()) {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok {
			t.Fatalf("unparseable probe line %q", line)
		}
		facts[key] = append(facts[key], value)
	}
	return view{facts: facts, argc: 1 + len(cfg.Args), hidden: hidden}
}

func TestCommandIsolatesChild(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// The second run reuses the same Config and must find none of the first run's writes.
	for run := range 2 {
		v := runProbe(t, w, run)
		exact := func(key string, want ...string) {
			t.Helper()
			if got := v.facts[key]; !slices.Equal(got, want) {
				t.Errorf("run %d: %s = %q, want %q", run, key, got, want)
			}
		}
		exact("done", "yes")
		exact("argv0", "/bin/journey")
		exact("argc", strconv.Itoa(v.argc))
		exact("spaced", "two words")
		exact("cwd", "/work")
		exact("iface", "lo")
		exact("hostloop", "closed")
		exact("writable", "/tmp", "/work", "/run", "/work/home", "/run/user")
		exact("leftover")
		exact("storewrite")
		exact("shell", "/bin/sh", "/bin/bash")
		exact("ran", "sh", "cli", "daemon")
		exact("visible")

		if pid := v.facts["pid"]; !slices.Equal(pid, []string{"1"}) && !slices.Equal(pid, []string{"2"}) {
			t.Errorf("run %d: child pid %q is not in a private PID namespace", run, pid)
		}
		if slices.Contains(v.facts["proc"], strconv.Itoa(os.Getpid())) {
			t.Errorf("run %d: host test process visible in child /proc", run)
		}
		euid := v.facts["euid"]
		if len(euid) != 1 || euid[0] == "0" {
			t.Errorf("run %d: child euid %q, want one non-root uid", run, euid)
		}

		store := slices.Clone(v.facts["store"])
		roots := slices.Clone(w.roots)
		slices.Sort(store)
		slices.Sort(roots)
		if !slices.Equal(store, roots) {
			t.Errorf("run %d: child /nix/store has %d entries, closure lists %d", run, len(store), len(roots))
		}

		env := map[string]string{}
		for _, entry := range v.facts["env"] {
			name, value, _ := strings.Cut(entry, "=")
			env[name] = value
		}
		// ORRERY_JOURNEY_CHILD marks the world the fixture agrees to start in. Only bubblewrap sets it, after --clearenv.
		want := map[string]string{
			"PATH":                 "/bin:" + w.cfg.Tools + "/bin",
			"HOME":                 "/work/home",
			"XDG_RUNTIME_DIR":      "/run/user",
			"SHELL":                "/bin/bash",
			"ORRERY_JOURNEY_CHILD": "1",
			"GORACE":               "atexit_sleep_ms=0",
		}
		for name, value := range want {
			if env[name] != value {
				t.Errorf("run %d: child %s = %q, want %q", run, name, env[name], value)
			}
		}
		for name := range env {
			_, specified := want[name]
			// bash exports these itself at startup.
			if !specified && !slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_"}, name) {
				t.Errorf("run %d: child environment carries %s", run, name)
			}
		}

		// PostgreSQL resolves its effective uid, so the child needs a synthetic entry, not the host's.
		var entry bool
		for _, line := range v.facts["passwd"] {
			for _, path := range v.hidden {
				if strings.Contains(line, path) {
					t.Errorf("run %d: child passwd names host path %s", run, path)
				}
			}
			fields := strings.Split(line, ":")
			if len(euid) == 1 && len(fields) == 7 && fields[2] == euid[0] && fields[5] == "/work/home" {
				entry = true
			}
		}
		if !entry {
			t.Errorf("run %d: child passwd has no entry for euid %q with home /work/home", run, euid)
		}
	}
}

func TestCommandSandboxDiesWithRunner(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cfg := w.cfg
	// The background subshell and the child both hold stdout and block on stdin,
	// which the test never closes. stdout reaches EOF only when every sandbox
	// process is gone.
	cfg.Args = []string{"-c", "exec 4<&0\n( read -r -u 4 _ ) &\necho ready\nread -r -u 4 _\n"}
	cmd, err := Command(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	stdinRead, stdinWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdinWrite.Close()
	cmd.Stdin = stdinRead
	cmd.Stderr = artifact(t, "die.err")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stdinRead.Close()
	reader := bufio.NewReader(stdout)
	if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
		cmd.Process.Kill()
		t.Fatalf("child did not start: %q %v", line, err)
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	// A surviving sandbox process keeps stdout open; go test's -timeout is the hang guard.
	if rest, err := io.ReadAll(reader); err != nil || len(rest) != 0 {
		t.Errorf("after runner death: %q %v", rest, err)
	}
	if err = cmd.Wait(); err == nil {
		t.Error("killed runner reported success")
	}
}

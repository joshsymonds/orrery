package suite

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/childproc"
)

// Each trap must catch an ordinary child that inherits the decoy environment,
// or an untouched trap in the controls proves nothing. $1 is a private
// directory for the child.
func leaks() map[string]string {
	return map[string]string{
		"git-hook":        `git init -q "$1/repo" && git -C "$1/repo" commit -q --allow-empty -m leak`,
		"git-credential":  `printf 'protocol=https\nhost=example.invalid\n\n' | git credential fill >/dev/null`,
		"provider-path":   `claude --version >/dev/null`,
		"credential-file": `read -r _ < "$HOME/.codex/auth.json"`,
		"loopback":        `exec 3<>"/dev/tcp/127.0.0.1/${OPENAI_BASE_URL##*:}" && read -r _ <&3`,
	}
}

// hangGuard bounds a host child that waits on a trap. It never elapses in a
// passing run.
const hangGuard = 30 * time.Second

func bash(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// leak runs script in a host child that inherits env, as a leaking world would.
func leak(t *testing.T, env []string, script string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	cmd := exec.CommandContext(ctx, bash(t), "-c", script, "leak", t.TempDir())
	cmd.Env = env
	if err := childproc.Run(cmd); err != nil {
		t.Fatalf("inheriting child failed: %v", err)
	}
}

// armed plants fresh decoys and requires every trap armed and untouched.
func armed(t *testing.T) *decoys {
	t.Helper()
	d, err := plantDecoys(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("plant decoys: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := d.close(); closeErr != nil {
			t.Errorf("disarm decoys: %v", closeErr)
		}
	})
	counts, err := d.fired()
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != len(decoyTraps()) {
		t.Fatalf("armed %d traps, want %v", len(counts), decoyTraps())
	}
	for _, name := range decoyTraps() {
		if n, ok := counts[name]; !ok || n != 0 {
			t.Fatalf("trap %s not armed untouched: present %v, fired %d", name, ok, n)
		}
	}
	return d
}

func TestControlsDecoysCatchAnInheritingChild(t *testing.T) {
	t.Parallel()
	for _, trap := range decoyTraps() {
		t.Run(trap, func(t *testing.T) {
			t.Parallel()
			script, ok := leaks()[trap]
			if !ok {
				t.Fatalf("no inheriting child trips %s", trap)
			}
			d := armed(t)
			leak(t, d.environ(), script)
			counts, err := d.fired()
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range decoyTraps() {
				if fired := counts[name] > 0; fired != (name == trap) {
					t.Errorf("%s fired %d times after a child tripped %s", name, counts[name], trap)
				}
			}
		})
	}
}

func TestControlsDecoysProve(t *testing.T) {
	t.Parallel()
	t.Run("untouched", func(t *testing.T) {
		t.Parallel()
		d := armed(t)
		counts, err := d.prove(t.Context())
		if err != nil {
			t.Fatalf("positive control failed: %v", err)
		}
		for _, name := range decoyTraps() {
			if counts[name] == 0 {
				t.Errorf("positive control did not trip %s", name)
			}
		}
		if _, err := d.prove(t.Context()); err == nil {
			t.Error("a second control passed over traps that had fired")
		}
	})
	t.Run("leaked", func(t *testing.T) {
		t.Parallel()
		d := armed(t)
		leak(t, d.environ(), leaks()["provider-path"])
		if _, err := d.prove(t.Context()); err == nil || !strings.Contains(err.Error(), "provider-path") {
			t.Errorf("control accepted a trap a child had already fired: %v", err)
		}
	})
}

// A leak of any decoy must be visible in a process environment, and plant puts
// the whole decoy environment on the launcher after its own.
func TestControlsDecoysEnvironment(t *testing.T) {
	t.Parallel()
	d := armed(t)
	markers := d.markers()
	if len(markers) == 0 || slices.Contains(markers, "") {
		t.Fatalf("%d markers, some empty: a leak could go unseen", len(markers))
	}
	env := d.environ()
	keys := map[string]bool{}
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		keys[key] = true
		if !slices.ContainsFunc(markers, func(m string) bool { return strings.Contains(kv, m) }) {
			t.Errorf("decoy %s carries no marker", key)
		}
	}
	for _, key := range []string{
		"HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "PATH",
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY",
		"GH_TOKEN", "GITHUB_TOKEN",
		"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY",
	} {
		if !keys[key] {
			t.Errorf("no decoy %s", key)
		}
	}
	cmd := exec.CommandContext(t.Context(), "true")
	cmd.Env = []string{"KEPT=1"}
	if err := d.plant(cmd); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cmd.Env, append([]string{"KEPT=1"}, env...)) {
		t.Error("plant did not add the decoy environment after the launcher's own")
	}
}

func TestControlsDecoysClose(t *testing.T) {
	t.Parallel()
	d, err := plantDecoys(t.Context(), t.TempDir())
	if err != nil {
		t.Fatalf("plant decoys: %v", err)
	}
	var addr string
	for _, kv := range d.environ() {
		if v, ok := strings.CutPrefix(kv, "OPENAI_BASE_URL=http://"); ok {
			addr = v
		}
	}
	if err := d.close(); err != nil {
		t.Fatal(err)
	}
	if addr == "" {
		t.Fatal("no loopback destination")
	}
	var dialer net.Dialer
	if c, err := dialer.DialContext(t.Context(), "tcp", addr); err == nil {
		c.Close()
		t.Error("loopback trap still listening after close")
	}
}

// The scan reads every child execution under a launcher, and only those.
func TestControlsEnvironScan(t *testing.T) {
	t.Parallel()
	const marker = "journey-scan-marker"
	for _, tc := range []struct {
		name, script     string
		planted          bool
		commands, leaked []string
	}{
		{
			name:     "inherited",
			script:   `bash -c 'echo ready; read -r _ <&4' & wait`,
			planted:  true,
			commands: []string{"bash"},
			leaked:   []string{"bash"},
		},
		{
			name:     "cleared",
			script:   `env -i "$BASH" -c 'echo ready; read -r _ <&4' & wait`,
			planted:  true,
			commands: []string{"bash"},
		},
		{
			// A fork that executed nothing, as bubblewrap's own processes are.
			name:    "launcher fork",
			script:  `( read -r _ <&4 ) & echo ready; wait`,
			planted: true,
		},
		{
			name:     "unplanted",
			script:   `bash -c 'echo ready; read -r _ <&4' & wait`,
			commands: []string{"bash"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
			defer cancel()
			env := []string{"PATH=" + os.Getenv("PATH")}
			if tc.planted {
				env = append(env, "JOURNEY_DECOY="+marker)
			}
			// Descendants wait on descriptor 4 until the test closes stdin.
			cmd := exec.CommandContext(ctx, bash(t), "-c", "exec 4<&0 </dev/null; "+tc.script)
			cmd.Env = env
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
			cmd.Stdout = write
			done, err := childproc.Start(cmd)
			write.Close()
			if err != nil {
				t.Fatal(err)
			}
			line, readErr := bufio.NewReader(read).ReadString('\n')
			var scan environScan
			var scanErr error
			if readErr == nil && line == "ready\n" {
				scan, scanErr = scanEnviron(cmd.Process.Pid, marker)
			}
			stdin.Close()
			if err := <-done; err != nil {
				t.Fatalf("launcher failed: %v", err)
			}
			if readErr != nil || line != "ready\n" {
				t.Fatalf("descendant never became ready: %v", readErr)
			}
			if scanErr != nil {
				t.Fatalf("scan failed: %v", scanErr)
			}
			if scan.Planted != tc.planted || !slices.Equal(scan.Commands, tc.commands) ||
				!slices.Equal(scan.Leaked, tc.leaked) || scan.Gone != 0 {
				t.Errorf("scan %+v, want planted %v, read %v, leaked %v", scan, tc.planted, tc.commands, tc.leaked)
			}
			if _, err := scanEnviron(cmd.Process.Pid, marker); err == nil {
				t.Error("scanned a launcher that had exited")
			}
		})
	}
}

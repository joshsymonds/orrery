package providercli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewerShell(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("needs bubblewrap")
	}
	for _, name := range []string{"muse", "antigravity"} {
		t.Run(name, func(t *testing.T) {
			home, work, tmp := t.TempDir(), t.TempDir(), t.TempDir()
			script := filepath.Join(home, name)
			if err := os.WriteFile(script, []byte(`#!/bin/sh
set -eu
python3 - <<'PY'
import os, tempfile
m,s = os.openpty()
os.close(s)
os.close(m)
with tempfile.TemporaryDirectory(dir=os.environ['XDG_RUNTIME_DIR']): pass
with tempfile.TemporaryDirectory(dir=os.environ["XDG_CACHE_HOME"]): pass
assert os.statvfs('.').f_flag & os.ST_RDONLY
assert os.statvfs('/').f_flag & os.ST_RDONLY
PY
touch "$HOME/state" "$TMPDIR/file"
if touch forbidden; then exit 1; fi
if [ "$1" = serve ]; then
  test -d .agents
  test -r file
fi
`), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "file"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			c := Config{
				Provider:  Provider{Home: home, Harness: name, Binary: script},
				ReadOnly:  true,
				Step:      true,
				MCPBinary: script,
				Session:   "probe",
				Dir:       work,
			}
			if err := c.Check(); err != nil {
				t.Fatal(err)
			}
			cmd, err := c.command(t.Context(), tmp)
			if err != nil {
				t.Fatal(err)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %s", err, out)
			}
			if err := c.Check(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Some CI runners support the outer namespace but deny a nested user
// namespace. Probe the host independently of Vada before this integration test.
func TestNestedMuseShell(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("needs bubblewrap")
	}
	const nested = "bwrap --unshare-user --unshare-net --unshare-pid --ro-bind / / --dev /dev --proc /proc -- "
	probe := exec.CommandContext(
		t.Context(),
		"bwrap",
		"--unshare-pid",
		"--ro-bind",
		"/",
		"/",
		"--dev",
		"/dev",
		"--proc",
		"/proc",
		"--",
		"/bin/sh",
		"-c",
		nested+"/bin/sh -c true",
	)
	if out, err := probe.CombinedOutput(); err != nil {
		if !strings.Contains(string(out), "No permissions to create a new namespace") {
			t.Fatal(err, string(out))
		}
		t.Skipf("nested user namespaces unavailable: %s", out)
	}
	home, work := t.TempDir(), t.TempDir()
	script := filepath.Join(home, "muse")
	if err := os.WriteFile(
		script,
		[]byte("#!/bin/sh\n"+nested+"/bin/sh -c 'test -d .agents && test -r file'\n"),
		0700,
	); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	c := Config{
		Provider: Provider{Home: home, Harness: "muse", Binary: script},
		ReadOnly: true,
		Step:     true,
		Dir:      work,
		Session:  "probe",
	}
	cmd, err := c.command(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatal(runErr, string(out))
	}
}

package holderhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
)

// stepMCPDecoded is the --mcp-config document a step takes, as a test reads it back. Env is read so that a server with
// an env is seen as having one.
type stepMCPDecoded struct {
	MCPServers map[string]struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	} `json:"mcpServers"`
}

// launchStep starts the step session id on l in a new directory, and returns the session and the directory. As launch
// does, it clears the session's holder when the test ends.
func launchStep(t *testing.T, l *Local, id string) (*session.Attached, string) {
	t.Helper()
	dir := t.TempDir()
	sess, err := l.Launch(t.Context(), Spec{Session: id, Dir: dir, Step: true})
	if err != nil {
		t.Fatalf("Launch step %s: %v", id, err)
	}
	t.Cleanup(func() {
		if err := l.Clear(context.Background(), id); err != nil {
			t.Errorf("clear session %s: %v", id, err)
		}
	})
	return sess, dir
}

func TestLocalHostStepMCPServerRunsOrreryOfLaunchingHost(t *testing.T) {
	t.Parallel()
	l := testLocal(t, fakeClaude(t), false)
	sess, dir := launchStep(t, l, "step-mcp")
	awaitFirstLine(t, sess)

	args := readArgs(t, dir)
	if !slices.Contains(args, "--strict-mcp-config") {
		t.Fatalf("step arguments %q have no --strict-mcp-config", args)
	}
	orrery, err := holder.Binary("")
	if err != nil {
		t.Fatalf("holder.Binary: %v", err)
	}
	var doc stepMCPDecoded
	if err := json.Unmarshal([]byte(argAfter(t, args, "--mcp-config")), &doc); err != nil {
		t.Fatalf("decode --mcp-config: %v", err)
	}
	if len(doc.MCPServers) != 1 {
		t.Fatalf("--mcp-config servers = %+v, want only orrery", doc.MCPServers)
	}
	server, ok := doc.MCPServers["orrery"]
	if !ok {
		t.Fatalf("--mcp-config servers = %+v, want orrery", doc.MCPServers)
	}
	if server.Command != orrery {
		t.Errorf("orrery server runs %q, want the launching host's %q", server.Command, orrery)
	}
	if want := []string{"mcp", "--step"}; !slices.Equal(server.Args, want) {
		t.Errorf("orrery server args = %q, want %q", server.Args, want)
	}
	if server.Env != nil {
		t.Errorf("orrery server env = %+v, want none", server.Env)
	}
}

func TestLocalHostNonStepMCPServerHasNoMCPConfig(t *testing.T) {
	t.Parallel()
	l := testLocal(t, fakeClaude(t), true)
	sess, dir := launch(t, l, "plain-mcp")
	awaitFirstLine(t, sess)

	if args := readArgs(t, dir); slices.Contains(args, "--mcp-config") {
		t.Fatalf("non-step arguments %q carry --mcp-config, want none", args)
	}
}

func TestLocalHostStepMCPServerFailsLaunchWhenOrreryUnresolved(t *testing.T) {
	// Not parallel: it empties PATH, so orrery cannot be found on the host.
	l := testLocal(t, fakeClaude(t), false)
	t.Setenv("PATH", "")
	dir := t.TempDir()
	_, err := l.Launch(t.Context(), Spec{Session: "unresolved-mcp", Dir: dir, Step: true})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Launch with no orrery on PATH error = %v, want exec.ErrNotFound", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "args")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("claude ran before the launch failed: stat args = %v", statErr)
	}
}

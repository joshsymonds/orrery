package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rolesFileText is an invented role file: a role with no fields but its harness, a role with every field, and a role
// whose tools list is empty.
const rolesFileText = `[judge]
harness = "claude"

[planner]
harness = "claude"
model = "opus"
effort = "high"
prompt = """Plan the change.
Keep it small."""
writer_guide = """Use the shared interface.
Run the focused check."""

[planner.tools]
allow = ["Read", "Grep"]
deny = ["Bash"]

[reviewer]
harness = "claude"

[reviewer.tools]
allow = []
deny = ["Bash", "Edit"]
`

// rolesFileOutput is what `orrery roles` prints for rolesFileText: each role sorted by name, with its fields, the
// arguments its step runs with and the flags its Director runs with.
const rolesFileOutput = `role judge
  harness: claude
  model: (default)
  effort: (default)
  prompt: (default)
  tools.allow: every tool
  tools.deny: none
  step: --agents {"judge":{"description":"orrery role judge","prompt":""}} --agent judge --strict-mcp-config
  director: (none)
role planner
  harness: claude
  model: opus
  effort: high
  prompt:
    Plan the change.
    Keep it small.
  writer_guide:
    Use the shared interface.
    Run the focused check.
  tools.allow: Read,Grep
  tools.deny: Bash
  step: --effort high --agents {"planner":{"description":"orrery role planner","disallowedTools":["Bash"],"effort":"high","model":"opus","prompt":"Plan the change.\nKeep it small.","tools":["Read","Grep","StructuredOutput"]}} --agent planner --strict-mcp-config
  director: --model opus --effort high --append-system-prompt Plan the change.
Keep it small. --tools Read,Grep --disallowedTools Bash
role reviewer
  harness: claude
  model: (default)
  effort: (default)
  prompt: (default)
  tools.allow: none
  tools.deny: Bash,Edit
  step: --agents {"reviewer":{"description":"orrery role reviewer","disallowedTools":["Bash","Edit"],"prompt":"","tools":["StructuredOutput"]}} --agent reviewer --strict-mcp-config
  director: --tools "" --disallowedTools Bash,Edit
`

// TestRoleFileRendersEachRoleFromFlag prints the roles of an invented role file given by --file: each role sorted by
// name, with its fields, its step rendering and its Director rendering.
func TestRoleFileRendersEachRoleFromFlag(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "role-definitions.toml")
	writeFile(t, path, rolesFileText)

	var stdout, stderr bytes.Buffer
	code := run([]string{"roles", "--file", path}, nil, &stdout, &stderr, envFrom(nil))
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitOK, stderr.String())
	}
	if stdout.String() != rolesFileOutput {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout.String(), rolesFileOutput)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
}

func TestRoleFileRendersCodexWithoutClaudeFlags(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "role-definitions.toml")
	writeFile(t, path, `[reviewer]
harness = "codex"
model = "gpt-5"
effort = "high"
prompt = "Check the change."
[reviewer.tools]
deny = ["Agent"]
`)
	var stdout, stderr bytes.Buffer
	code := run([]string{"roles", "--file", path}, nil, &stdout, &stderr, envFrom(nil))
	if code != exitOK || stderr.Len() != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	const native = `codex app-server config: {"harness":"codex","model":"gpt-5","effort":"high",` +
		`"prompt":"Check the change.","disallowedTools":["Agent"]}`
	for _, want := range []string{"harness: codex", "step: " + native, "director: " + native} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output missing %q:\n%s", want, stdout.String())
		}
	}
	for _, wrong := range []string{"--agent", "--append-system-prompt", "StructuredOutput"} {
		if strings.Contains(stdout.String(), wrong) {
			t.Errorf("Codex role includes %q:\n%s", wrong, stdout.String())
		}
	}
}

// TestRoleFileRendersEachRoleFromXDGConfigHome prints the roles of the role file under an invented XDG_CONFIG_HOME,
// which orrery roles reads when it is given no --file.
func TestRoleFileRendersEachRoleFromXDGConfigHome(t *testing.T) {
	t.Parallel()
	xdg := t.TempDir()
	path := filepath.Join(xdg, "orrery", "role-definitions.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, rolesFileText)

	var stdout, stderr bytes.Buffer
	code := run([]string{"roles"}, nil, &stdout, &stderr, envFrom(map[string]string{"XDG_CONFIG_HOME": xdg}))
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitOK, stderr.String())
	}
	if stdout.String() != rolesFileOutput {
		t.Errorf("stdout =\n%s\nwant\n%s", stdout.String(), rolesFileOutput)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
}

// TestRoleFileBadFileExitsNonZeroNamingIt gives orrery roles a file that does not parse and a file that is absent. Each
// exits 1, prints nothing, and names the file on stderr.
func TestRoleFileBadFileExitsNonZeroNamingIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	unknown := filepath.Join(dir, "unknown.toml")
	writeFile(t, unknown, "[judge]\nharness = \"claude\"\nbogus = \"opus\"\n")
	missing := filepath.Join(dir, "missing.toml")

	for _, tc := range []struct{ name, path string }{
		{"unknown key", unknown},
		{"missing file", missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := run([]string{"roles", "--file", tc.path}, nil, &stdout, &stderr, envFrom(nil))
			if code != exitFailure {
				t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, exitFailure, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.path) {
				t.Errorf("stderr = %q, want it to name %s", stderr.String(), tc.path)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
		})
	}
}

// TestRoleFileIsListedInUsage lists orrery roles on its own line in the usage text, with what it prints.
func TestRoleFileIsListedInUsage(t *testing.T) {
	t.Parallel()
	for _, line := range strings.Split(usageText, "\n") {
		if strings.HasPrefix(line, "  roles [--file PATH]") &&
			strings.Contains(line, "print each role of the role file") {
			return
		}
	}
	t.Errorf("usage text does not list roles with its description:\n%s", usageText)
}

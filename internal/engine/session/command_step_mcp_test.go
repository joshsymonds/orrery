package session

import (
	"slices"
	"testing"
)

// testOrrery is a synthetic absolute path of the orrery binary that a step's MCP server runs.
const testOrrery = "/home/user/.local/bin/orrery"

// testMCPConfig is a step's --mcp-config document: its only server is orrery, run as `<orrery> mcp --step`, with no env.
const testMCPConfig = `{"mcpServers":{"orrery":{"command":"` + testOrrery + `","args":["mcp","--step"]}}}`

func TestCommandStepMCPServerWithoutAgent(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.MCPConfig = testMCPConfig
	cmd, err := Command(cfg)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	want := append(wantSessionArgs(testClaude, testMode), "--strict-mcp-config", "--mcp-config", testMCPConfig)
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("Args =\n%q\nwant\n%q", cmd.Args, want)
	}
}

func TestCommandStepMCPServerWithAgent(t *testing.T) {
	t.Parallel()
	cfg := testConfig()
	cfg.Agent = testAgent
	cfg.MCPConfig = testMCPConfig
	cmd, err := Command(cfg)
	if err != nil {
		t.Fatalf("Command: %v", err)
	}
	want := append(wantSessionArgs(testClaude, testMode),
		"--agent", testAgent, "--strict-mcp-config", "--mcp-config", testMCPConfig)
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("Args =\n%q\nwant\n%q", cmd.Args, want)
	}
}

func TestCommandNonStepMCPServerHasNoMCPConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		agent string
	}{
		{name: "without agent"},
		{name: "with agent", agent: testAgent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := testConfig()
			cfg.Agent = tc.agent
			cmd, err := Command(cfg)
			if err != nil {
				t.Fatalf("Command: %v", err)
			}
			if slices.Contains(cmd.Args, "--mcp-config") {
				t.Errorf("Args %q carry --mcp-config, want none for a non-step session", cmd.Args)
			}
			// Only an agent keeps its lone --strict-mcp-config, as it does without a step's MCP config.
			if got := slices.Contains(cmd.Args, "--strict-mcp-config"); got != (tc.agent != "") {
				t.Errorf("Args %q carry --strict-mcp-config = %v, want %v", cmd.Args, got, tc.agent != "")
			}
		})
	}
}

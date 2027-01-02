package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/vada/internal/engine/proc"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/protocol"
)

// ShellArgs returns the arguments that run program through a shell: the shell's login flag when login
// is true, then -c with the exec form, then argv0 and program as the exec'd argument vector, followed
// by args. The shell replaces itself with program, so program sees argv0 as its name.
func ShellArgs(login bool, argv0, program string, args ...string) []string {
	var out []string
	if login {
		out = append(out, "-l")
	}
	out = append(out, "-c", `exec "$@"`, argv0, program)
	return append(out, args...)
}

// Config describes one session start. Shell is the owner's login shell, Claude the claude binary, Dir
// the working directory, Resume a session id to resume or empty, Model the model alias to run or empty,
// Name Vada's name for the session, Agent the claude agent to run or empty, Agents the JSON object of
// inline agent definitions claude takes as its --agents argument or empty, Schema the JSON schema
// claude must return its result in or empty, Settings the JSON settings claude takes as its one
// --settings argument or empty, MCPConfig the JSON MCP config claude takes as its --mcp-config argument
// or empty, HolderScope the absolute path of systemd-run that runs the session's holder in its own user
// scope or empty to start the holder plainly, StateDir the state directory that holds the session's
// holder or empty for a private directory per session, and Environ the daemon's environment.
// Effort is the claude effort level the session runs at, or empty. AppendSystemPrompt is the text
// claude appends to its system prompt, or empty. Tools is the set of tools the session may use: nil means unset,
// which leaves every tool, and a non-nil list, even an empty one, means only those tools. DisallowedTools is the
// tools the session may not use, or none.
type Config struct {
	Shell              string
	Claude             string
	Dir                string
	PermissionMode     string
	Resume             string
	Model              string
	Agent              string
	Agents             string
	Schema             string
	Settings           string
	MCPConfig          string
	Step               bool
	Name               string
	HolderScope        string
	StateDir           string
	Environ            []string
	Effort             string
	AppendSystemPrompt string
	Tools              []string
	DisallowedTools    []string
}

// Command returns the process that starts a headless session: the owner's login shell execs claude in
// the stream-json form with the permission prompt tool on stdio and the configured permission mode. It
// takes Settings as its --settings argument when set, resumes Resume when set, runs Model when set,
// takes role flags when set, Agents as --agents and MCPConfig as --mcp-config with a
// strict MCP config when set, runs Agent with a strict MCP config when set, and returns Schema as its
// result when set. The environment is Environ without the names dropsEnv drops, then the
// session marker. An error is returned, with no Command, when Shell or Claude is not absolute, or when
// Dir, PermissionMode or Name is empty.
func Command(cfg Config) (proc.Config, error) {
	for _, path := range []struct{ name, value string }{
		{"shell", cfg.Shell}, {"claude", cfg.Claude},
	} {
		if !filepath.IsAbs(path.value) {
			return proc.Config{}, fmt.Errorf("session %s %q: %w", path.name, path.value, proc.ErrPathNotAbsolute)
		}
	}
	if cfg.Dir == "" {
		return proc.Config{}, errors.New("session working directory is empty")
	}
	if cfg.PermissionMode == "" {
		return proc.Config{}, errors.New("session permission mode is empty")
	}
	if cfg.Name == "" {
		return proc.Config{}, errors.New("session name is empty")
	}
	args := ShellArgs(true, "vada-session", cfg.Claude, "-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--permission-mode", cfg.PermissionMode,
	)
	if cfg.Settings != "" {
		args = append(args, "--settings", cfg.Settings)
	}
	if cfg.Resume != "" {
		args = append(args, "--resume", cfg.Resume)
	}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	args = appendRoleFlags(args, cfg)
	if cfg.Agents != "" {
		args = append(args, "--agents", cfg.Agents)
	}
	if cfg.Agent != "" {
		args = append(args, "--agent", cfg.Agent)
	}
	args = append(args, mcpArgs(cfg)...)
	if cfg.Schema != "" {
		args = append(args, "--json-schema", cfg.Schema)
	}
	env := make([]string, 0, len(cfg.Environ)+1)
	for _, entry := range cfg.Environ {
		if !dropsEnv(envName(entry)) {
			env = append(env, entry)
		}
	}
	env = append(env, protocol.EnvSession+"="+cfg.Name)
	return proc.Config{
		Path: cfg.Shell,
		Args: args,
		Dir:  cfg.Dir,
		Env:  env,
	}, nil
}

// mcpArgs returns the MCP arguments of cfg: with an MCP config, --strict-mcp-config and --mcp-config with it; otherwise,
// with an agent, a lone --strict-mcp-config, which keeps the agent's MCP servers off. Without either, none.
func mcpArgs(cfg Config) []string {
	switch {
	case cfg.MCPConfig != "":
		return []string{"--strict-mcp-config", "--mcp-config", cfg.MCPConfig}
	case cfg.Agent != "":
		return []string{"--strict-mcp-config"}
	}
	return nil
}

// appendRoleFlags appends to args the flags a role gives a session: --effort, --append-system-prompt, --tools and
// --disallowedTools, each only when its Config field is set. Tools is set when it is non-nil, so an empty list passes an
// empty argument.
func appendRoleFlags(args []string, cfg Config) []string {
	if cfg.Effort != "" {
		args = append(args, "--effort", cfg.Effort)
	}
	if cfg.AppendSystemPrompt != "" {
		args = append(args, "--append-system-prompt", cfg.AppendSystemPrompt)
	}
	if cfg.Tools != nil {
		args = append(args, "--tools", strings.Join(cfg.Tools, ","))
	}
	if len(cfg.DisallowedTools) > 0 {
		args = append(args, "--disallowedTools", strings.Join(cfg.DisallowedTools, ","))
	}
	return args
}

// Start starts a headless session in cfg: it builds the process with Command, starts it under its holder
// with holder.Launch and runs a Session on it. ctx bounds only the launch: once the holder serves, the
// session no longer depends on it. When the session cannot open, New has already stopped the process.
func Start(ctx context.Context, cfg Config) (*Session, error) {
	command, err := Command(cfg)
	if err != nil {
		return nil, err
	}
	process, err := holder.Launch(ctx, holder.LaunchConfig{
		Scope:    cfg.HolderScope,
		StateDir: cfg.StateDir,
		Session:  cfg.Name,
		Step:     cfg.Step,
		Child:    command,
	})
	if err != nil {
		return nil, fmt.Errorf("session: start process: %w", err)
	}
	return New(process)
}

// dropsEnv reports whether a session never inherits the environment variable name: the tmux markers,
// the summarizer marker and any stale session marker.
func dropsEnv(name string) bool {
	switch name {
	case "TMUX", "TMUX_PANE", "VADA_SUMMARIZER", protocol.EnvSession:
		return true
	}
	return false
}

// envName returns the name of an environment entry: the text before its first "=", or the whole entry
// when it has none.
func envName(entry string) string {
	name, _, _ := strings.Cut(entry, "=")
	return name
}

package holderhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/proc"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
)

// CodexConfig is the controller's thread and turn configuration, shared by launch and readoption.
func CodexConfig(spec Spec) codex.Config {
	return codex.Config{
		ReconcileHistory: spec.ReconcileHistory,
		Dir:              spec.Dir, Resume: spec.Resume, Model: spec.Model, Effort: spec.Effort,
		Instructions: spec.AppendSystemPrompt, Schema: spec.Schema, Step: spec.Step, ReadOnly: spec.ReadOnly,
		Tools: spec.Tools, DisallowedTools: spec.DisallowedTools,
	}
}

// AttachCodex starts the protocol exactly once, over the local process or the fleet follow.
func AttachCodex(ctx context.Context, process session.Process, spec Spec) (*session.Attached, error) {
	driver, err := codex.New(ctx, process, CodexConfig(spec))
	if err != nil {
		return nil, fmt.Errorf("start Codex session %s: %w", spec.Session, err)
	}
	return &session.Attached{Driver: driver, Harness: roles.HarnessCodex}, nil
}

// LaunchCodex starts only the app-server. A node detaches from this raw process without
// initializing it; the controller owns the handshake and the thread, even after redelivery.
func (l *Local) LaunchCodex(ctx context.Context, spec Spec) (*holder.Process, error) {
	if err := checkCodex(spec); err != nil {
		return nil, err
	}
	if err := checkCodexProject(spec.Dir); err != nil {
		return nil, err
	}
	program := l.cfg.Codex
	if program == "" {
		program = "codex"
	}
	binary, err := exec.LookPath(program)
	if err != nil {
		return nil, fmt.Errorf("find codex: %w", err)
	}
	args, err := l.codexArgs(spec)
	if err != nil {
		return nil, err
	}
	home, err := l.codexHome()
	if err != nil {
		return nil, fmt.Errorf("prepare isolated Codex home: %w", err)
	}
	env := append(l.codexEnv(home, spec), holder.CodexMetadataEnv+"="+spec.Session)
	if !spec.ReadOnly {
		tool, resolveErr := holder.Binary("")
		if resolveErr != nil {
			return nil, fmt.Errorf("resolve hook: %w", resolveErr)
		}
		env = append(env, "ORRERY_LANGUAGE_TOOL="+tool, "ORRERY_LANGUAGE_ROOT="+spec.Dir)
	}
	process, err := holder.Launch(ctx, holder.LaunchConfig{
		Scope: l.cfg.Scope, StateDir: l.cfg.StateDir, Session: spec.Session,
		Child: proc.Config{Path: binary, Dir: spec.Dir, Args: args, Env: env},
	})
	if err != nil {
		return nil, fmt.Errorf("start Codex app-server: %w", err)
	}
	return process, nil
}

func checkCodex(spec Spec) error {
	switch {
	case spec.Harness != roles.HarnessCodex:
		return fmt.Errorf("codex: invalid harness %q", spec.Harness)
	case spec.Agents != "":
		return errors.New("codex: Claude inline agents are unsupported")
	case spec.Tools != nil:
		return errors.New(
			"codex: cannot enforce a tools allow list; omit it and select the appropriate step permissions",
		)
	case !filepath.IsAbs(spec.Dir):
		return fmt.Errorf("codex: working directory %q must be absolute", spec.Dir)
	}
	for _, tool := range spec.DisallowedTools {
		if tool != "Agent" && tool != "Task" && tool != "Bash" {
			return fmt.Errorf("codex: cannot enforce denied tools: %q", tool)
		}
	}
	return nil
}

// The app-server can start MCP servers before thread/start. Give it the launch policy
// up front, without consulting a login shell or sharing per-session config files.
func (l *Local) codexArgs(spec Spec) ([]string, error) {
	orrery, err := holder.Binary("")
	if err != nil {
		return nil, fmt.Errorf("codex: MCP server: %w", err)
	}
	socket, err := protocol.SocketPath(
		l.cfg.Socket,
		func(name string) string { value, _ := EnvironValue(l.cfg.Environ, name); return value },
	)
	if err != nil {
		return nil, fmt.Errorf("codex: MCP socket: %w", err)
	}
	serverArgs := []string{"--socket", socket, "mcp"}
	if spec.Step {
		serverArgs = append(serverArgs, "--step")
	}
	// JSON string arrays are TOML arrays of basic strings, including escaped path characters.
	encoded, err := json.Marshal(serverArgs)
	if err != nil {
		return nil, fmt.Errorf("encode Codex MCP server arguments: %w", err)
	}
	command, err := json.Marshal(orrery)
	if err != nil {
		return nil, fmt.Errorf("encode Codex MCP binary: %w", err)
	}
	envVars := protocol.EnvSession
	if spec.Generation != 0 {
		envVars += `","` + protocol.EnvGeneration
	}
	sandbox := fmt.Sprintf("sandbox_mode=%q", CodexConfig(spec).SandboxMode())
	args := []string{
		"app-server",
		"--stdio",
		"-c",
		`agents.enabled=false`,
		"-c",
		`features.multi_agent_v2=false`,
		"-c",
		`features.apps=false`,
		"-c",
		`features.goals=false`,
		"-c",
		`features.plugins=false`,
		"-c",
		fmt.Sprintf("features.hooks=%t", !spec.ReadOnly),
		"-c",
		fmt.Sprintf("approval_policy=%q", codex.ApprovalPolicy),
		"-c",
		sandbox,
		"-c",
		`project_doc_fallback_filenames=["CLAUDE.md"]`,
		"-c",
		"mcp_servers.orrery.command=" + string(command),
		"-c",
		"mcp_servers.orrery.args=" + string(encoded),
		"-c",
		`mcp_servers.orrery.env_vars=["` + envVars + `"]`,
		"-c",
		`mcp_servers.orrery.required=true`,
		// With approval_policy=never, Codex rejects even step_list without an explicit
		// approval for the scoped server. Do not change the default for other tools.
		"-c",
		`mcp_servers.orrery.default_tools_approval_mode="approve"`,
	}
	// Codex's shell_tool switch controls both exec_command and write_stdin. A read-only
	// sandbox alone still permits commands, so honor an explicit shell denial separately.
	if !spec.ReadOnly {
		// Trust exactly this session flag command. Check the hash with app-server hooks/list.
		args = append(
			args,
			"-c",
			`hooks.PostToolUse=[{matcher="apply_patch",hooks=[{type="command",command="exec \"$ORRERY_LANGUAGE_TOOL\" language-hook"}]}]`,
			"-c",
			`hooks.state={"/<session-flags>/config.toml:post_tool_use:0:0"={trusted_hash="sha256:b93b513fb8d98d8a87f31224bb3f61fdadaa2f190afe18e1c3ed8400f136f020"}}`,
		)
	}
	if slices.Contains(spec.DisallowedTools, "Bash") {
		args = append(args, "-c", "features.shell_tool=false")
	}
	// A turn/start override alone leaves the provider's first request at the model
	// default. Set the app-server baseline on both fresh and resumed threads.
	if spec.Effort != "" {
		effort, encodeErr := json.Marshal(spec.Effort)
		if encodeErr != nil {
			return nil, fmt.Errorf("encode Codex reasoning effort: %w", encodeErr)
		}
		args = append(args, "-c", "model_reasoning_effort="+string(effort))
	}
	return args, nil
}

// Use the host's native login, never its personal settings or MCP servers. Codex resolves
// the auth symlink on token refresh, so credentials are neither copied nor sent over the fleet.
// Its history and thread database must outlive the holder for thread/resume.
func (l *Local) codexHome() (string, error) {
	user, err := StampHome(l.cfg.Environ)
	if err != nil {
		return "", err
	}
	source, _ := EnvironValue(l.cfg.Environ, "CODEX_HOME")
	if source == "" {
		source = filepath.Join(user, ".codex")
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(l.cfg.StateDir) {
		return "", errors.New("codex: home and state directory must be absolute")
	}
	home := filepath.Join(l.cfg.StateDir, "codex-home")
	if filepath.Clean(source) == home {
		return "", errors.New("the Codex login directory must differ from Orrery's Codex home")
	}
	if prepareErr := prepareCodexDir(home); prepareErr != nil {
		return "", prepareErr
	}
	link, target := filepath.Join(home, "auth.json"), filepath.Join(source, "auth.json")
	if err = os.Symlink(target, link); errors.Is(err, fs.ErrExist) {
		current, readErr := os.Readlink(link)
		if readErr != nil || current != target {
			return "", errors.New("codex: home already has a different login; refusing to replace it")
		}
	} else if err != nil {
		return "", fmt.Errorf("link native sign-in: %w", err)
	}
	return home, nil
}

// Codex writes project trust on thread/start. Read only a private file in the
// managed home and never include TOML errors (which quote settings) in a refusal.
func prepareCodexDir(home string) error {
	if err := holder.PrepareDir(home); err != nil {
		return fmt.Errorf("prepare Codex directory: %w", err)
	}
	if err := rejectHooks(home); err != nil {
		return err
	}
	settings := filepath.Join(home, "config.toml")
	file, err := os.OpenFile(filepath.Clean(settings), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open Codex settings: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("inspect Codex settings: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || stat.Nlink != 1 || info.Mode() != 0o600 {
		return errors.New("codex: managed config.toml must be a private regular file owned by this user")
	}
	if !onlyProjectTrust(file) {
		return errors.New(
			"codex: only project trust is allowed in managed config.toml; keep personal settings in CODEX_HOME",
		)
	}
	return nil
}

func onlyProjectTrust(file *os.File) bool {
	var config map[string]map[string]map[string]string
	if _, err := toml.NewDecoder(file).Decode(&config); err != nil || len(config) != 1 || len(config["projects"]) == 0 {
		return false
	}
	for dir, project := range config["projects"] {
		if !filepath.IsAbs(dir) || len(project) != 1 || project["trust_level"] != "trusted" {
			return false
		}
	}
	return true
}

// Once trusted, Codex also loads .codex/config.toml from the working directory
// through the Git root. CLI overrides merge MCP tables and cannot remove extra servers.
func checkCodexProject(dir string) error {
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("resolve Codex working directory: %w", err)
	}
	root := cwd
	for parent := cwd; ; parent = filepath.Dir(parent) {
		if _, err = os.Lstat(filepath.Join(parent, ".git")); err == nil {
			root = parent
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("find Codex project root: %w", err)
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	for current := cwd; ; current = filepath.Dir(current) {
		if hookErr := rejectHooks(filepath.Join(current, ".codex")); hookErr != nil {
			return hookErr
		}
		file := filepath.Join(current, ".codex", "config.toml")
		if _, err = os.Lstat(file); err == nil {
			return fmt.Errorf("codex: %s can add tools; use a worktree without project settings", file)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("inspect project settings: %w", err)
		}
		if current == root {
			return nil
		}
	}
}

// The child and its tools get host execution paths, never ambient provider credentials
// or API endpoint overrides. The one session marker replaces any inherited marker.
func (l *Local) codexEnv(home string, spec Spec) []string {
	env := make([]string, 0, len(l.cfg.Environ))
	for _, entry := range l.cfg.Environ {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "HOME", "PATH", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TERM", "TZ", "TMPDIR",
			"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
			"SSL_CERT_FILE", "SSL_CERT_DIR", "NIX_SSL_CERT_FILE", "GRADLE_USER_HOME":
			env = append(env, entry)
		case "SSH_AUTH_SOCK", "GNUPGHOME":
			if !spec.ReadOnly {
				env = append(env, entry)
			}
		case protocol.EnvSocket:
			if l.cfg.Socket == "" {
				env = append(env, entry)
			}
		}
	}
	if l.cfg.Socket != "" {
		env = append(env, protocol.EnvSocket+"="+l.cfg.Socket)
	}
	if spec.Generation != 0 {
		env = append(env, fmt.Sprintf("%s=%d", protocol.EnvGeneration, spec.Generation))
	}
	return append(env, "CODEX_HOME="+home, protocol.EnvSession+"="+spec.Session)
}

func rejectHooks(dir string) error {
	file := filepath.Join(dir, "hooks.json")
	if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("codex: cannot isolate hooks in %s", file)
	}
	return nil
}

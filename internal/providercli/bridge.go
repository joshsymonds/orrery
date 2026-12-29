package providercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/roles"
)

const (
	mcpName          = "orrery"
	modelRequest     = 3
	interruptRequest = 5
	metaProvider     = "meta"
	sessionRequest   = 2
	promptRequest    = 4
	landlockRule     = "--landlock-rule"
	nameKey          = "name"
	valueKey         = "value"
	sessionKey       = "sessionId"
	commandKey       = "commandId"
)

// ConfigEnv carries node-resolved settings to the held adapter only.
const ConfigEnv = "ORRERY_PROVIDER_CONFIG"

// Config specifies the workspace, provider and scoped Vada MCP service.
type Config struct {
	Provider `json:"provider"`

	Dir          string `json:"dir"`
	Session      string `json:"session"`
	Generation   string `json:"generation,omitempty"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Resume       string `json:"resume"`
	Instructions string `json:"instructions"`
	Schema       string `json:"schema"`
	MCPBinary    string `json:"orrery"`
	Socket       string `json:"socket"`
	Step         bool   `json:"step"`
	ReadOnly     bool   `json:"readOnly"`
}

// Check validates settings before launching tools with node-user permissions.
func (c Config) Check() error {
	if !roles.Bridged(c.Harness) || !filepath.IsAbs(c.Dir) || !filepath.IsAbs(c.Home) || !filepath.IsAbs(c.Binary) ||
		!filepath.IsAbs(c.MCPBinary) ||
		c.Session == "" {
		return errors.New("invalid provider configuration")
	}
	if c.Schema != "" && !json.Valid([]byte(c.Schema)) {
		return errors.New("invalid step schema")
	}
	if err := c.checkWorkspace(); err != nil {
		return err
	}
	return c.checkHome()
}

func (c Config) checkWorkspace() error {
	// Both CLIs can start workspace hooks even when default customizations are off.
	root, resolveErr := filepath.EvalSymlinks(c.Dir)
	if resolveErr != nil {
		return fmt.Errorf("resolve workspace: %w", resolveErr)
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		for _, name := range []string{".agents", ".agent", ".antigravity", ".gemini", ".muse", ".mcp.json", ".claude/settings.json", ".claude/settings.local.json"} {
			path := filepath.Join(dir, name)
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				return fmt.Errorf("cannot start %s with unmanaged workspace settings at %s", c.Harness, path)
			}
		}
		// Do not mistake a user's personal tools above the repository for
		// project configuration. Neither CLI is given that user's HOME.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil || dir == filepath.Dir(dir) {
			break
		}
	}
	return nil
}

func (c Config) checkHome() error {
	if c.Harness == roles.HarnessMuse {
		for _, name := range []string{"config.toml", "settings.json", "hooks.json", "mcp.json", "plugins"} {
			if _, err := os.Lstat(filepath.Join(c.Home, ".config", "muse", name)); !os.IsNotExist(err) {
				return fmt.Errorf("unmanaged Muse %s", name)
			}
		}
	}
	if c.Harness == roles.HarnessAntigravity {
		base := filepath.Join(c.Home, ".gemini", "antigravity-cli")
		for _, name := range []string{"hooks.json", "mcp_config.json"} {
			if _, err := os.Lstat(filepath.Join(base, name)); !os.IsNotExist(err) {
				return fmt.Errorf("unmanaged Antigravity %s", name)
			}
		}
		var settings struct {
			UseG1Credits bool `json:"useG1Credits"`
		}
		// #nosec G304 -- fixed settings path under the node-owned subscription home.
		data, err := os.ReadFile(filepath.Join(base, "settings.json"))
		if err != nil && !os.IsNotExist(err) ||
			err == nil && (json.Unmarshal(data, &settings) != nil || settings.UseG1Credits) {
			return errors.New("check Antigravity settings and disable credit overages")
		}
	}
	return nil
}

func (c Config) command(ctx context.Context, tmp string) *exec.Cmd {
	args := []string{
		"acp",
		"--disable-telemetry",
		"--include-default-customizations=false",
		"--dangerously-skip-permissions",
	}
	if c.Harness == roles.HarnessMuse {
		args = []string{
			"serve",
			"--provider",
			metaProvider,
			"--contributor-mode",
			"off",
			"--trust-workspace",
			"--disable-request-user-input",
		}
		if c.ReadOnly {
			args = append(args, "--disable-write")
		} else {
			args = append(args, "--disable-sandbox")
		}
		if c.Model != "" {
			args = append(args, "--model", c.Model)
		}
	}
	exe := c.Binary
	if c.ReadOnly {
		// A plan prompt or approval mode doesn't prevent shell writes. Restrict the
		// entire process tree, including workspace tools, before the CLI starts.
		const rights = "write-file,remove-dir,remove-file,make-char,make-dir,make-reg,make-sock,make-fifo,make-block,make-sym,refer,truncate"
		args = append(
			[]string{
				"--no-new-privs",
				"--landlock-access",
				"fs:" + rights,
				landlockRule,
				"path-beneath:" + rights + ":" + c.Home,
				landlockRule,
				"path-beneath:" + rights + ":" + tmp,
				landlockRule,
				"path-beneath:write-file:/dev/null",
				"--",
				exe,
			},
			args...)
		exe = "setpriv"
	}
	// #nosec G204 -- node-resolved CLI or setpriv, with separate arguments and no shell.
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = append(c.Env(), "TMPDIR="+tmp, "ORRERY_SESSION="+c.Session)
	cmd.Dir = c.Dir
	cmd.WaitDelay = time.Second
	return cmd
}

type obj = map[string]any
type packet struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code int `json:"code"`
	} `json:"error"`
}

type command struct {
	Type      string `json:"type"`
	UUID      string `json:"uuid"`
	RequestID string `json:"request_id"` //nolint:tagliatelle // Fixed wire key.
	Message   struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"message"`
	Request struct {
		Subtype      string `json:"subtype"`
		CancelQueued bool   `json:"cancel_queued"` //nolint:tagliatelle // Fixed wire key.
		MessageUUID  string `json:"message_uuid"`  //nolint:tagliatelle // Fixed wire key.
	} `json:"request"`
}

type bridge struct {
	catalog string
	Config
	in, out             *json.Encoder
	stream              <-chan packet
	thread, model, turn string
	active              string
	pending             []command
	cancel              bool
	answer              strings.Builder
	message             string
	seq                 int
	tools               map[string]string
}

func scan[T any](ctx context.Context, r io.Reader) <-chan T {
	ch := make(chan T)
	go func() {
		defer close(ch)
		s := bufio.NewScanner(r)
		const maxPacket = 32 << 20
		s.Buffer(nil, maxPacket)
		for s.Scan() {
			var v T
			if json.Unmarshal(s.Bytes(), &v) != nil {
				return
			}
			select {
			case ch <- v:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

// Serve is the held child. Only normalized events go into the holder's spool.
// The provider's connection stays live when the controller disconnects.
func Serve(ctx context.Context, raw string, stdin io.Reader, stdout io.Writer) error {
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return errors.New("missing provider configuration")
	}
	if err := c.Check(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "orrery-session-*")
	if err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	defer cleanTemp(tmp)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := c.command(ctx, tmp)
	w, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open provider input: %w", err)
	}
	r, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open provider output: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("launch %s: %w", c.Harness, err)
	}
	defer func() {
		_ = w.Close()
		stop()
		// The context stops a persistent server, so a signal exit is expected.
		if waitErr := cmd.Wait(); waitErr != nil && cmd.ProcessState == nil {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).WarnContext(ctx, "wait for provider", "error", waitErr)
		}
	}()
	b := bridge{
		Config: c,
		in:     json.NewEncoder(w),
		out:    json.NewEncoder(stdout),
		stream: scan[packet](ctx, r),
		tools:  map[string]string{},
	}
	if c.ReadOnly {
		// Read-only children cannot update the other subscription's local state.
		// Pass only the discovered names and IDs to their scoped MCP server.
		snapshot, marshalErr := json.Marshal(Catalog(ctx, filepath.Dir(c.Home)))
		if marshalErr != nil {
			return fmt.Errorf("snapshot provider catalog: %w", marshalErr)
		}
		b.catalog = string(snapshot)
	}
	return b.run(ctx, stdin)
}

func (b *bridge) run(ctx context.Context, stdin io.Reader) error {
	if err := b.setup(); err != nil {
		_ = b.out.Encode(session.BridgeFrame{Failure: err.Error()})
		return err
	}
	if err := b.emit(
		session.BridgeFrame{Ready: &session.Started{SessionID: b.thread, Model: b.model}},
	); err != nil {
		return err
	}
	var err error
	calls := scan[command](ctx, stdin)
	for {
		select {
		case <-ctx.Done():
			return nil
		case call, ok := <-calls:
			if !ok {
				return nil
			}
			err = b.handle(call)
		case msg, ok := <-b.stream:
			if !ok {
				return errors.New("provider connection closed")
			}
			err = b.event(msg)
		}
		if err != nil {
			return err
		}
	}
}

func encode(enc *json.Encoder, msg any) error {
	if err := enc.Encode(msg); err != nil {
		return fmt.Errorf("send provider message: %w", err)
	}
	return nil
}

func (b *bridge) emit(msg any) error { return encode(b.out, msg) }

func (b *bridge) rpc(id any, method string, params obj) error {
	req := obj{"jsonrpc": "2.0", "method": method, "params": params}
	if id != nil {
		req["id"] = id
	}
	return encode(b.in, req)
}

func (b *bridge) request(msg packet) error {
	return encode(b.in,
		obj{"jsonrpc": "2.0", "id": msg.ID, "error": obj{"code": -32601, "message": "unsupported client capability"}},
	)
}

func (b *bridge) call(id int, method string, p obj, reply any) error {
	if err := b.rpc(id, method, p); err != nil {
		return err
	}
	for msg := range b.stream {
		if msg.Method != "" {
			if len(msg.ID) > 0 {
				if err := b.request(msg); err != nil {
					return err
				}
			}
			continue
		}
		if string(msg.ID) != fmt.Sprint(id) {
			return fmt.Errorf("unexpected %s response", method)
		}
		if msg.Error != nil {
			return fmt.Errorf("%s failed (%d), check sign-in, model and thread on this node", method, msg.Error.Code)
		}
		if reply == nil {
			return nil
		}
		if err := json.Unmarshal(msg.Result, reply); err != nil {
			return fmt.Errorf("decode %s: %w", method, err)
		}
		return nil
	}
	return fmt.Errorf("%s exited during %s, check CLI version, login and sandbox support", b.Harness, method)
}

func (b *bridge) setup() error {
	args := []string{"--socket", b.Socket, "mcp"}
	if b.Step {
		args = append(args, "--step")
	}
	info := obj{nameKey: mcpName, "version": "1"}
	if b.Harness == roles.HarnessMuse {
		return b.museSetup(info, args)
	}
	return b.googleSetup(info, args)
}

type acpModel struct {
	ModelID string `json:"modelId"`
}

func (b *bridge) googleSetup(info obj, args []string) error {
	var init struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := b.call(
		1,
		"initialize",
		obj{"protocolVersion": 1, "clientInfo": info, "clientCapabilities": obj{}},
		&init,
	); err != nil {
		return err
	}
	if init.ProtocolVersion != 1 {
		return errors.New("unsupported Antigravity ACP version")
	}
	server := obj{
		nameKey:   mcpName,
		"command": b.MCPBinary,
		"args":    args,
		"env": []obj{
			{nameKey: "ORRERY_SESSION", valueKey: b.Session},
			{nameKey: "ORRERY_SESSION_GENERATION", valueKey: b.Generation},
			{nameKey: "ORRERY_PROVIDER_STATE", valueKey: filepath.Dir(b.Home)},
			{nameKey: "ORRERY_MODEL_CATALOG", valueKey: b.catalog},
		},
	}
	params := obj{
		"cwd":        b.Dir,
		"mcpServers": []obj{server},
		"_meta":      obj{"antigravity": obj{"systemPrompt": obj{"append": b.Instructions}}},
	}
	method := "session/new"
	if b.Resume != "" {
		method = "session/resume"
		params[sessionKey] = b.Resume
	}
	var reply struct {
		SessionID string `json:"sessionId"`
		Models    struct {
			CurrentModelID  string     `json:"currentModelId"`
			AvailableModels []acpModel `json:"availableModels"`
		} `json:"models"`
	}
	if err := b.call(sessionRequest, method, params, &reply); err != nil {
		return err
	}
	b.thread = reply.SessionID
	if b.thread == "" {
		b.thread = b.Resume
	}
	if b.thread == "" || b.Resume != "" && b.thread != b.Resume {
		return errors.New("unexpected Antigravity session")
	}
	b.model = reply.Models.CurrentModelID
	return b.selectModel(reply.Models.AvailableModels)
}

func (b *bridge) selectModel(available []acpModel) error {
	want := b.Model
	if b.Effort != "" {
		if want == "" {
			want = b.model
		}
		for _, tier := range []string{"low", "medium", "high", "xhigh", "max"} {
			want = strings.TrimSuffix(want, "-"+tier)
		}
		want += "-" + b.Effort
	}
	if want != "" && want != b.model {
		if !slices.ContainsFunc(
			available,
			func(m acpModel) bool { return m.ModelID == want },
		) {
			return fmt.Errorf("requested Antigravity model %q unavailable, see model_list", want)
		}
		if err := b.call(
			modelRequest,
			"session/set_model",
			obj{sessionKey: b.thread, "modelId": want},
			nil,
		); err != nil {
			return err
		}
		b.model = want
	}
	if b.model == "" {
		return errors.New("missing Antigravity model")
	}
	return nil
}

func commandID() string { return uuid.Must(uuid.NewV7()).String() }

func (b *bridge) museSetup(info obj, args []string) error {
	var init struct {
		GrantedCapabilities []string `json:"grantedCapabilities"`
	}
	if err := b.call(
		1,
		"initialize",
		obj{"clientInfo": info, "capabilities": obj{"requestedCapabilities": []string{"sessionMcp"}}},
		&init,
	); err != nil {
		return err
	}
	if !slices.Contains(init.GrantedCapabilities, "sessionMcp") {
		return errors.New("expected Muse Code to grant sessionMcp support")
	}
	if err := b.rpc(nil, "initialized", obj{}); err != nil {
		return err
	}
	server := obj{
		"transport": "stdio",
		"framing":   "lineDelimitedJson",
		"mode":      "required",
		"command":   b.MCPBinary,
		"args":      args,
		"env": obj{
			"ORRERY_SESSION":            b.Session,
			"ORRERY_SESSION_GENERATION": b.Generation,
			"ORRERY_PROVIDER_STATE":     filepath.Dir(b.Home),
			"ORRERY_MODEL_CATALOG":      b.catalog,
		},
	}
	cfg := obj{"developerPrompt": b.Instructions, "mcpServers": obj{mcpName: server}}
	params := obj{commandKey: commandID(), "config": cfg}
	method := "session/start"
	if b.Resume != "" {
		method = "session/resume"
		params[sessionKey] = b.Resume
	} else {
		params["workspaceRoot"] = b.Dir
		params["approvalMode"] = "allowAll"
	}
	var reply struct {
		Session struct {
			SessionID     string `json:"sessionId"`
			ModelID       string `json:"modelId"`
			ProviderID    string `json:"providerId"`
			WorkspaceRoot string `json:"workspaceRoot"`
		} `json:"session"`
	}
	if err := b.call(sessionRequest, method, params, &reply); err != nil {
		return err
	}
	s := reply.Session
	if s.SessionID == "" || b.Resume != "" && s.SessionID != b.Resume || s.ProviderID != metaProvider ||
		s.ModelID == "" ||
		b.Model != "" && s.ModelID != b.Model ||
		s.WorkspaceRoot != "" && filepath.Clean(s.WorkspaceRoot) != filepath.Clean(b.Dir) {
		return errors.New("unexpected Muse Code workspace, model or session")
	}
	b.thread, b.model = s.SessionID, s.ModelID
	return nil
}

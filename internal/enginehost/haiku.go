package enginehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// haikuDefaultTimeout applies when HaikuConfig leaves Timeout zero.
const haikuDefaultTimeout = 60 * time.Second

// haikuResultType is the type of the result line claude -p --output-format json prints.
const haikuResultType = "result"

// haikuMaxTurns is the --max-turns of a call. A --json-schema answer takes two turns, the structured output's tool call
// and the reply after it, and a third lets claude retry an answer the schema refused. With one turn, claude ended some
// calls error_max_turns before the answer.
const haikuMaxTurns = "3"

// haikuKillGrace bounds how long a killed claude may hold its output pipes open before the run returns.
const haikuKillGrace = 2 * time.Second

// haikuBaseURLPrefix names the environment entry haikuEnv replaces: the call drops the inherited ANTHROPIC_BASE_URL
// and sets the caller's base URL in its place when one is given. claude applies the user's settings env over its
// process environment, so where the user's settings name a base URL, as a gateway's, the call goes there either way.
const haikuBaseURLPrefix = "ANTHROPIC_BASE_URL="

// HaikuConfig configures a Haiku caller. Timeout 0 means 60 seconds. Metrics observes the bytes of each call's prompt
// (see telemetry.Daemon.PromptSent), or nil observes none.
type HaikuConfig struct {
	Logger  *slog.Logger
	Usage   *ledger.Ledger
	Claude  string
	Environ []string
	Timeout time.Duration
	Metrics *telemetry.Daemon
}

// Haiku runs short structured Haiku calls through the claude binary.
type Haiku struct {
	logger  *slog.Logger
	usage   *ledger.Ledger
	claude  string
	environ []string
	timeout time.Duration
	metrics *telemetry.Daemon
}

// haikuCaller is the one short structured call the engine makes.
type haikuCaller interface {
	Call(ctx context.Context, schema, input string) (json.RawMessage, error)
}

// NewHaiku returns a Haiku caller for cfg with the defaults applied.
func NewHaiku(cfg HaikuConfig) *Haiku {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = haikuDefaultTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Haiku{logger: cfg.Logger,
		usage:   cfg.Usage,
		claude:  cfg.Claude,
		environ: cfg.Environ,
		timeout: timeout,
		metrics: cfg.Metrics,
	}
}

// Call runs claude once against schema with input on stdin, with the default summary model and no base URL, and
// returns the result's structured_output. The timeout covers the run.
func (h *Haiku) Call(ctx context.Context, schema, input string) (json.RawMessage, error) {
	return h.CallVia(ctx, "", protocol.DefaultSummaryModel, nil, schema, input)
}

// CallVia runs claude once against schema with input on stdin, using model (the default summary model when
// empty). The --settings value of the run is stamp.Settings(true, env, [the user CLAUDE.md]), so env rides in it, and
// when baseURL is non-empty, claude's API base URL in its process env is baseURL. It returns the result's
// structured_output. The timeout covers the run. A run whose user CLAUDE.md path
// cannot be resolved fails before claude starts.
func (h *Haiku) CallVia(
	ctx context.Context, baseURL, model string, env map[string]string, schema, input string,
) (json.RawMessage, error) {
	if model == "" {
		model = protocol.DefaultSummaryModel
	}
	settings, err := h.settings(env)
	if err != nil {
		return nil, err
	}
	return h.call(ctx, settings, baseURL, model, schema, input)
}

// settings returns the --settings value of a run with env: hooks disabled, env, and the user CLAUDE.md excluded, the
// one h's environ names. It fails when that path cannot be resolved.
func (h *Haiku) settings(env map[string]string) (string, error) {
	memory, err := holderhost.UserMemoryOf(h.environ)
	if err != nil {
		return "", fmt.Errorf("haiku: %w", err)
	}
	return stamp.Settings(true, env, []string{memory}), nil
}

// withEnv returns a caller whose calls run as h.Call does, with env in each call's --settings value so the claude
// it starts runs with env. A nil or empty env leaves the argv as h.Call's.
func (h *Haiku) withEnv(env map[string]string) haikuBound {
	return haikuBound{h: h, env: env}
}

// haikuBound is a Haiku caller whose calls carry one fixed env in their --settings value.
type haikuBound struct {
	h   *Haiku
	env map[string]string
}

// Call runs claude once as h.Call does, with the bound env in its --settings value, the default summary model
// and no base URL in its process env.
func (b haikuBound) Call(ctx context.Context, schema, input string) (json.RawMessage, error) {
	settings, err := b.h.settings(b.env)
	if err != nil {
		return nil, err
	}
	return b.h.call(ctx, settings, "", protocol.DefaultSummaryModel, schema, input)
}

// call runs claude once on model with settings as its --settings value and, when baseURL is non-empty, claude's API
// base URL set to baseURL in its process env, and returns the result's structured_output. The timeout covers the run.
func (h *Haiku) call(ctx context.Context, settings, baseURL, model, schema, input string) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	start := time.Now()
	var stdout bytes.Buffer
	output, err := h.run(ctx, settings, baseURL, model, schema, input, &stdout)
	if h.usage != nil {
		e := ledger.Execution{
			Action:  "interval",
			Role:    "helper",
			Model:   model,
			Harness: "claude",
			From:    start.UnixMilli(),
			At:      time.Now().UnixMilli(),
			Outcome: observedSuccess,
		}
		if err != nil {
			e.Outcome, e.Failure = stateFailed, "helper"
		}
		if ctx.Err() != nil {
			e.Outcome, e.Failure = store.PromptCancelled, observedCancel
		}
		h.observeHelper(context.WithoutCancel(ctx), e, session.ClaudeReport(stdout.Bytes()))
	}
	return output, err
}

// run executes claude once on model with settings as its --settings value and parses its result line.
func (h *Haiku) run(
	ctx context.Context,
	settings, baseURL, model, schema, input string,
	stdout *bytes.Buffer,
) (json.RawMessage, error) {
	path, err := exec.LookPath(h.claude)
	if err != nil {
		return nil, fmt.Errorf("haiku: find claude: %w", err)
	}
	var stderr bytes.Buffer
	cmd := &exec.Cmd{
		Path:        path,
		Args:        append([]string{path}, haikuArgv(model, schema, settings)...),
		Dir:         "/",
		Env:         haikuEnv(h.environ, baseURL),
		Stdin:       strings.NewReader(input),
		Stdout:      stdout,
		Stderr:      &stderr,
		WaitDelay:   haikuKillGrace,
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
	}
	// The run dies with orreryd however orreryd dies, so a killed orreryd leaves no Haiku run behind.
	h.metrics.PromptSent(ctx, promptRoleOneshot, "", int64(len(input)))
	waited, err := childproc.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("haiku: start claude: %w", err)
	}
	pid := cmd.Process.Pid
	var waitErr error

	select {
	case waitErr = <-waited:
	case <-ctx.Done():
		killErr := haikuKillGroup(pid)
		waitErr = <-waited
		return nil, errors.Join(fmt.Errorf("haiku: claude run: %w", ctx.Err()), killErr, waitErr)
	}
	if waitErr != nil {
		return nil, fmt.Errorf("haiku: claude run: %w: %s", waitErr, haikuFailure(stdout.Bytes(), stderr.String()))
	}

	output, err := haikuResultOutput(stdout.Bytes())
	if err != nil {
		return nil, err
	}
	// One-shot schemas have no step status. Check their declared shape
	// before any consumer can mistake a missing field for its zero value.
	root, err := schemaRoot(schema)
	if err != nil {
		return nil, fmt.Errorf("haiku: decode output schema: %w", err)
	}
	if err = validateOutput(root, output); err != nil {
		return nil, fmt.Errorf("haiku: structured_output: %w", err)
	}
	return output, nil
}

// haikuKillGroup kills every process in the group pgid of a claude run that its context ended. A group that already exited
// is not an error.
func haikuKillGroup(pgid int) error {
	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("enginehost: kill haiku group %d: %w", pgid, err)
	}
	return nil
}

// haikuFailure returns what a claude run that exited non-zero said of its failure: the subtype and errors of the result
// it wrote to stdout, when stdout holds one, since claude -p --output-format json reports there and leaves stderr empty;
// otherwise stderr, trimmed.
func haikuFailure(stdout []byte, stderr string) string {
	var result struct {
		Type    string   `json:"type"`
		Subtype string   `json:"subtype"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(stdout, &result) != nil || result.Type != haikuResultType {
		return strings.TrimSpace(stderr)
	}
	detail := "result " + result.Subtype
	if len(result.Errors) > 0 {
		detail += ": " + strings.Join(result.Errors, "; ")
	}
	if trimmed := strings.TrimSpace(stderr); trimmed != "" {
		detail += "; stderr: " + trimmed
	}
	return detail
}

// haikuResultOutput returns the structured_output of the one JSON result line claude -p --output-format json
// prints in stdout, or an error when that line is not a successful result carrying structured output.
func haikuResultOutput(stdout []byte) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(stdout, &fields); err != nil {
		return nil, fmt.Errorf("haiku: stdout is not a JSON result: %w", err)
	}
	var typ, subtype string
	var isError bool
	for _, field := range []struct {
		key string
		dst any
	}{{"type", &typ}, {"subtype", &subtype}, {"is_error", &isError}} {
		if err := haikuDecodeField(fields, field.key, field.dst); err != nil {
			return nil, err
		}
	}
	if typ != haikuResultType {
		return nil, fmt.Errorf("haiku: stdout is a %q message, not a result", typ)
	}
	if isError {
		return nil, errors.New("haiku: result reported is_error")
	}
	if subtype != observedSuccess {
		return nil, fmt.Errorf("haiku: result subtype is %q, not success", subtype)
	}
	output := fields["structured_output"]
	if len(output) == 0 || string(output) == "null" {
		return nil, errors.New("haiku: result has no structured_output")
	}
	return output, nil
}

// haikuDecodeField decodes the field key of fields into dst. A missing field leaves dst at its zero value.
func haikuDecodeField(fields map[string]json.RawMessage, key string, dst any) error {
	raw, ok := fields[key]
	if !ok {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("haiku: result field %s: %w", key, err)
	}
	return nil
}

// haikuSystemPrompt replaces Claude Code's system prompt in a Haiku call. The default one sets up an agent that codes and
// acts, which a call that only judges or names the material it is given has no use for.
const haikuSystemPrompt = "You read the material you are given and answer one question about it, only through the " +
	"StructuredOutput tool."

// haikuArgv is the argv after the claude binary: one structured answer on model, in at most haikuMaxTurns turns, with
// settings as its --settings value, haikuSystemPrompt as its system prompt, no tools, no MCP servers, no skills or
// slash commands, and no saved session. --tools "" leaves the MCP servers' tools in, about two hundred of them on a host
// with servers configured, so --strict-mcp-config with no --mcp-config drops them: with them, Haiku could spend its
// turns calling a tool its material talks about instead of answering.
func haikuArgv(model, schema, settings string) []string {
	return []string{
		"-p", "--model", model,
		"--settings", settings,
		"--system-prompt", haikuSystemPrompt,
		"--no-session-persistence",
		"--tools", "",
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--max-turns", haikuMaxTurns,
		"--output-format", "json",
		"--json-schema", schema,
	}
}

// haikuEnv returns environ without ANTHROPIC_BASE_URL and ORRERY_SUMMARIZER, plus baseURL as ANTHROPIC_BASE_URL
// when it is set and the summarizer sentinel.
func haikuEnv(environ []string, baseURL string) []string {
	env := make([]string, 0, len(environ)+2)
	for _, entry := range environ {
		if strings.HasPrefix(entry, haikuBaseURLPrefix) || strings.HasPrefix(entry, protocol.EnvSummarizer+"=") {
			continue
		}
		env = append(env, entry)
	}
	if baseURL != "" {
		env = append(env, haikuBaseURLPrefix+baseURL)
	}
	return append(env, protocol.EnvSummarizer+"="+protocol.SummarizerValue)
}

type helperParent struct{}

func (h *Haiku) observeHelper(ctx context.Context, e ledger.Execution, r *session.Report) {
	id, err := newSessionID()
	if err != nil {
		h.logger.WarnContext(ctx, "allocate helper observation", "error", err)
		return
	}
	parent, ok := ctx.Value(helperParent{}).(string)
	if !ok {
		parent = ""
	}
	link := ledger.Execution{Action: "restore", Session: id, Harness: e.Harness, Model: e.Model, Parent: parent}
	e.Session = id
	if r != nil {
		link.Thread = r.Thread
	}
	if err = h.usage.Observe(ctx, []ledger.Execution{link, e}); err != nil {
		h.logger.WarnContext(ctx, "record helper interval", "error", err)
	}
	if r != nil {
		r.WriteID = id
		if err = h.usage.RecordClaude(ctx, id, e.At, r); err != nil {
			h.logger.WarnContext(ctx, "record helper report", "error", err)
		}
	}
}

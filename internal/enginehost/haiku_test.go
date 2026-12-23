package enginehost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// haikuSchema is the JSON schema every test passes; it holds no newline so the argv file records it on one line.
const haikuSchema = `{"type":"object","properties":{"verdict":{"type":"string"}},"required":["verdict"]}`

// haikuSuccessLine is a success result line as claude -p --output-format json prints it.
const haikuSuccessLine = `{"type":"result","subtype":"success","is_error":false,"structured_output":{"verdict":"ok"}}`

// haikuFake is a fake claude script. It counts its runs in dir/runs, records its argv, cwd, env and stdin in dir,
// runs extra, then prints dir/stdout to stdout, dir/stderr to stderr and exits with status.
type haikuFake struct {
	stdout string
	stderr string
	status int
	extra  string
}

// haikuWriteFake writes the fake claude script for f into dir and returns its path.
func haikuWriteFake(t *testing.T, dir string, f haikuFake) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "stdout"), []byte(f.stdout), 0o600); err != nil {
		t.Fatalf("write fake stdout: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stderr"), []byte(f.stderr), 0o600); err != nil {
		t.Fatalf("write fake stderr: %v", err)
	}
	script := fmt.Sprintf(`#!/bin/sh
dir='%s'
echo run >> "$dir/runs"
for a in "$@"; do printf '%%s\n' "$a"; done > "$dir/argv"
pwd > "$dir/cwd"
env > "$dir/env"
cat > "$dir/stdin"
%s
cat "$dir/stdout"
cat "$dir/stderr" >&2
exit %d
`, dir, f.extra, f.status)
	path := filepath.Join(dir, "claude")
	exectest.WriteFile(t, path, []byte(script), 0o700)
	return path
}

// haikuEnviron is the environment a test passes in: PATH for the script's tools, a HOME whose user CLAUDE.md the call
// excludes, a base URL and a summarizer flag that the call must drop, and a marker variable that must survive.
func haikuEnviron() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + haikuHome,
		"ANTHROPIC_BASE_URL=http://proxy.invalid/ctx/work",
		"ORRERY_SUMMARIZER=0",
		"HAIKU_TEST_MARK=kept",
	}
}

// haikuHome is the HOME haikuEnviron passes, and haikuMemory the user CLAUDE.md path a call from it excludes.
const (
	haikuHome   = "/home/example"
	haikuMemory = haikuHome + "/.claude/CLAUDE.md"
)

// haikuPlainSettings is the --settings value of a call with no env: hooks disabled, the user CLAUDE.md excluded.
const haikuPlainSettings = `{"disableAllHooks":true,"claudeMdExcludes":["` + haikuMemory + `"]}`

// haikuReadFile returns the contents of name in dir, or fails the test.
func haikuReadFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

// haikuRuns counts how many times the fake claude in dir ran.
func haikuRuns(t *testing.T, dir string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "runs"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatalf("read runs: %v", err)
	}
	return strings.Count(string(data), "run\n")
}

// haikuBaseURLEntries returns the ANTHROPIC_BASE_URL entries of the env the fake claude recorded in dir.
func haikuBaseURLEntries(t *testing.T, dir string) []string {
	t.Helper()
	var entries []string
	for line := range strings.SplitSeq(haikuReadFile(t, dir, "env"), "\n") {
		if strings.HasPrefix(line, "ANTHROPIC_BASE_URL=") {
			entries = append(entries, line)
		}
	}
	return entries
}

// haikuDir returns a fresh directory for one fake's files.
func haikuDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// haikuWantArgv is the argv text the fake records for a call whose --settings value is settings.
func haikuWantArgv(settings string) string {
	argv := []string{
		"-p",
		"--model", protocol.DefaultSummaryModel,
		"--settings", settings,
		"--system-prompt", haikuSystemPrompt,
		"--no-session-persistence",
		"--tools", "",
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--max-turns", "3",
		"--output-format", "json",
		"--json-schema", haikuSchema,
	}
	return strings.Join(argv, "\n") + "\n"
}

// haikuAwaitFile waits until path exists, the mark the fake claude of a call leaves once it runs. It has no deadline
// of its own, but it fails the test with failMsg at once when ended closes first: the call that would have run the
// fake has returned, so the mark can no longer appear.
func haikuAwaitFile(t *testing.T, path, failMsg string, ended <-chan struct{}) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ended:
			if _, err := os.Stat(path); err == nil {
				return
			}
			t.Fatalf("%s: the call returned before %s appeared", failMsg, path)
		case <-ticker.C:
		}
	}
}

// haikuHoldTimeout is the Timeout of a Haiku whose test holds a call open with a hung claude. It is far longer than
// the test binary's timeout, so the hung call ends only when the test cancels it, however slowly the machine starts
// the fake claude.
const haikuHoldTimeout = 24 * time.Hour

// haikuHold starts a call on h under a context that only release ends, and waits until its fake claude has left
// $dir/started. It returns the channel the call's error arrives on, closed once the call has returned, and release.
func haikuHold(t *testing.T, h *Haiku, dir string) (<-chan error, context.CancelFunc) {
	t.Helper()
	holdCtx, release := context.WithCancel(context.Background())
	t.Cleanup(release)
	held := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		_, err := h.Call(holdCtx, haikuSchema, "hold")
		held <- err
		close(ended)
	}()
	haikuAwaitFile(t, filepath.Join(dir, "started"), "holding call never started claude", ended)
	return held, release
}

func TestHaikuCallRunsClaudeWithArgvEnvCwdAndStdin(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

	out, err := h.Call(context.Background(), haikuSchema, "first line\nsecond line")
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got, want := string(out), `{"verdict":"ok"}`; got != want {
		t.Fatalf("structured_output = %s, want %s", got, want)
	}

	wantArgvText := haikuWantArgv(haikuPlainSettings)
	if got := haikuReadFile(t, dir, "argv"); got != wantArgvText {
		t.Fatalf("argv:\n%s\nwant:\n%s", got, wantArgvText)
	}
	if got := strings.TrimSpace(haikuReadFile(t, dir, "cwd")); got != "/" {
		t.Fatalf("cwd = %q, want /", got)
	}
	if got := haikuReadFile(t, dir, "stdin"); got != "first line\nsecond line" {
		t.Fatalf("stdin = %q", got)
	}

	env := strings.Split(haikuReadFile(t, dir, "env"), "\n")
	var summarizer, base int
	marked := false
	for _, line := range env {
		switch {
		case line == "ORRERY_SUMMARIZER=1":
			summarizer++
		case strings.HasPrefix(line, "ORRERY_SUMMARIZER="):
			t.Fatalf("env kept %q, want only ORRERY_SUMMARIZER=1", line)
		case strings.HasPrefix(line, "ANTHROPIC_BASE_URL="):
			base++
		case line == "HAIKU_TEST_MARK=kept":
			marked = true
		}
	}
	if summarizer != 1 {
		t.Fatalf("ORRERY_SUMMARIZER=1 count = %d, want 1", summarizer)
	}
	if base != 0 {
		t.Fatalf("env kept ANTHROPIC_BASE_URL")
	}
	if !marked {
		t.Fatalf("env dropped the caller's HAIKU_TEST_MARK")
	}
}

func TestHaikuCallErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		fake   haikuFake
		errHas string
	}{
		{
			name:   "nonzero exit carries stderr",
			fake:   haikuFake{stdout: "", stderr: "boom from claude", status: 3},
			errHas: "boom from claude",
		},
		{
			name: "nonzero exit carries the result's subtype and errors from stdout",
			fake: haikuFake{
				stdout: `{"type":"result","subtype":"error_max_turns","is_error":true,` +
					`"errors":["Reached maximum number of turns (3)"]}`,
				status: 1,
			},
			errHas: "exit status 1: result error_max_turns: Reached maximum number of turns (3)",
		},
		{
			name:   "stdout is not JSON",
			fake:   haikuFake{stdout: "not json at all", status: 0},
			errHas: "haiku",
		},
		{
			name:   "stdout is JSON but not a result",
			fake:   haikuFake{stdout: `{"type":"assistant","structured_output":{"verdict":"ok"}}`, status: 0},
			errHas: "result",
		},
		{
			name: "is_error true",
			fake: haikuFake{
				stdout: `{"type":"result","subtype":"success","is_error":true,` +
					`"structured_output":{"verdict":"ok"}}`,
			},
			errHas: "is_error",
		},
		{
			name: "subtype other than success",
			fake: haikuFake{
				stdout: `{"type":"result","subtype":"error_max_turns","is_error":false,` +
					`"structured_output":{"verdict":"ok"}}`,
			},
			errHas: "error_max_turns",
		},
		{
			name:   "structured_output missing",
			fake:   haikuFake{stdout: `{"type":"result","subtype":"success","is_error":false}`, status: 0},
			errHas: "structured_output",
		},
		{
			name: "structured_output null",
			fake: haikuFake{
				stdout: `{"type":"result","subtype":"success","is_error":false,` +
					`"structured_output":null}`,
			},
			errHas: "structured_output",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := haikuDir(t)
			claude := haikuWriteFake(t, dir, tc.fake)
			h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

			out, err := h.Call(context.Background(), haikuSchema, "input")
			if err == nil {
				t.Fatalf("Call returned %s and no error", out)
			}
			if !strings.Contains(err.Error(), tc.errHas) {
				t.Fatalf("error %q does not contain %q", err, tc.errHas)
			}
			if out != nil {
				t.Fatalf("Call returned output %s with an error", out)
			}
		})
	}
}

func TestHaikuCallKillsHungClaudeAtTimeout(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{extra: "sleep 30", status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron(), Timeout: 300 * time.Millisecond})

	_, err := h.Call(context.Background(), haikuSchema, "input")
	if err == nil {
		t.Fatalf("Call on a hung claude returned no error")
	}
}

func TestHaikuCallEndsWhenContextEnds(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{extra: "sleep 30", status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron(), Timeout: 10 * time.Second})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := h.Call(ctx, haikuSchema, "input"); err == nil {
		t.Fatalf("Call under an ended context returned no error")
	}
}

// TestHaikuCallRunsBesideAHungCall holds one call open with a hung claude and checks that a second call on the same
// caller starts its own claude and returns its result while the first is still running: calls do not wait on each other.
func TestHaikuCallRunsBesideAHungCall(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	// The first run marks started and hangs; any later run finds the mark and prints its result at once.
	hangFirst := `if [ ! -e "$dir/started" ]; then
	: > "$dir/started"
	sleep 30
fi`
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0, extra: hangFirst})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron(), Timeout: haikuHoldTimeout})
	held, releaseHold := haikuHold(t, h, dir)

	out, err := h.Call(context.Background(), haikuSchema, "beside")
	if err != nil {
		t.Fatalf("call beside the hung call: %v", err)
	}
	if got, want := string(out), `{"verdict":"ok"}`; got != want {
		t.Fatalf("structured_output = %s, want %s", got, want)
	}
	if runs := haikuRuns(t, dir); runs != 2 {
		t.Fatalf("claude ran %d times, want 2: the hung call and the one beside it", runs)
	}

	releaseHold()
	<-held
}

// TestHaikuCallMissingClaude points the call at a claude that is not on PATH and checks that the call fails with
// exec.ErrNotFound and returns no output.
func TestHaikuCallMissingClaude(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	h := NewHaiku(HaikuConfig{Claude: "orrery-haiku-no-such-claude", Environ: haikuEnviron()})

	out, err := h.Call(context.Background(), haikuSchema, "input")
	if err == nil {
		t.Fatalf("Call with a missing claude returned %s and no error", out)
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("error %q does not wrap exec.ErrNotFound", err)
	}
	if out != nil {
		t.Fatalf("Call returned output %s with an error", out)
	}
}

func TestNewHaikuDefaults(t *testing.T) {
	t.Parallel()
	h := NewHaiku(HaikuConfig{Claude: "/bin/true"})
	if h.timeout != 60*time.Second {
		t.Fatalf("default timeout = %v, want 60s", h.timeout)
	}
}

// haikuBoundEnv returns the env a bound caller carries in tests: a synthetic loopback base URL and one more key.
func haikuBoundEnv() map[string]string {
	return map[string]string{
		"ANTHROPIC_BASE_URL": "http://127.0.0.1:9/ctx/example",
		"CTX_EXAMPLE":        "example",
	}
}

// TestHaikuWithEnvPutsEnvInSettings checks that a bound caller runs claude as h.Call does, except that the env
// rides in the --settings value: the process env keeps no ANTHROPIC_BASE_URL and no bound key.
func TestHaikuWithEnvPutsEnvInSettings(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

	out, err := h.withEnv(haikuBoundEnv()).Call(context.Background(), haikuSchema, "input")
	if err != nil {
		t.Fatalf("bound Call: %v", err)
	}
	if got, want := string(out), `{"verdict":"ok"}`; got != want {
		t.Fatalf("structured_output = %s, want %s", got, want)
	}

	wantSettings := `{"disableAllHooks":true,"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:9/ctx/example",` +
		`"CTX_EXAMPLE":"example"},"claudeMdExcludes":["` + haikuMemory + `"]}`
	if got, want := haikuReadFile(t, dir, "argv"), haikuWantArgv(wantSettings); got != want {
		t.Fatalf("argv:\n%s\nwant:\n%s", got, want)
	}
	if got := strings.TrimSpace(haikuReadFile(t, dir, "cwd")); got != "/" {
		t.Fatalf("cwd = %q, want /", got)
	}

	env := strings.Split(haikuReadFile(t, dir, "env"), "\n")
	var summarizer int
	marked := false
	for _, line := range env {
		switch {
		case strings.HasPrefix(line, "ANTHROPIC_BASE_URL="):
			t.Fatalf("process env kept %q; the bound base URL must reach claude only through --settings", line)
		case strings.HasPrefix(line, "CTX_EXAMPLE="):
			t.Fatalf("process env kept %q; the bound env must reach claude only through --settings", line)
		case line == "ORRERY_SUMMARIZER=1":
			summarizer++
		case line == "HAIKU_TEST_MARK=kept":
			marked = true
		}
	}
	if summarizer != 1 {
		t.Fatalf("ORRERY_SUMMARIZER=1 count = %d, want 1", summarizer)
	}
	if !marked {
		t.Fatalf("env dropped the caller's HAIKU_TEST_MARK")
	}
}

// TestHaikuWithEnvWithoutEnvKeepsTodaysArgv checks that a nil or empty env leaves the --settings value as h.Call's.
func TestHaikuWithEnvWithoutEnvKeepsTodaysArgv(t *testing.T) {
	t.Parallel()
	for _, env := range []map[string]string{nil, {}} {
		dir := haikuDir(t)
		claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
		h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

		if _, err := h.withEnv(env).Call(context.Background(), haikuSchema, "input"); err != nil {
			t.Fatalf("bound Call with env %v: %v", env, err)
		}
		if got, want := haikuReadFile(t, dir, "argv"), haikuWantArgv(haikuPlainSettings); got != want {
			t.Fatalf("env %v: argv:\n%s\nwant:\n%s", env, got, want)
		}
	}
}

// haikuCallViaBaseURL and haikuCallViaModel are the base URL and model the CallVia tests pass.
const (
	haikuCallViaBaseURL = "http://proxy.invalid/ctx/example"
	haikuCallViaModel   = "example-model"
)

// haikuCallViaEnv returns the --settings env the CallVia tests pass: the base URL they run against and one more key.
func haikuCallViaEnv() map[string]string {
	return map[string]string{
		"ANTHROPIC_BASE_URL": haikuCallViaBaseURL,
		"CTX_EXAMPLE":        "example",
	}
}

// TestHaikuCallViaRunsClaudeWithEnvBaseURLAndModel checks that CallVia runs claude with the given model, with the env
// in its --settings value, and with exactly one ANTHROPIC_BASE_URL, the given one, although the caller's environ holds
// a different base URL. The env key is not in the process env.
func TestHaikuCallViaRunsClaudeWithEnvBaseURLAndModel(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

	out, err := h.CallVia(context.Background(), haikuCallViaBaseURL, haikuCallViaModel, haikuCallViaEnv(), haikuSchema,
		"input")
	if err != nil {
		t.Fatalf("CallVia: %v", err)
	}
	if got, want := string(out), `{"verdict":"ok"}`; got != want {
		t.Fatalf("structured_output = %s, want %s", got, want)
	}

	wantArgv := []string{
		"-p",
		"--model", haikuCallViaModel,
		"--settings", `{"disableAllHooks":true,"env":{"ANTHROPIC_BASE_URL":"http://proxy.invalid/ctx/example",` +
			`"CTX_EXAMPLE":"example"},"claudeMdExcludes":["` + haikuMemory + `"]}`,
		"--system-prompt", haikuSystemPrompt,
		"--no-session-persistence",
		"--tools", "",
		"--strict-mcp-config",
		"--disable-slash-commands",
		"--max-turns", "3",
		"--output-format", "json",
		"--json-schema", haikuSchema,
	}
	wantArgvText := strings.Join(wantArgv, "\n") + "\n"
	if got := haikuReadFile(t, dir, "argv"); got != wantArgvText {
		t.Fatalf("argv:\n%s\nwant:\n%s", got, wantArgvText)
	}

	wantBase := []string{"ANTHROPIC_BASE_URL=" + haikuCallViaBaseURL}
	if got := haikuBaseURLEntries(t, dir); !slices.Equal(got, wantBase) {
		t.Fatalf("ANTHROPIC_BASE_URL entries = %q, want %q", got, wantBase)
	}
	if strings.Contains(haikuReadFile(t, dir, "env"), "CTX_EXAMPLE=") {
		t.Fatalf("process env kept CTX_EXAMPLE; the env must reach claude only through --settings")
	}
}

// TestHaikuCallViaEmptyBaseURLLeavesNoBaseURL checks that CallVia with no base URL drops the caller's
// ANTHROPIC_BASE_URL and sets none.
func TestHaikuCallViaEmptyBaseURLLeavesNoBaseURL(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

	if _, err := h.CallVia(context.Background(), "", haikuCallViaModel, nil, haikuSchema, "input"); err != nil {
		t.Fatalf("CallVia: %v", err)
	}
	if got := haikuBaseURLEntries(t, dir); len(got) != 0 {
		t.Fatalf("ANTHROPIC_BASE_URL entries = %q, want none", got)
	}
}

// TestHaikuCallViaEmptyModelRunsDefaultModel checks that CallVia with no model runs the default summary model.
func TestHaikuCallViaEmptyModelRunsDefaultModel(t *testing.T) {
	t.Parallel()
	dir := haikuDir(t)
	claude := haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine, status: 0})
	h := NewHaiku(HaikuConfig{Claude: claude, Environ: haikuEnviron()})

	if _, err := h.CallVia(context.Background(), haikuCallViaBaseURL, "", nil, haikuSchema, "input"); err != nil {
		t.Fatalf("CallVia: %v", err)
	}
	argv := haikuReadFile(t, dir, "argv")
	if want := "--model\n" + protocol.DefaultSummaryModel + "\n"; !strings.Contains(argv, want) {
		t.Fatalf("argv does not carry %q:\n%s", want, argv)
	}
}

var _ haikuCaller = (*Haiku)(nil)

// TestHaikuValidatesStructuredOutput checks that a call refuses structured output its schema does not allow, naming the
// field: a missing or null required field, a value outside an enum, a repeated key and a number given as a string.
func TestHaikuValidatesStructuredOutput(t *testing.T) {
	t.Parallel()
	const reasoned = `{"type":"object","additionalProperties":false,"required":["verdict","reason"],"properties":{` +
		`"verdict":{"type":"string","enum":["met","unmet"]},"reason":{"type":"string"}}}`
	for _, tc := range []struct{ schema, output, field string }{
		{reasoned, `{"verdict":"met"}`, "$.reason"},
		{reasoned, `{"verdict":"met","reason":null}`, "$.reason"},
		{reasoned, `{"verdict":"escalate","reason":"checked"}`, "$.verdict"},
		{reasoned, `{"verdict":"unmet","verdict":"met","reason":"checked"}`, "verdict"},
		{lossSchema, `{"choice":"resume_now","reason":"ready","maxLoadPercent":"5"}`, "$.maxLoadPercent"},
	} {
		fake := haikuFake{stdout: `{"type":"result","subtype":"success","structured_output":` + tc.output + "}"}
		h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, haikuDir(t), fake), Environ: haikuEnviron()})
		out, err := h.Call(t.Context(), tc.schema, "input")
		if out != nil || err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("expected refusal naming %s, got %s, %v", tc.field, out, err)
		}
	}
}

func TestHaikuKeepsNumericChoices(t *testing.T) {
	t.Parallel()
	const schema = `{"type":"object","properties":{"id":{"type":"integer","enum":[9007199254740993]}}}`
	fake := haikuFake{stdout: `{"type":"result","subtype":"success","structured_output":{"id":9007199254740993}}`}
	h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, haikuDir(t), fake), Environ: haikuEnviron()})
	if _, err := h.Call(t.Context(), schema, "input"); err != nil {
		t.Fatal(err)
	}
}

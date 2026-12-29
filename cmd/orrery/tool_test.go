package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// cronCallPath is the RPC of cron_list and cron_delete, which the tests make fail.
const cronCallPath = enginev1connect.CronsCronCallProcedure

// inventedInteger is the integer an invented argument of the tests holds.
const inventedInteger = 7

// firstToolCallID is the request id of the first tools/call over orrery mcp: id 1 is initialize.
const firstToolCallID = 2

// toolRPC is one RPC the fake session socket received: its path, its request body and its request headers.
type toolRPC struct {
	path   string
	body   []byte
	header http.Header
}

// toolFake serves a session socket for the tool tests. It records each RPC it receives and answers it with an empty
// response, except that the RPC at failPath answers failed_precondition with failMsg.
type toolFake struct {
	mu       sync.Mutex
	rpcs     []toolRPC
	failPath string
	failMsg  string
}

// ServeHTTP records the RPC and answers it.
func (f *toolFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.rpcs = append(f.rpcs, toolRPC{path: r.URL.Path, body: body, header: r.Header.Clone()})
	f.mu.Unlock()
	if r.URL.Path == f.failPath {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"code":"failed_precondition","message":%q}`, f.failMsg)
		return
	}
	w.Header().Set("Content-Type", "application/proto")
}

// take returns the RPCs received since the last take, in arrival order, and forgets them.
func (f *toolFake) take() []toolRPC {
	f.mu.Lock()
	defer f.mu.Unlock()
	rpcs := f.rpcs
	f.rpcs = nil
	return rpcs
}

// startToolDaemon serves fake on sessions.sock in a temporary directory, the session socket that `orrery tool` and
// `orrery mcp` dial beside the daemon socket. It returns the daemon socket path that `--socket` names.
func startToolDaemon(t *testing.T, fake http.Handler) string {
	t.Helper()
	dir := t.TempDir()
	ln, err := enginehost.Listen(filepath.Join(dir, "sessions.sock"))
	if err != nil {
		t.Fatalf("enginehost.Listen: %v", err)
	}
	srv := &http.Server{Handler: fake}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close session server: %v", err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve session socket: %v", err)
		}
	})
	return filepath.Join(dir, "orreryd.sock")
}

// toolStdin returns a file holding text, rewound, for a command's stdin.
func toolStdin(t *testing.T, text string) *os.File {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatalf("create stdin: %v", err)
	}
	t.Cleanup(func() { closeFile(t, f) })
	if _, err := f.WriteString(text); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("rewind stdin: %v", err)
	}
	return f
}

// toolRun is what `orrery tool` returned: its exit code and what it printed on each stream.
type toolRun struct {
	code   int
	stdout string
	stderr string
}

// runToolCommand runs `orrery --socket DAEMON tool ARGS...` with stdin as its stdin and getenv as its environment.
func runToolCommand(t *testing.T, getenv func(string) string, daemon, stdin string, args ...string) toolRun {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(append([]string{"--socket", daemon, "tool"}, args...), toolStdin(t, stdin), &stdout, &stderr, getenv)
	return toolRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// mcpOutcome is the text of a tools/call reply and whether the reply is a tool error.
type mcpOutcome struct {
	text    string
	isError bool
}

// callMCPTool calls tool name with args as request id over the orrery mcp run cmd, waits for its reply, and returns the
// text of the reply's one content block and whether the reply is a tool error.
func callMCPTool(t *testing.T, cmd *mcpRun, id int, name string, args json.RawMessage) mcpOutcome {
	t.Helper()
	cmd.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`,
		id, name, args))
	var called struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(requireResult(t, cmd.receive(), id), &called); err != nil {
		t.Fatalf("decode tools/call %s result: %v", name, err)
	}
	if len(called.Content) != 1 {
		t.Fatalf("tools/call %s result has %d content blocks, want 1", name, len(called.Content))
	}
	return mcpOutcome{text: called.Content[0].Text, isError: called.IsError}
}

// inventedArguments returns a JSON object with a value for each property of the input schema, invented from the
// property's type: a string holds the property's name, an integer 7, a boolean true, an object is empty, and an array
// holds one value of its items' type.
func inventedArguments(t *testing.T, schema json.RawMessage) json.RawMessage {
	t.Helper()
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &doc); err != nil {
		t.Fatalf("decode input schema %s: %v", schema, err)
	}
	args := make(map[string]any, len(doc.Properties))
	for name, raw := range doc.Properties {
		args[name] = inventedValue(t, name, raw)
	}
	out, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("encode invented arguments: %v", err)
	}
	return out
}

// inventedValue returns the invented value of the property named name, whose schema is raw.
func inventedValue(t *testing.T, name string, raw json.RawMessage) any {
	t.Helper()
	var prop struct {
		Type  string          `json:"type"`
		Items json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &prop); err != nil {
		t.Fatalf("decode property %s: %v", name, err)
	}
	switch prop.Type {
	case "integer":
		return inventedInteger
	case "boolean":
		return true
	case "object":
		return map[string]any{}
	case "array":
		return []any{inventedValue(t, name, prop.Items)}
	default:
		return "invented-" + name
	}
}

// rpcKeys returns each RPC as its path and its request body, so that RPCs compare in order. An id that a tool mints for
// each call, which is 32 hex digits, compares as any other.
func rpcKeys(rpcs []toolRPC) []string {
	minted := regexp.MustCompile("[0-9a-f]{32}")
	keys := make([]string, 0, len(rpcs))
	for _, rpc := range rpcs {
		keys = append(keys, rpc.path+" "+minted.ReplaceAllString(string(rpc.body), "MINTED"))
	}
	return keys
}

// toolCall is one tool of the table called with invented arguments, over orrery mcp and as orrery tool NAME, with the
// RPCs each of the two calls made.
type toolCall struct {
	name    string
	mcp     mcpOutcome
	mcpRPCs []toolRPC
	cli     toolRun
	cliRPCs []toolRPC
}

// callEveryTool calls each tool of the table in table order with invented arguments: first as tools/call of one orrery
// mcp run, then as `orrery tool NAME` with the same arguments on stdin. Both run with getenv as their environment
// against one fake session socket, and each call's RPCs are the ones that call made.
func callEveryTool(t *testing.T, getenv func(string) string) []toolCall {
	t.Helper()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)
	table, err := newToolTable(globals{daemonSocket: daemon}, getenv)
	if err != nil {
		t.Fatalf("newToolTable: %v", err)
	}
	cmd := startCallerRun(t, getenv, "--socket", daemon, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	calls := make([]toolCall, 0, len(table.Tools()))
	for i, tool := range table.Tools() {
		args := inventedArguments(t, tool.InputSchema)
		call := toolCall{name: tool.Name}
		call.mcp = callMCPTool(t, cmd, i+firstToolCallID, tool.Name, args)
		call.mcpRPCs = fake.take()
		call.cli = runToolCommand(t, getenv, daemon, string(args), tool.Name)
		call.cliRPCs = fake.take()
		calls = append(calls, call)
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("orrery mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
	return calls
}

// TestToolEntryRunsEveryToolLikeToolsCall calls each tool of the table with invented arguments, over orrery mcp as
// tools/call and as `orrery tool NAME` with the same arguments on stdin. Each makes the same RPCs with the same request
// bodies, and prints the same text: on stdout with exit 0, or, for a tool error, on stderr with exit 1.
func TestToolEntryRunsEveryToolLikeToolsCall(t *testing.T) {
	// Both entry points run model_list in this process. Keep it independent of installed provider CLIs.
	t.Setenv("ORRERY_MODEL_CATALOG", `{"antigravity":[{"id":"example-a"}],"muse":[{"id":"example-b"}]}`)
	calls := callEveryTool(t, envFrom(nil))
	made := 0
	for _, call := range calls {
		made += len(call.mcpRPCs)
		t.Run(call.name, func(t *testing.T) {
			if got, want := rpcKeys(call.cliRPCs), rpcKeys(call.mcpRPCs); !slices.Equal(got, want) {
				t.Fatalf("orrery tool made RPCs %q, tools/call made %q", got, want)
			}
			if call.mcp.isError {
				want := call.mcp.text + "\n"
				if call.cli.code != exitFailure || call.cli.stdout != "" || call.cli.stderr != want {
					t.Fatalf("orrery tool exit %d stdout %q stderr %q, want exit %d and stderr %q",
						call.cli.code, call.cli.stdout, call.cli.stderr, exitFailure, want)
				}
				return
			}
			want := call.mcp.text + "\n"
			if call.cli.code != exitOK || call.cli.stdout != want || call.cli.stderr != "" {
				t.Fatalf("orrery tool exit %d stdout %q stderr %q, want exit %d and stdout %q",
					call.cli.code, call.cli.stdout, call.cli.stderr, exitOK, want)
			}
		})
	}
	if made == 0 {
		t.Fatal("no tool made an RPC with its invented arguments, so the comparison checked nothing")
	}
}

// TestToolEntryToolErrorExitsOneOnStderr makes cron_delete fail at the daemon. Over orrery mcp the call is a tool error
// with the failure's text, and orrery tool prints that text on stderr with exit 1, and nothing on stdout.
func TestToolEntryToolErrorExitsOneOnStderr(t *testing.T) {
	t.Parallel()
	fake := &toolFake{failPath: cronCallPath, failMsg: "refused by the fake session socket"}
	daemon := startToolDaemon(t, fake)
	const args = `{"id":"cron-1"}`

	cmd := startCallerRun(t, envFrom(nil), "--socket", daemon, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	over := callMCPTool(t, cmd, 2, "cron_delete", json.RawMessage(args))
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("orrery mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
	if !over.isError || !strings.Contains(over.text, "refused by the fake session socket") {
		t.Fatalf("tools/call cron_delete = %+v, want a tool error naming the refusal", over)
	}
	fake.take()

	got := runToolCommand(t, envFrom(nil), daemon, args, "cron_delete")
	if got.code != exitFailure || got.stdout != "" || got.stderr != over.text+"\n" {
		t.Fatalf("orrery tool cron_delete = exit %d stdout %q stderr %q, want exit %d and stderr %q",
			got.code, got.stdout, got.stderr, exitFailure, over.text+"\n")
	}
	if rpcs := fake.take(); len(rpcs) != 1 || rpcs[0].path != cronCallPath {
		t.Fatalf("orrery tool cron_delete made RPCs %q, want one CronCall", rpcKeys(rpcs))
	}
}

// TestToolEntryRefusesUnknownNameAndNonObjectStdin gives orrery tool a name that no tool has, no name, extra
// arguments, and stdin that is not one JSON object. Each exits 2 with a usage error that says `orrery tool --help`
// lists the tools, and each makes no RPC.
func TestToolEntryRefusesUnknownNameAndNonObjectStdin(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)
	tests := []struct {
		name  string
		args  []string
		stdin string
	}{
		{name: "no tool named"},
		{name: "unknown name", args: []string{"no_such_tool"}, stdin: "{}"},
		{name: "unknown name with help", args: []string{"no_such_tool", "--help"}},
		{name: "extra argument", args: []string{"cron_list", "extra"}, stdin: "{}"},
		{name: "array stdin", args: []string{"cron_delete"}, stdin: `[1,2]`},
		{name: "string stdin", args: []string{"cron_delete"}, stdin: `"text"`},
		{name: "number stdin", args: []string{"cron_delete"}, stdin: "42"},
		{name: "null stdin", args: []string{"cron_delete"}, stdin: "null"},
		{name: "truncated stdin", args: []string{"cron_delete"}, stdin: `{"id":`},
		{name: "two objects", args: []string{"cron_delete"}, stdin: `{} {}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := runToolCommand(t, envFrom(nil), daemon, tc.stdin, tc.args...)
			if got.code != exitUsage || got.stdout != "" ||
				!strings.Contains(got.stderr, "`orrery tool --help` lists the tools") {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d, no stdout, and stderr naming orrery tool --help",
					got.code, got.stdout, got.stderr, exitUsage)
			}
			if rpcs := fake.take(); len(rpcs) != 0 {
				t.Fatalf("made RPCs %q, want none", rpcKeys(rpcs))
			}
		})
	}
}

// TestToolEntryEmptyStdinIsAnEmptyObject checks that empty stdin reaches a handler as {}: cron_delete, which needs an
// id, answers the same as it does for {} and makes no RPC; and cron_list, which takes no argument, makes the same RPC
// for empty stdin as for {}.
func TestToolEntryEmptyStdinIsAnEmptyObject(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)

	want := runToolCommand(t, envFrom(nil), daemon, "{}", "cron_delete")
	if want.code != exitFailure || !strings.Contains(want.stderr, "id is required") {
		t.Fatalf("cron_delete with {} = exit %d stderr %q, want exit %d and an id required", want.code, want.stderr,
			exitFailure)
	}
	for _, empty := range []string{"", " \n"} {
		if got := runToolCommand(t, envFrom(nil), daemon, empty, "cron_delete"); got != want {
			t.Errorf("cron_delete with stdin %q = %+v, want %+v", empty, got, want)
		}
	}
	if rpcs := fake.take(); len(rpcs) != 0 {
		t.Fatalf("cron_delete made RPCs %q, want none", rpcKeys(rpcs))
	}

	withEmpty := runToolCommand(t, envFrom(nil), daemon, "", "cron_list")
	emptyRPCs := rpcKeys(fake.take())
	withBraces := runToolCommand(t, envFrom(nil), daemon, "{}", "cron_list")
	bracesRPCs := rpcKeys(fake.take())
	if withEmpty != withBraces || !slices.Equal(emptyRPCs, bracesRPCs) || len(emptyRPCs) != 1 {
		t.Fatalf("cron_list with empty stdin ran %+v with RPCs %q, with {} %+v with RPCs %q",
			withEmpty, emptyRPCs, withBraces, bracesRPCs)
	}
}

// TestToolEntryHelpListsToolsAsToolsList checks that `orrery tool --help` prints each tool's name and description, a
// tab between them, exactly as tools/list gives them, and makes no RPC.
func TestToolEntryHelpListsToolsAsToolsList(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)

	cmd := startCallerRun(t, envFrom(nil), "--socket", daemon, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	cmd.send(mcpList)
	listed := requireResult(t, cmd.receive(), 2)
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("orrery mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
	var list struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listed, &list); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}
	var want strings.Builder
	for _, tool := range list.Tools {
		fmt.Fprintf(&want, "%s\t%s\n", tool.Name, tool.Description)
	}

	got := runToolCommand(t, envFrom(nil), daemon, "", "--help")
	if got.code != exitOK || got.stdout != want.String() || got.stderr != "" {
		t.Fatalf("orrery tool --help = exit %d stdout %q stderr %q, want exit %d and the tools of tools/list",
			got.code, got.stdout, got.stderr, exitOK)
	}
	if rpcs := fake.take(); len(rpcs) != 0 {
		t.Fatalf("orrery tool --help made RPCs %q, want none", rpcKeys(rpcs))
	}
}

// TestToolEntryNameHelpShowsDescriptionAndSchema checks that `orrery tool NAME --help` prints the tool's description
// on its first line, then its input schema as JSON, for every tool of the table.
func TestToolEntryNameHelpShowsDescriptionAndSchema(t *testing.T) {
	t.Parallel()
	daemon := startToolDaemon(t, &toolFake{})
	table, err := newToolTable(globals{daemonSocket: daemon}, envFrom(nil))
	if err != nil {
		t.Fatalf("newToolTable: %v", err)
	}
	for _, tool := range table.Tools() {
		t.Run(tool.Name, func(t *testing.T) {
			t.Parallel()
			got := runToolCommand(t, envFrom(nil), daemon, "", tool.Name, "--help")
			if got.code != exitOK || got.stderr != "" {
				t.Fatalf("orrery tool %s --help = exit %d stderr %q, want exit %d and no stderr",
					tool.Name, got.code, got.stderr, exitOK)
			}
			description, schema, found := strings.Cut(got.stdout, "\n")
			if !found || description != tool.Description {
				t.Fatalf("first line = %q, want the tool's description %q", description, tool.Description)
			}
			var gotSchema, wantSchema any
			if err := json.Unmarshal([]byte(schema), &gotSchema); err != nil {
				t.Fatalf("decode printed schema %q: %v", schema, err)
			}
			if err := json.Unmarshal(tool.InputSchema, &wantSchema); err != nil {
				t.Fatalf("decode input schema %s: %v", tool.InputSchema, err)
			}
			if !reflect.DeepEqual(gotSchema, wantSchema) {
				t.Fatalf("printed schema = %s, want %s", schema, tool.InputSchema)
			}
		})
	}
}

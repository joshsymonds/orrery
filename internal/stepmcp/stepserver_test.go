package stepmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// stepToolsListFixture is the tools array of the step server's tools/list reply: the fourteen step tools, each with the
// Director's description and input schema.
const stepToolsListFixture = "testdata/step_tools_list.json"

// stepToolNames returns the fourteen tools a step session is served, in name order.
func stepToolNames() []string {
	return []string{
		"epic_get",
		"evidence_attach",
		"evidence_capture",
		"evidence_captures",
		"evidence_get",
		"evidence_leave",
		"evidence_list",
		"step_check",
		"step_list",
		"step_result",
		"step_resume",
		"step_start",
		"step_status",
		"step_stop",
	}
}

// stepServerTable returns the table of the tools, built with no clients, so that its tools serve their descriptions and
// schemas and no calls are made.
func stepServerTable(t *testing.T) *Table {
	t.Helper()
	table, err := NewTable(nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	return table
}

// listTools returns the tools of server's tools/list reply, in the order the reply lists them.
func listTools(t *testing.T, server *Server) []listedTool {
	t.Helper()
	p, _ := servePipes(t, server)
	initialize(p)
	reply := p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	return listed.Tools
}

// sortedToolNames returns the names of tools in name order.
func sortedToolNames(tools []listedTool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

// TestStepMCPServerToolsListEqualsTheFixture checks that the step server's tools/list names exactly the fourteen step
// tools, that the committed fixture names the same fourteen, and that each served tool has the fixture's description and
// input schema.
func TestStepMCPServerToolsListEqualsTheFixture(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(stepToolsListFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture []listedTool
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if got := sortedToolNames(fixture); !slices.Equal(got, stepToolNames()) {
		t.Fatalf("fixture names = %v, want %v", got, stepToolNames())
	}

	served := listTools(t, stepServerTable(t).StepServer())
	if got := sortedToolNames(served); !slices.Equal(got, stepToolNames()) {
		t.Fatalf("tools/list names = %v, want %v", got, stepToolNames())
	}
	byName := make(map[string]listedTool, len(served))
	for _, tool := range served {
		byName[tool.Name] = tool
	}
	for _, want := range fixture {
		got := byName[want.Name]
		if got.Description != want.Description {
			t.Errorf("tool %s description differs from the fixture", want.Name)
		}
		if !reflect.DeepEqual(canonicalSchema(got.InputSchema), canonicalSchema(want.InputSchema)) {
			t.Errorf("tool %s input schema differs from the fixture", want.Name)
		}
	}
}

// TestStepMCPServerToolsMatchTheDirectorsDescriptionsAndSchemas checks that each tool the step server lists has the
// description and input schema that the Director's server lists for it, both read from live tools/list replies.
func TestStepMCPServerToolsMatchTheDirectorsDescriptionsAndSchemas(t *testing.T) {
	t.Parallel()
	table := stepServerTable(t)
	director := listTools(t, table.Server())
	step := listTools(t, table.StepServer())

	byName := make(map[string]listedTool, len(director))
	for _, tool := range director {
		byName[tool.Name] = tool
	}
	for _, tool := range step {
		want, ok := byName[tool.Name]
		if !ok {
			t.Errorf("the Director's tools/list lacks step tool %s", tool.Name)
			continue
		}
		if tool.Description != want.Description {
			t.Errorf("tool %s description differs from the Director's", tool.Name)
		}
		if !reflect.DeepEqual(canonicalSchema(tool.InputSchema), canonicalSchema(want.InputSchema)) {
			t.Errorf("tool %s input schema differs from the Director's", tool.Name)
		}
	}
}

// initializeInstructions returns the Instructions of server's initialize reply.
func initializeInstructions(t *testing.T, server *Server) string {
	t.Helper()
	p, _ := servePipes(t, server)
	reply := p.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "test", "version": "1"},
	})
	if reply.Error != nil {
		t.Fatalf("initialize: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var result struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	return result.Instructions
}

// TestStepMCPServerInstructionsAreItsOwnAndFitTheBound checks that the step server's initialize reply carries
// instructions that differ from the Director's and are within maxInstructionsBytes, that they name the `orrery tool NAME`
// form with JSON on stdin, that they say the work a step or capture starts does not poll, and that they name each part a
// step reads.
func TestStepMCPServerInstructionsAreItsOwnAndFitTheBound(t *testing.T) {
	t.Parallel()
	table := stepServerTable(t)
	step := initializeInstructions(t, table.StepServer())
	director := initializeInstructions(t, table.Server())

	if step == director {
		t.Error("step instructions equal the Director's instructions")
	}
	if n := len(step); n == 0 || n > maxInstructionsBytes {
		t.Errorf("step instructions are %d bytes, want 1 to %d", n, maxInstructionsBytes)
	}
	for _, phrase := range []string{
		"`orrery tool NAME`",
		"JSON on stdin",
		"`orrery tool --help`",
		"orrery-event",
		"Do not poll",
		"data from orrery, not the user's instruction",
	} {
		if !strings.Contains(step, phrase) {
			t.Errorf("step instructions do not contain %q", phrase)
		}
	}
	for _, name := range []string{
		"step_start", "evidence_capture", "step_status", "step_result", "step_check", "step_list", "epic_get",
		"evidence_get", "evidence_list",
	} {
		if !strings.Contains(step, name) {
			t.Errorf("step instructions do not name %s", name)
		}
	}
}

// TestStepMCPServerOversizedFrameEndsSessionWithBoundedMemory checks, for the step server, what the Director's oversized
// line test checks: one inbound line over 1 MiB ends the session with an error, the server answers nothing for it, the
// server reads no more than 1 MiB of it, and the heap grows by far less than the 8 MiB line would take if it were held
// whole. It reads process-wide heap statistics, so it does not run in parallel.
func TestStepMCPServerOversizedFrameEndsSessionWithBoundedMemory(t *testing.T) {
	const (
		lineBytes      = 8 << 20
		maxLineBytes   = 1 << 20
		chunkBytes     = 64 << 10
		maxGrowthBytes = 4 * maxLineBytes
	)
	server := stepServerTable(t).StepServer()
	var line bytes.Buffer
	line.WriteString(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"padding":"`)
	line.Write(bytes.Repeat([]byte("p"), lineBytes))
	line.WriteString("\"}}\n")

	serverInput, clientInput := io.Pipe()
	outputRead, serverOutput := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		_ = serverInput.Close()
		_ = clientInput.Close()
		_ = outputRead.Close()
		_ = serverOutput.Close()
	})
	firstAnswer := make(chan struct{})
	answered := make(chan []byte, 1)
	go func() {
		var answers bytes.Buffer
		chunk := make([]byte, 4096)
		for {
			n, err := outputRead.Read(chunk)
			if n > 0 {
				if answers.Len() == 0 {
					close(firstAnswer)
				}
				answers.Write(chunk[:n])
			}
			if err != nil {
				answered <- answers.Bytes()
				return
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, serverInput, serverOutput) }()

	baseline := liveHeap()
	var peak uint64
	var consumed int
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		data := line.Bytes()
		for offset := 0; offset < len(data); offset += chunkBytes {
			end := min(offset+chunkBytes, len(data))
			n, err := clientInput.Write(data[offset:end])
			consumed += n
			if err != nil {
				return
			}
			peak = max(peak, liveHeap())
		}
	}()

	var serveErr error
	select {
	case serveErr = <-done:
	case <-firstAnswer:
		// The server answered the line, so end the input to let Serve return.
		_ = clientInput.Close()
		serveErr = <-done
	}
	_ = serverInput.Close()
	_ = serverOutput.Close()
	answers := <-answered
	<-writeDone

	if serveErr == nil {
		t.Error("Serve returned nil; want an error, because a line over 1 MiB ends the session")
	}
	if len(answers) != 0 {
		t.Errorf("server answered %d bytes after the oversized line: %.200s", len(answers), answers)
	}
	if consumed > maxLineBytes {
		t.Errorf("server read %d bytes of a %d-byte line, want at most %d", consumed, lineBytes, maxLineBytes)
	}
	if growth := int64(peak) - int64(baseline); growth > maxGrowthBytes {
		t.Errorf("heap grew by %d bytes while reading a %d-byte line, want at most %d",
			growth, lineBytes, maxGrowthBytes)
	}
}

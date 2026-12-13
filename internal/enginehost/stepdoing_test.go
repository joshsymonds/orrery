package enginehost

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepDoingID is the id of the invented step the doing tests run, and stepDoingDesign the invented design it is a
// design step of.
const (
	stepDoingID     = "step-doing-run"
	stepDoingDesign = "synthetic-doing-design"
	stepDoingDir    = "/synthetic/worktree"
)

// stepDoingClock is the fake clock the doing tests read: every reading is at, so no test reads the wall clock.
type stepDoingClock struct{ at time.Time }

// Now returns the clock's reading.
func (c stepDoingClock) Now() time.Time { return c.at }

// stepDoingSpy is the Applier of a doing test's writer. It stores each batch in the store as the daemon does, records
// the ops it stored in order, and sends on stored once for each design step doing op it stores.
type stepDoingSpy struct {
	db     *store.Store
	mu     sync.Mutex
	ops    []store.EngineOp
	stored chan struct{}
}

// ApplyEngine stores ops in the spy's store, then records them and signals each design step doing op.
func (s *stepDoingSpy) ApplyEngine(ctx context.Context, ops []store.EngineOp, now time.Time) error {
	if err := s.db.ApplyEngine(ctx, ops, now); err != nil {
		return err
	}
	s.mu.Lock()
	s.ops = append(s.ops, ops...)
	s.mu.Unlock()
	for _, op := range ops {
		if _, ok := op.(store.DesignStepDoing); ok {
			s.stored <- struct{}{}
		}
	}
	return nil
}

// storedOps returns the ops the spy has stored, in order.
func (s *stepDoingSpy) storedOps() []store.EngineOp {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ops)
}

// doingWrites returns the design step doing ops the spy has stored, in order.
func (s *stepDoingSpy) doingWrites() []store.DesignStepDoing {
	var writes []store.DesignStepDoing
	for _, op := range s.storedOps() {
		if doing, ok := op.(store.DesignStepDoing); ok {
			writes = append(writes, doing)
		}
	}
	return writes
}

// stepDoingFixture is a running step whose store holds a running step row, and a design step row when design is set.
type stepDoingFixture struct {
	store  *store.Store
	writer *Writer
	spy    *stepDoingSpy
	run    *stepRun
}

// newStepDoingFixture returns a fixture whose step is a design step of stepDoingDesign when design is set, a step of no
// design otherwise. Its run is built but not started.
func newStepDoingFixture(t *testing.T, design bool) *stepDoingFixture {
	t.Helper()
	ctx := t.Context()
	s, _ := openStore(t)
	clock := stepDoingClock{at: time.Unix(1_700_000_000, 0)}
	created := clock.Now()
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: stepDoingID, Dir: stepDoingDir, State: "working", Kind: store.KindStep},
		store.StepAdd{
			ID: stepDoingID, Agent: "researcher", Prompt: "look", Schema: stepLoopSchema, Workspace: stepDoingDir,
			Revision: "abc123", Worktree: stepDoingDir, DoneValue: stepLoopDone,
		},
	}, created); err != nil {
		t.Fatalf("add step row: %v", err)
	}
	if design {
		if err := s.CreateDesign(ctx, store.Design{
			ID: stepDoingDesign, Title: "Synthetic doing design", Conversation: "synthetic-conversation",
			Created: created,
		}); err != nil {
			t.Fatalf("CreateDesign: %v", err)
		}
		if err := s.AddDesignStep(ctx, store.DesignStep{
			Step: stepDoingID, Design: stepDoingDesign, Kind: store.StepResearch, Subject: "Does it hold?",
			Repository: "/synthetic/repo", Revision: "abc123", Created: created,
		}); err != nil {
			t.Fatalf("AddDesignStep: %v", err)
		}
	}
	spy := &stepDoingSpy{db: s, stored: make(chan struct{}, 16)}
	writer := NewWriter(WriterConfig{Applier: spy, Now: clock.Now})
	startRun(t, writer)
	run := newStepRun(stepRunConfig{
		id: stepDoingID, schema: stepLoopSchema, doneValue: stepLoopDone, sessions: &stepLoopSessions{writer: writer},
		store: s, writer: writer, logger: slog.New(slog.DiscardHandler), host: hostexec.NewLocal(), now: clock.Now,
		dir: stepDoingDir,
	})
	return &stepDoingFixture{store: s, writer: writer, spy: spy, run: run}
}

// settle returns once every op queued before the call is stored. The writer stores ops in queue order, so a barrier op
// that is stored has been preceded by all earlier ops.
func (f *stepDoingFixture) settle(t *testing.T) {
	t.Helper()
	if err := f.writer.Commit(t.Context(), stepDoingID, store.EngineTextClear{ID: stepDoingID}); err != nil {
		t.Fatalf("settle writer: %v", err)
	}
}

// doingOf returns the design step row's doing line, and fails the test when no design step row holds the step.
func (f *stepDoingFixture) doingOf(t *testing.T) string {
	t.Helper()
	row, found, err := f.store.DesignStepOf(t.Context(), stepDoingID)
	if err != nil || !found {
		t.Fatalf("DesignStepOf: found %v, err %v", found, err)
	}
	return row.Doing
}

// toolCall returns a top-level tool call block of the named tool with input as its input, as the session hands it.
func toolCall(name string, input map[string]any) session.Block {
	raw, err := json.Marshal(input)
	if err != nil {
		panic(err)
	}
	return session.Block{Kind: session.BlockToolCall, ToolUseID: "toolu_synthetic", Name: name, Input: raw}
}

// TestDesignStepDoingWordsShowToolAndMainArgument checks the doing line of the tools that read a file, search for a
// pattern or run a command: the tool's name, then its main argument, a file under the worktree shown relative to it,
// and a command shown by its first line with its ends trimmed.
func TestDesignStepDoingWordsShowToolAndMainArgument(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}, "Read push/send.go"},
		{"Edit", map[string]any{"file_path": stepDoingDir + "/push/send.go", "old_string": "a"}, "Edit push/send.go"},
		{"Write", map[string]any{"file_path": "push/send.go"}, "Write push/send.go"},
		{"Write", map[string]any{"file_path": "/elsewhere/notes.md"}, "Write /elsewhere/notes.md"},
		{"Grep", map[string]any{"pattern": "func Send", "path": stepDoingDir}, "Grep func Send"},
		{"Glob", map[string]any{"pattern": "**/*.go"}, "Glob **/*.go"},
		{"Bash", map[string]any{"command": "go test ./internal/cache\n-run TestCache", "timeout": 5},
			"Bash go test ./internal/cache"},
		{"Bash", map[string]any{"command": "  ls -la  "}, "Bash ls -la"},
	}
	for _, c := range cases {
		got := stepDoingWords(toolCall(c.name, c.input), stepDoingDir)
		if got != c.want {
			t.Errorf("stepDoingWords(%s %v) = %q, want %q", c.name, c.input, got, c.want)
		}
	}
}

func TestDesignStepDoingNativeEdit(t *testing.T) {
	t.Parallel()
	block := toolCall("fileChange", map[string]any{"changes": []map[string]string{
		{"path": stepDoingDir + "/push/send.go", "diff": "patch text"}, {"path": "another.go"},
	}})
	block.Action = session.ActionEdit
	if got := stepDoingWords(block, stepDoingDir); got != "fileChange push/send.go" {
		t.Errorf("doing = %q, want the native tool name and first relative file", got)
	}
	block.Input = json.RawMessage(`{"changes":[]}`)
	if got := stepDoingWords(block, stepDoingDir); got != block.Name {
		t.Errorf("empty edit doing = %q, want %q", got, block.Name)
	}
}

func TestDesignStepDoingNativeCommand(t *testing.T) {
	t.Parallel()
	block := toolCall("commandExecution", map[string]any{"command": "  make check\nmake clean"})
	block.Action = session.ActionCommand
	if got := stepDoingWords(block, stepDoingDir); got != "commandExecution make check" {
		t.Errorf("doing = %q, want the native tool name and first command line", got)
	}
	block.Name, block.Action = "Bash", session.ActionMCP
	if got := stepDoingWords(block, stepDoingDir); got != "Bash" {
		t.Errorf("MCP tool's command argument exposed as a shell command: %q", got)
	}
}

// TestDesignStepDoingWordsNameAloneWithoutMainArgument checks that a tool with no main argument in its input, a tool
// whose input is not an object, and a tool whose doing line names no argument, show their name alone.
func TestDesignStepDoingWordsNameAloneWithoutMainArgument(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		block session.Block
	}{
		{"Read with no file", toolCall("Read", map[string]any{"offset": 3})},
		{"Bash with a blank command", toolCall("Bash", map[string]any{"command": "   \n"})},
		{"Read with input that is not an object", session.Block{
			Kind: session.BlockToolCall, Name: "Read", Input: json.RawMessage(`"push/send.go"`),
		}},
		{"tool not named for a doing line", toolCall("WebFetch", map[string]any{"url": "https://example.test"})},
	}
	for _, c := range cases {
		got := stepDoingWords(c.block, stepDoingDir)
		if want := c.block.Name; got != want {
			t.Errorf("%s: stepDoingWords = %q, want the name %q alone", c.name, got, want)
		}
	}
}

// TestDesignStepDoingWordsCutToLimit checks that a doing line longer than stepDoingBytes is cut to it at a rune
// boundary, so the line stays valid UTF-8 and keeps the words it can.
func TestDesignStepDoingWordsCutToLimit(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 200)
	got := stepDoingWords(toolCall("Bash", map[string]any{"command": long}), stepDoingDir)
	if want := "Bash " + long[:stepDoingBytes-len("Bash ")]; got != want {
		t.Errorf("long command line = %q, want %q", got, want)
	}

	multi := strings.Repeat("é", 80)
	got = stepDoingWords(toolCall("Grep", map[string]any{"pattern": multi}), stepDoingDir)
	if len(got) > stepDoingBytes || !utf8.ValidString(got) {
		t.Errorf("cut line %q is %d bytes, want at most %d valid UTF-8 bytes", got, len(got), stepDoingBytes)
	}
}

// TestDesignStepDoingEventNotesOnlyTopLevelToolCalls checks that the doing line follows a top-level tool call alone: a
// tool call a subagent makes, and a text block, store nothing for the step.
func TestDesignStepDoingEventNotesOnlyTopLevelToolCalls(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	f.run.Event(session.Block{
		Kind: session.BlockToolCall, ToolUseID: "toolu_sub", ParentToolUseID: "toolu_task", Name: "Read",
		Input: json.RawMessage(`{"file_path":"/synthetic/worktree/nested.go"}`),
	})
	f.run.Event(session.Block{Kind: session.BlockText, Text: "I will read the file"})
	f.run.writeDoing(t.Context())
	f.settle(t)
	if writes := f.spy.doingWrites(); len(writes) != 0 {
		t.Fatalf("doing writes = %v, want none for a nested call and a text block", writes)
	}
}

// TestDesignStepDoingRunWritesTheDesignStepRow checks that a design step's first top-level tool call is stored as its
// design step row's doing line, with no tool call before it carrying one.
func TestDesignStepDoingRunWritesTheDesignStepRow(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	if doing := f.doingOf(t); doing != "" {
		t.Fatalf("doing before any tool call = %q, want none", doing)
	}
	f.run.Event(toolCall("Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}))
	f.run.writeDoing(t.Context())
	f.settle(t)
	if got := f.doingOf(t); got != "Read push/send.go" {
		t.Fatalf("doing = %q, want %q", got, "Read push/send.go")
	}
}

// TestDesignStepDoingNextToolCallReplacesIt checks that each top-level tool call replaces the step's doing line, and
// that the writes are stored in the order the calls came in.
func TestDesignStepDoingNextToolCallReplacesIt(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	f.run.Event(toolCall("Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}))
	f.run.writeDoing(t.Context())
	f.run.Event(toolCall("Grep", map[string]any{"pattern": "func Send"}))
	f.run.writeDoing(t.Context())
	f.settle(t)
	writes := f.spy.doingWrites()
	if len(writes) != 2 || writes[0].Doing != "Read push/send.go" || writes[1].Doing != "Grep func Send" {
		t.Fatalf("doing writes = %v, want the read then the grep", writes)
	}
	if got := f.doingOf(t); got != "Grep func Send" {
		t.Fatalf("doing = %q, want the grep's %q", got, "Grep func Send")
	}
}

// TestDesignStepDoingOtherStepsStoreNothing checks that a step with no design step row stores no doing line, so only
// design steps pay the write.
func TestDesignStepDoingOtherStepsStoreNothing(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, false)
	f.run.Event(toolCall("Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}))
	f.run.writeDoing(t.Context())
	f.settle(t)
	if writes := f.spy.doingWrites(); len(writes) != 0 {
		t.Fatalf("doing writes of a step with no design step row = %v, want none", writes)
	}
}

// TestDesignStepDoingEndClearsIt checks that a design step's end clears its doing line in the batch that stores its
// end, so an ended step carries none.
func TestDesignStepDoingEndClearsIt(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	f.run.Event(toolCall("Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}))
	f.run.writeDoing(t.Context())
	f.settle(t)
	if got := f.doingOf(t); got != "Read push/send.go" {
		t.Fatalf("doing before the end = %q, want %q", got, "Read push/send.go")
	}
	f.run.finish(t.Context(), stepLoopEndDone, "", "")
	f.settle(t)
	if got := f.doingOf(t); got != "" {
		t.Fatalf("doing after the end = %q, want none", got)
	}
	if writes := f.spy.doingWrites(); len(writes) != 2 || writes[1].Doing != "" {
		t.Fatalf("doing writes = %v, want the read then the clear of the end", writes)
	}
}

// TestDesignStepDoingLateWriteAfterEndStoresNothing checks that a doing line that reaches the store after the step has
// ended stores nothing, so an ended step never carries one.
func TestDesignStepDoingLateWriteAfterEndStoresNothing(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	f.run.finish(t.Context(), stepLoopEndDone, "", "")
	late := store.DesignStepDoing{Step: stepDoingID, Doing: "Read late.go"}
	if err := f.writer.Commit(t.Context(), stepDoingID, late); err != nil {
		t.Fatalf("Commit late doing: %v", err)
	}
	if got := f.doingOf(t); got != "" {
		t.Fatalf("doing of the ended step = %q, want none", got)
	}
}

// TestDesignStepDoingNoWriteAfterEndIsQueued checks that a tool call the step runs after its end is decided is not
// queued, so no doing line follows the end's clear.
func TestDesignStepDoingNoWriteAfterEndIsQueued(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	f.run.Event(toolCall("Read", map[string]any{"file_path": stepDoingDir + "/push/send.go"}))
	f.run.writeDoing(t.Context())
	f.run.finish(t.Context(), stepLoopEndDone, "", "")
	f.run.Event(toolCall("Grep", map[string]any{"pattern": "late"}))
	f.run.writeDoing(t.Context())
	f.settle(t)
	writes := f.spy.doingWrites()
	if len(writes) != 2 || writes[1].Doing != "" {
		t.Fatalf("doing writes = %v, want the read then the end's clear and nothing after", writes)
	}
}

// TestDesignStepDoingLoopWritesOnTheEvent checks that a running step's loop writes the doing line of a tool call the
// moment the call is handed to it, with no timer. The test blocks on the store's signal, not on a clock.
func TestDesignStepDoingLoopWritesOnTheEvent(t *testing.T) {
	t.Parallel()
	f := newStepDoingFixture(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.run.run(ctx)
	}()
	f.run.Event(toolCall("Glob", map[string]any{"pattern": "**/*.go"}))
	<-f.spy.stored
	if got := f.doingOf(t); got != "Glob **/*.go" {
		t.Fatalf("doing = %q, want %q", got, "Glob **/*.go")
	}
	cancel()
	<-done
}

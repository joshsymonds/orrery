package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepDoingBytes is the longest doing line a design step keeps.
const stepDoingBytes = 100

// stepDoingFilePath is the input key that holds the file a file tool works on.
const stepDoingFilePath = "file_path"

// stepDoingArg returns the tool's main argument, or an empty string for a name alone.
func stepDoingArg(block session.Block, dir string) string {
	if block.Action == session.ActionMCP {
		return ""
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(block.Input, &input); err != nil {
		return ""
	}
	switch {
	case block.Action.IsCommand(block.Name):
		return stringField(input, "command")
	case block.Action == session.ActionEdit, block.Name == "Read", block.Name == "Edit", block.Name == "Write":
		return stepDoingRelative(stepFilePath(input), dir)
	case block.Name == "Grep", block.Name == "Glob":
		return stringField(input, "pattern")
	default:
		return ""
	}
}

// stepFilePath reads a single file or the first file of a batch, leaving patch text out of the doing line.
func stepFilePath(input map[string]json.RawMessage) string {
	if file := stringField(input, stepDoingFilePath); file != "" {
		return strings.TrimSpace(file)
	}
	var changes []struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(input["changes"], &changes); err != nil || len(changes) == 0 {
		return ""
	}
	return strings.TrimSpace(changes[0].Path)
}

// stepDoingWords returns the doing line of a top-level tool call block a step runs: the tool's name and its main
// argument, as in "Read push/send.go". A file is shown relative to dir, the step's worktree, when it lies under it, and
// a command shows its first line. The line is kept to stepDoingBytes at a rune boundary. A tool with no main argument
// in its input shows its name alone.
func stepDoingWords(block session.Block, dir string) string {
	arg, _, _ := strings.Cut(strings.TrimSpace(stepDoingArg(block, dir)), "\n")
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return stepDoingCut(block.Name)
	}
	return stepDoingCut(block.Name + " " + arg)
}

// stepDoingRelative returns path relative to dir when path is absolute and lies under dir, and path as it is otherwise.
func stepDoingRelative(path, dir string) string {
	if dir == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return rel
}

// stepDoingCut returns the first stepDoingBytes bytes of line, backed off to a rune boundary.
func stepDoingCut(line string) string {
	if len(line) <= stepDoingBytes {
		return line
	}
	n := stepDoingBytes
	for n > 0 && !utf8.RuneStart(line[n]) {
		n--
	}
	return line[:n]
}

// designStepReader reads a design step row by its step id. A step run reads it through its store when the store
// satisfies it, as *store.Store does, so only a design step's tool calls are written.
type designStepReader interface {
	DesignStepOf(ctx context.Context, step string) (store.DesignStep, bool, error)
}

// noteDoing records doing as the doing line of the step's latest top-level tool call and signals the loop to write it.
// It never blocks: a line not yet written is replaced by the next one.
func (r *stepRun) noteDoing(doing string) {
	r.doingMu.Lock()
	r.doing, r.doingPending = doing, true
	r.doingMu.Unlock()
	select {
	case r.doingWake <- struct{}{}:
	default:
	}
}

// writeDoing stores the doing line noteDoing recorded as the step's design_steps.doing, when a design step row holds
// the step. A step with no design step row stores nothing, and neither does a step that is ending, since its end clears
// the doing line (see finishEnd). It runs on the loop, so the store read it makes may wait.
func (r *stepRun) writeDoing(ctx context.Context) {
	r.doingMu.Lock()
	doing, pending := r.doing, r.doingPending
	r.doingPending = false
	r.doingMu.Unlock()
	if !pending {
		return
	}
	design, err := r.isDesignStep(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "read design step", "step", r.id, "err", err)
		return
	}
	if !design {
		return
	}
	r.doingWriteMu.Lock()
	defer r.doingWriteMu.Unlock()
	if r.doingClosed {
		return
	}
	if err = r.writer.Put(ctx, r.id, store.DesignStepDoing{Step: r.id, Doing: doing}); err != nil {
		r.logger.ErrorContext(ctx, "write design step doing", "step", r.id, "err", err)
		return
	}
	r.doingStored = true
}

// isDesignStep reports whether a design step row holds the step. A store that does not read design step rows holds
// none.
func (r *stepRun) isDesignStep(ctx context.Context) (bool, error) {
	reader, ok := r.store.(designStepReader)
	if !ok {
		return false, nil
	}
	_, found, err := reader.DesignStepOf(ctx, r.id)
	if err != nil {
		return false, fmt.Errorf("read design step %s: %w", r.id, err)
	}
	return found, nil
}

// endDoing closes the doing line as the step's end is decided, so no later write stores one, and returns the op that
// clears the line ahead of the end when a design step's doing line was stored. It returns no op for any other step.
func (r *stepRun) endDoing() []store.EngineOp {
	r.doingWriteMu.Lock()
	defer r.doingWriteMu.Unlock()
	r.doingClosed = true
	if !r.doingStored {
		return nil
	}
	return []store.EngineOp{store.DesignStepDoing{Step: r.id, Doing: ""}}
}

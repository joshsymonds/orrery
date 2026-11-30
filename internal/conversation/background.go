package conversation

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Background task types, as BackgroundTask.Type has them.
const (
	taskShell = "shell"
	taskAgent = "agent"
)

// Background task statuses, as BackgroundTask.Status has them.
const (
	statusRunning = "running"
	statusDone    = "done"
	statusFailed  = "failed"
	statusStopped = "stopped"
)

// Tool names that start a background task: a Bash call starts a shell, and an Agent or Task call starts an agent.
const (
	bashTool  = "Bash"
	agentTool = "Agent"
	taskTool  = "Task"
)

// taskNotificationOrigin is the origin kind of the line that Claude Code writes when a background task stops.
const taskNotificationOrigin = "task-notification"

// BackgroundTask is one background task that a transcript started. Started and Ended are the unix seconds of the lines
// that started the task and that last ended it. Ended is 0 and Status is running while the task runs.
type BackgroundTask struct {
	ID           string
	ToolUseID    string
	Description  string
	Type         string
	SubagentType string
	Status       string
	Started      int64
	Ended        int64
}

// Background tracks the background tasks of one transcript. Its zero value has read no line. A background tool call
// starts a task once its tool result names the task's id, and a task-notification line ends the task it names, with
// the status it reports. A task keeps the status and end of the newest notification that names it.
type Background struct {
	// tasks holds the tasks in the order they start, and index holds the position of each task id in tasks.
	tasks []BackgroundTask
	index map[string]int
	// starts holds the background tool calls whose results have not yet named their tasks, by tool use id.
	starts map[string]BackgroundTask
	// offset is the line start just past the last line the tracker has read.
	offset int64
}

// Tasks returns the tasks the transcript has started so far, in the order they started.
func (b *Background) Tasks() []BackgroundTask {
	return slices.Clone(b.tasks)
}

// Advance reads the complete lines of the transcript at path from the offset the tracker has reached up to offset to,
// and feeds them to Feed in file order. to must be a line end at or after that offset, and the transcript must hold a
// complete line for every byte from the offset to to. An error leaves the tracker at the last line it fed.
func (b *Background) Advance(path string, to int64) error {
	if to < b.offset {
		return fmt.Errorf("background offset %d is before the tracker's %d", to, b.offset)
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	defer file.Close()
	reader := bufio.NewReader(io.NewSectionReader(file, b.offset, to-b.offset))
	for {
		line, readErr := reader.ReadBytes('\n')
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read transcript: %w", readErr)
		}
		b.Feed(line)
		b.offset += int64(len(line))
	}
	if b.offset != to {
		return fmt.Errorf("transcript has no complete line from offset %d to %d", b.offset, to)
	}
	return nil
}

// Feed folds one transcript line into the tracker, after the lines fed before it. A line that does not decode, or that
// is a meta or sidechain line, changes nothing, as does a line that starts or ends no background task.
func (b *Background) Feed(line []byte) {
	var entry transcriptLine
	if json.Unmarshal(line, &entry) != nil || entry.IsMeta || entry.IsSidechain {
		return
	}
	ts := unixSeconds(entry.Timestamp)
	switch entry.Type {
	case assistantType:
		b.startTools(entry.Message.Content, ts)
	case userType:
		text, blocks := splitContent(entry.Message.Content)
		b.finishTools(entry.ToolUseResult, blocks)
		b.notify(entry.Origin.Kind, text, ts)
	}
}

// startTools records the background tool calls of an assistant line. Each one waits for its tool result to name its
// task.
func (b *Background) startTools(content json.RawMessage, ts int64) {
	_, blocks := splitContent(content)
	for _, block := range blocks {
		if stringField(block, "type") != "tool_use" {
			continue
		}
		start, ok := backgroundStart(block)
		if !ok {
			continue
		}
		start.ToolUseID, start.Started = stringField(block, "id"), ts
		if b.starts == nil {
			b.starts = make(map[string]BackgroundTask)
		}
		b.starts[start.ToolUseID] = start
	}
}

// finishTools starts the task that a tool result names, when the result answers a background tool call. A line's
// toolUseResult belongs to its one tool result, so a line that holds more than one result names no task.
func (b *Background) finishTools(toolUseResult json.RawMessage, blocks []contentBlock) {
	var results []contentBlock
	for _, block := range blocks {
		if stringField(block, "type") == "tool_result" {
			results = append(results, block)
		}
	}
	if len(results) != 1 {
		return
	}
	toolUseID := stringField(results[0], "tool_use_id")
	start, ok := b.starts[toolUseID]
	if !ok {
		return
	}
	delete(b.starts, toolUseID)
	id := backgroundID(start.Type, toolUseResult)
	if id == "" {
		return
	}
	start.ID, start.Status = id, statusRunning
	b.add(start)
}

// notify ends the task that a task-notification line names, with the status the line reports and the line's time. A
// line of another origin, a status that ends no task, and an id no task has change nothing.
func (b *Background) notify(origin, text string, ts int64) {
	if origin != taskNotificationOrigin {
		return
	}
	i, known := b.index[childText(text, "task-id")]
	status, ends := notifiedStatus(childText(text, "status"))
	if !known || !ends {
		return
	}
	b.tasks[i].Status, b.tasks[i].Ended = status, ts
}

// add records a started task, unless a task with its id is already recorded.
func (b *Background) add(task BackgroundTask) {
	if _, known := b.index[task.ID]; known {
		return
	}
	if b.index == nil {
		b.index = make(map[string]int)
	}
	b.index[task.ID] = len(b.tasks)
	b.tasks = append(b.tasks, task)
}

// backgroundStart returns the task that a tool_use block starts when it runs in the background: a shell for a Bash
// call, and an agent for an Agent or Task call. Its id, tool use id and start are not set yet. ok is false for any
// other block.
func backgroundStart(block contentBlock) (BackgroundTask, bool) {
	var input contentBlock
	if json.Unmarshal(block["input"], &input) != nil || !boolField(input, "run_in_background") {
		return BackgroundTask{}, false
	}
	switch stringField(block, "name") {
	case bashTool:
		return BackgroundTask{Type: taskShell, Description: stringField(input, "command"), Status: statusRunning}, true
	case agentTool, taskTool:
		return BackgroundTask{
			Type:         taskAgent,
			Description:  stringField(input, "description"),
			SubagentType: stringField(input, "subagent_type"),
			Status:       statusRunning,
		}, true
	}
	return BackgroundTask{}, false
}

// backgroundID returns the id that a tool result's toolUseResult names for a task of taskType: the backgroundTaskId of
// a shell, and the agentId of an agent. It returns "" when the result names none.
func backgroundID(taskType string, toolUseResult json.RawMessage) string {
	var named struct {
		BackgroundTaskID string `json:"backgroundTaskId"`
		AgentID          string `json:"agentId"`
	}
	if json.Unmarshal(toolUseResult, &named) != nil {
		return ""
	}
	if taskType == taskShell {
		return named.BackgroundTaskID
	}
	return named.AgentID
}

// notifiedStatus returns the status that a task-notification's status gives a task, and false when it ends no task.
// completed is done, failed is failed, and killed and stopped are stopped.
func notifiedStatus(status string) (string, bool) {
	switch status {
	case "completed":
		return statusDone, true
	case "failed":
		return statusFailed, true
	case "killed", "stopped":
		return statusStopped, true
	}
	return "", false
}

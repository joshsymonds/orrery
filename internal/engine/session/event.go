package session

import (
	"encoding/json"
	"time"
)

// Event is one thing a session reports to its host. It is sealed: only the event types of this
// package implement it.
type Event interface {
	isEvent()
}

// Line is the events one stdout line of a session carries. Start and End are stdout byte offsets from
// the start of the stream: Start is the line's first byte and End is just past its LF, so the next line
// starts at End. Events is in order and may be empty.
type Line struct {
	Report     *Report
	Start, End int64
	Events     []Event
}

// Started reports that a session initialized: the session id claude assigned, the permission mode the
// session runs in, the agent names claude loaded, in the order its init line gives them, and the tool names
// its init line lists, in the same order. Agents is nil when the init line has no agents field, and Tools is
// nil when it has no tools field.
type Started struct {
	Model          string   `json:"model"`
	SessionID      string   `json:"sessionId"`
	PermissionMode string   `json:"permissionMode"`
	Agents         []string `json:"agents"`
	Tools          []string `json:"tools"`
}

func (Started) isEvent() {}

// TextDelta is one streamed piece of assistant text. MessageID names the message it belongs to, Index
// the content block within that message, and ParentToolUseID the tool call of the subagent that streams
// it, empty for the main conversation.
type TextDelta struct {
	MessageID       string `json:"messageId"`
	Index           int    `json:"index"`
	ParentToolUseID string `json:"parentToolUseId"`
	Text            string `json:"text"`
}

func (TextDelta) isEvent() {}

// TextAbandoned retires an unfinished main-thread item without publishing
// a finished block. The provider gives the whole item a unique message ID.
type TextAbandoned struct {
	MessageID string
}

func (TextAbandoned) isEvent() {}

// ThinkingDelta is one streamed piece of thinking, keyed the same way as TextDelta.
type ThinkingDelta struct {
	MessageID       string
	Index           int
	ParentToolUseID string
	Text            string
}

func (ThinkingDelta) isEvent() {}

// ToolCallStarted reports that a tool call's content block began: its tool use id and tool name. It
// is keyed the same way as TextDelta.
type ToolCallStarted struct {
	Action          ToolAction
	MessageID       string
	Index           int
	ParentToolUseID string
	ToolUseID       string
	Name            string
}

func (ToolCallStarted) isEvent() {}

// BlockKind names the kind of a finished content block.
type BlockKind string

// The kinds of finished content block.
const (
	BlockText       BlockKind = "text"
	BlockThinking   BlockKind = "thinking"
	BlockToolCall   BlockKind = "tool_call"
	BlockToolResult BlockKind = "tool_result"
)

// Block is one finished content block. Role is the side that wrote it, "assistant" or "user". A tool
// call carries its ToolUseID, Name and Input; a tool result carries its ToolUseID, Content and IsError,
// and the lines it added and removed when it is the only result of a successful file edit. A thinking
// block carries its text and never its signature. APIError is the API error the block's message carries, such as
// "invalid_request" on a refused prompt, and is empty when the message carries none.
type Block struct {
	Action          ToolAction      `json:"action"`
	Kind            BlockKind       `json:"kind"`
	Role            string          `json:"role"`
	MessageID       string          `json:"messageId"`
	ParentToolUseID string          `json:"parentToolUseId"`
	Text            string          `json:"text"`
	ToolUseID       string          `json:"toolUseId"`
	Name            string          `json:"name"`
	Input           json.RawMessage `json:"input"`
	Content         json.RawMessage `json:"content"`
	IsError         bool            `json:"isError"`
	Added           int64           `json:"added"`
	Removed         int64           `json:"removed"`
	APIError        string          `json:"apiError"`
}

func (Block) isEvent() {}

// AssistantError reports the API error an assistant message carries, such as "rate_limit" on a turn that
// hit a usage limit. It comes before the message's block events.
type AssistantError struct {
	Error string
}

func (AssistantError) isEvent() {}

// RequestKind names the kind of a request the session makes of its host.
type RequestKind string

// The kinds of request a session makes of its host.
const (
	RequestQuestion   RequestKind = "question"
	RequestPermission RequestKind = "permission"
	RequestOther      RequestKind = "other"
)

// Request is a control request the session waits on its host to answer. Refused reports a request the
// package cannot answer, including a question of a shape the host cannot answer: the session declines it
// itself, so the host must not answer it. WriteID is the
// write id of the request's event, "event:" plus the Start of its line and the event's index in the line,
// which a write the session makes for the request carries. Answered reports a request the host answered
// before the session was re-adopted, so the host must not answer it again.
type Request struct {
	Kind      RequestKind
	RequestID string
	ToolUseID string
	ToolName  string
	Subtype   string
	Input     json.RawMessage
	Refused   bool
	WriteID   string
	Answered  bool
}

func (Request) isEvent() {}

// RequestCancelled reports that the session withdrew an open request before the host answered it.
type RequestCancelled struct {
	RequestID string
	ToolUseID string
}

func (RequestCancelled) isEvent() {}

// NoticeKind names the kind of a notice the session reports without a turn.
type NoticeKind string

// The kinds of notice a session reports.
const (
	NoticeCompaction    NoticeKind = "compaction"
	NoticeAPIRetry      NoticeKind = "api_retry"
	NoticeAuthStatus    NoticeKind = "auth_status"
	NoticeInformational NoticeKind = "informational"
	NoticeHookFailed    NoticeKind = "hook_failed"
)

// Notice is a message the session reports about itself: its text, and the line it came from.
type Notice struct {
	Kind NoticeKind
	Text string
	Line []byte
}

func (Notice) isEvent() {}

// RateLimit reports the session's subscription rate-limit state from a rate_limit_event line: its
// status, the rate-limit type it applies to and the time it resets. Kind is empty when the line gives
// no type and ResetsAt is the zero time when it gives no reset.
type RateLimit struct {
	Utilization *float64 // Fraction used, nil when the provider gave no reading.
	Status      string
	Kind        string
	ResetsAt    time.Time

	QuotaKey        QuotaKey
	Slot            string // Stable provider slot, independent of the legacy Kind spelling.
	DurationSeconds *int64
	Limited         *bool // Explicit evidence only; nil means unknown.
}

func (RateLimit) isEvent() {}

// BackgroundTask is one task the session runs in the background.
type BackgroundTask struct {
	TaskID      string
	TaskType    string
	Description string
}

// BackgroundTasks reports the background tasks the session runs now, replacing any earlier report.
type BackgroundTasks struct {
	Tasks []BackgroundTask
}

func (BackgroundTasks) isEvent() {}

// TaskStarted reports that the session started a task: its task id, the tool call that started it, its
// description, its task type and the subagent type it runs. TaskType and SubagentType are the values the
// wire gives, and any field the message omits is empty.
type TaskStarted struct {
	TaskID       string
	ToolUseID    string
	Description  string
	TaskType     string
	SubagentType string
}

func (TaskStarted) isEvent() {}

// TaskProgress reports a task's current work: its task id, tool call, description and subagent type, the
// last tool it ran and its summary. Any field the message omits is empty.
type TaskProgress struct {
	TaskID       string
	ToolUseID    string
	Description  string
	SubagentType string
	LastTool     string
	Summary      string
}

func (TaskProgress) isEvent() {}

// TaskEnded reports that a task reached a terminal state: its task id, the tool call that started it, the
// status the wire gives and its summary. Any field the message omits is empty.
type TaskEnded struct {
	TaskID    string
	ToolUseID string
	Status    string
	Summary   string
}

func (TaskEnded) isEvent() {}

// LifecycleState names the state a queued prompt reports.
type LifecycleState string

// The states a queued prompt reports.
const (
	LifecycleQueued    LifecycleState = "queued"
	LifecycleStarted   LifecycleState = "started"
	LifecycleCompleted LifecycleState = "completed"
	LifecycleCancelled LifecycleState = "cancelled"
	LifecycleDiscarded LifecycleState = "discarded"
)

// Lifecycle reports the state a queued prompt reached: CommandUUID is the prompt's uuid, which is the write id the
// session sent it under, and State is the state the wire gives. A canceled or discarded prompt counts as answered.
type Lifecycle struct {
	CommandUUID string         `json:"commandUuid"`
	State       LifecycleState `json:"state"`
	// A bridge advertises this on each start so a reconnect can distinguish older holders.
	TargetedInterrupt bool `json:"targetedInterrupt,omitempty"`
}

func (Lifecycle) isEvent() {}

// TurnEnded reports that a turn finished: its result subtype, whether it failed, the terminal reason
// claude gave, the result text of a successful turn, the structured return of a successful turn (nil
// when the turn gave none), the kind of origin that ended it and the uuids of the user messages the
// turn answered, in the order the result line lists them (nil when it lists none). Error is the error
// text of a turn that ended in error: the result text of a successful turn that is_error, or the errors
// the result lists joined with "; " for an error result, and empty for a turn that did not end in error.
// Unanswered is how many prompts the session had sent, or owed, that no turn had answered once this turn's
// answers were counted, as the session's reader counted them when it read the turn's end; claude runs
// those prompts as the turns that follow. It is 0 for a replayed turn end, which answers nothing the
// session sent.
type TurnEnded struct {
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"isError"`
	TerminalReason   string          `json:"terminalReason"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structuredOutput"`
	Origin           string          `json:"origin"`
	Answered         []string        `json:"answered"`
	Error            string          `json:"error"`
	Unanswered       int             `json:"unanswered"`
}

func (TurnEnded) isEvent() {}

// Unknown reports a line the translator could not decode or that does not fit the declared
// messages. Line is a copy of the line and Err says why it was not translated.
type Unknown struct {
	Line []byte
	Err  error
}

func (Unknown) isEvent() {}

// Exited reports that the session process ended: its exit error, the error that ended its output
// stream, and the stderr it wrote.
type Exited struct {
	ExitErr   error
	StreamErr error
	Stderr    string
}

func (Exited) isEvent() {}

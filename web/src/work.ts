import type { BackgroundTask, BlockingCall } from "./gen/orrery/v1/orrery_pb";
import { isShell, toolName, toolSummary } from "./shell";

export interface WorkConversation {
  session: string;
  pane: boolean;
  background: BackgroundTask[];
  // blocking is the main-conversation call the session noticed as long and that is still open, unset when none is.
  blocking?: BlockingCall;
}

// ActivityLine is one line of a conversation's activity: a sub-agent, a shell left running, or the main conversation's call
// that blocks it, with who runs it (a call's who is its tool), what it is for, what it is doing, and when it started. key is
// the BackgroundTask id, and "call:" and the tool use id for a call; started is unix seconds. mono says what it is for is
// machine text, as a shell's command is, and a call's is when its tool is Bash. toolUseId is the tool use that started it,
// or "" when the line has none.
export interface ActivityLine {
  key: string;
  type: "agent" | "shell" | "call";
  who: string;
  what: string;
  doing: string;
  started: number;
  mono: boolean;
  toolUseId: string;
}

// activityOf is the activity lines of a conversation: one per background task that is running, the agents first, then the
// shells, each kind in the order its tasks started, and last the call that blocks the conversation, while it does. A pane's
// tasks are its lines as a headless conversation's are; a null conversation has none.
export function activityOf(conversation: WorkConversation | null): ActivityLine[] {
  if (conversation === null) {
    return [];
  }
  const of = (type: "agent" | "shell") =>
    startedOrder(running(conversation.background, type)).map((task) => activityLineOf(task, type));
  const blocking = conversation.blocking === undefined ? [] : [callLineOf(conversation.blocking)];
  return [...of("agent"), ...of("shell"), ...blocking];
}

// callLineOf is the activity line of the call that blocks a conversation: who is its tool, what is its label, which is
// machine text when the tool is Bash, and its clock runs from when the call opened.
function callLineOf(call: BlockingCall): ActivityLine {
  return {
    key: `call:${call.toolUseId}`,
    type: "call",
    who: toolName(call.tool),
    what: toolSummary(call.tool, call.label, "preview"),
    doing: "",
    started: Number(call.start),
    mono: isShell(call.tool),
    toolUseId: call.toolUseId,
  };
}

// activityLineOf is the activity line of one running task. An agent is who its sub-agent type names, or agent when it names
// none; a shell is who shell, with its command as machine text.
function activityLineOf(task: BackgroundTask, type: "agent" | "shell"): ActivityLine {
  return {
    key: task.id,
    type,
    who: type === "agent" ? task.subagentType || "agent" : type,
    what: task.description,
    doing: task.activity,
    started: Number(task.started),
    mono: type === "shell",
    toolUseId: task.toolUseId,
  };
}

// startedOrder is the tasks in the order they started, the earliest first. Tasks that started together keep their
// order.
function startedOrder(tasks: BackgroundTask[]): BackgroundTask[] {
  return [...tasks].sort((a, b) => Number(a.started) - Number(b.started));
}

// The tasks of a kind that are running.
function running(background: BackgroundTask[], type: string): BackgroundTask[] {
  return background.filter((task) => task.type === type && task.status === "running");
}

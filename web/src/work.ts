import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import type { BackgroundTask } from "./gen/orrery/v1/orrery_pb";
import { contractSlug } from "./contracts";
import { stepOfRecords, stepWords } from "./designwords";
import type { EpicsView } from "./epics";

export interface WorkConversation {
  session: string;
  pane: boolean;
  background: BackgroundTask[];
}

// WorkLinkItem is one thing a conversation's work links to: a design, an epic or a contract, with its tree key, its id and
// its name.
export interface WorkLinkItem {
  kind: "design" | "epic" | "contract";
  key: string;  // design:<id>, epic:<id> or contract:<id>
  id: string;
  name: string;  // a design's title, an epic's or a contract's slug
}

// workLinksOf is the work links of a session: first each design whose conversation is the session and which is not of
// one, by when it was created, then each epic the session steers and each proposed contract of the session that no such
// design holds, in the order the epics list gives them and then the contracts in the order they come. An empty session
// has none.
export function workLinksOf(
  session: string,
  designs: readonly Design[],
  epics: EpicsView,
  contracts: readonly Contract[],
): WorkLinkItem[] {
  if (session === "") {
    return [];
  }
  const own = designs
    .filter((design) => design.conversation === session && !design.ofOne)
    .sort((left, right) => Number(left.created - right.created) || left.id.localeCompare(right.id));
  // held is whether a design of the session holds the thing with this id, as one of its contracts' id or epic.
  const held = (id: string): boolean =>
    own.some((design) => design.contracts.some((contract) => contract.id === id || contract.epic === id));
  const designLinks = own.map(
    (design): WorkLinkItem => ({ kind: "design", key: `design:${design.id}`, id: design.id, name: design.title }),
  );
  const steered = [...epics.blocks.map((block) => block.epic), ...epics.justEnded, ...epics.endedEarlier];
  const epicLinks = steered
    .filter((item) => epics.listed.get(item.id)?.steering === session && !held(item.id))
    .map((item): WorkLinkItem => ({ kind: "epic", key: item.key, id: item.id, name: item.slug }));
  const contractLinks = contracts
    .filter((contract) => contract.state === "proposed" && contract.conversation === session && !held(contract.id))
    .map(
      (contract): WorkLinkItem => ({
        kind: "contract",
        key: `contract:${contract.id}`,
        id: contract.id,
        name: contractSlug(contract.id),
      }),
    );
  return [...designLinks, ...epicLinks, ...contractLinks];
}

// ActivityLine is one line of a conversation's activity (round 8, D1; section 4): a step of one of its designs' stages (a
// research scout, a reproduction, a pass of the steelman), a sub-agent, or a shell left running, with who runs it, what it
// is for, what it is doing, and when it started. key is the BackgroundTask id, which is the step's id for a step; started is
// unix seconds. mono says what it is for is machine text, as a shell's command is. design is the id of the design a step
// runs for, and toolUseId the tool use that started an agent or a shell; each is "" when the line has none.
export interface ActivityLine {
  key: string;
  type: "step" | "agent" | "shell";
  who: string;
  what: string;
  doing: string;
  started: number;
  mono: boolean;
  design: string;
  toolUseId: string;
}

// The background task type of a step of a design's stage, as serve reports it.
const stepType = "step";

// activityOf is the activity lines of a conversation: one per background task that is running, the steps of its designs'
// stages first, then the agents, then the shells, each kind in the order its tasks started. A step goes by its kind's word,
// read from its design's record among records when that holds the step, and else from the words serve gives it. A pane
// and a null conversation have none.
export function activityOf(
  conversation: WorkConversation | null,
  records: ReadonlyMap<string, { get: DesignsGetResponse | null }> = new Map(),
): ActivityLine[] {
  if (conversation === null || conversation.pane) {
    return [];
  }
  const of = (type: ActivityLine["type"]) =>
    startedOrder(running(conversation.background, type)).map((task) => activityLineOf(task, type, records));
  return [...of("step"), ...of("agent"), ...of("shell")];
}

// activityLineOf is the activity line of one running task. A step is who its kind's word names, scout or steelman, with
// what its record says it looks into; with no record held, a pass reads from the words serve gives it ("discovery · …") and
// any other step as a scout. An agent is who its sub-agent type names, or agent when it names none; a shell is who shell,
// with its command as machine text.
function activityLineOf(
  task: BackgroundTask,
  type: ActivityLine["type"],
  records: ReadonlyMap<string, { get: DesignsGetResponse | null }>,
): ActivityLine {
  const line: ActivityLine = {
    key: task.id,
    type,
    who: type === "agent" ? task.subagentType || "agent" : type,
    what: task.description,
    doing: task.activity,
    started: Number(task.started),
    mono: type === "shell",
    design: task.design?.design ?? "",
    toolUseId: type === stepType ? "" : task.toolUseId,
  };
  if (type !== stepType) {
    return line;
  }
  const held = stepOfRecords(records, task.id);
  if (held !== null) {
    return { ...line, ...stepWords(held.step.kind, held.step.subject) };
  }
  const pass = /^(discovery|closure) · /.test(task.description);
  return { ...line, who: pass ? "steelman" : "scout" };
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

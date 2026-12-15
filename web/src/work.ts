import { isShell, toolName, toolSummary } from "./shell";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import type { BackgroundTask, BlockingCall } from "./gen/orrery/v1/orrery_pb";
import { contractSlug } from "./contracts";
import { designName } from "./convorow";
import { stepOfRecords, stepWords } from "./designrows";
import { type MarkDetail, markDetailOf } from "./epicrow";
import type { EpicItem, EpicsView } from "./epics";
import { type ContractTone, designDots, type DotTone } from "./heldhead";
import { standIn } from "./tree";

export interface WorkConversation {
  session: string;
  pane: boolean;
  background: BackgroundTask[];
  // blocking is the main-conversation call the session noticed as long and that is still open, unset when none is.
  blocking?: BlockingCall;
}

// WorkFace is the face a work link draws before its name (round 8, D9): a design's dots, one per contract in its tone (its
// mark while it has none); an epic's rim, from the detail its row's mark reads; a contract's doc, in its state's tone.
export type WorkFace =
  | { kind: "design"; dots: DotTone[] }
  | { kind: "epic"; mark: MarkDetail }
  | { kind: "contract"; tone: ContractTone };

// WorkLinkItem is one thing a conversation's work links to: a design, an epic or a contract, with its tree key, its id, its
// name, its face, and the keys of what it holds (a design's contracts and epics), whose sheet lights its link.
export interface WorkLinkItem {
  kind: "design" | "epic" | "contract";
  key: string;  // design:<id>, epic:<id> or contract:<id>
  id: string;
  name: string;  // a design's short name, an epic's or a contract's slug
  face: WorkFace;
  kids: string[];
}

// epicMarkOf is the mark an epic's link draws, read as its row's mark reads it: its detail while it is live, and, once it
// has ended, the mark of how it ended.
function epicMarkOf(item: EpicItem, epics: EpicsView): MarkDetail {
  const detail = epics.details.get(item.id);
  const listed = epics.listed.get(item.id);
  if (listed === undefined || listed.live) {
    return markDetailOf(detail);
  }
  return markDetailOf(detail, listed.outcome === "released" ? "shipped" : "ended_short");
}

// contractFaceTone is the tone a contract's doc takes in its link: attention while proposed, ok once accepted, and at ink 4
// once set aside.
function contractFaceTone(contract: Contract): ContractTone {
  return contract.state === "accepted" ? "ok" : contract.state === "set_aside" ? "aside" : "attention";
}

// workLinksOf is the work links of a session: first each design whose conversation is the session, by when it was created,
// then each epic the session steers and each proposed contract of the session that no such design holds, in the order the
// epics list gives them and then the contracts in the order they come. Only the stand-in design the server makes for a
// contract proposed with no design is left out, so its contract or epic is linked on its own; a real design with one
// contract is linked as a design. A design is named by its short name and faced by its dots. An empty session has none.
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
    .filter((design) => design.conversation === session && !standIn(design))
    .sort((left, right) => Number(left.created - right.created) || left.id.localeCompare(right.id));
  // held is whether a design of the session holds the thing with this id, as one of its contracts' id or epic.
  const held = (id: string): boolean =>
    own.some((design) => design.contracts.some((contract) => contract.id === id || contract.epic === id));
  const designLinks = own.map(
    (design): WorkLinkItem => ({
      kind: "design",
      key: `design:${design.id}`,
      id: design.id,
      name: designName(design.id),
      face: { kind: "design", dots: designDots(design) },
      kids: design.contracts.flatMap((contract) => [
        `contract:${contract.id}`,
        ...(contract.epic === "" ? [] : [`epic:${contract.epic}`]),
      ]),
    }),
  );
  const steered = [...epics.blocks.map((block) => block.epic), ...epics.justEnded, ...epics.endedEarlier];
  const epicLinks = steered
    .filter((item) => epics.listed.get(item.id)?.steering === session && !held(item.id))
    .map(
      (item): WorkLinkItem => ({
        kind: "epic",
        key: item.key,
        id: item.id,
        name: item.slug,
        face: { kind: "epic", mark: epicMarkOf(item, epics) },
        kids: [],
      }),
    );
  const contractLinks = contracts
    .filter((contract) => contract.state === "proposed" && contract.conversation === session && !held(contract.id))
    .map(
      (contract): WorkLinkItem => ({
        kind: "contract",
        key: `contract:${contract.id}`,
        id: contract.id,
        name: contractSlug(contract.id),
        face: { kind: "contract", tone: contractFaceTone(contract) },
        kids: [],
      }),
    );
  return [...designLinks, ...epicLinks, ...contractLinks];
}

// ActivityLine is one line of a conversation's activity (round 8, D1; section 4): a step of one of its designs' stages (a
// research scout, a reproduction, a pass of the steelman), a sub-agent, a shell left running, or the main conversation's
// call that blocks it, with who runs it (a call's who is its tool), what it is for, what it is doing, and when it started.
// key is the BackgroundTask id, which is the step's id for a step, and "call:" and the tool use id for a call; started is
// unix seconds. mono says what it is for is machine text, as a shell's command is, and a call's is when its tool is Bash.
// design is the id of the design a step runs for, and toolUseId the tool use that started an agent or a shell, or a
// call; each is "" when the line has none.
export interface ActivityLine {
  key: string;
  type: "step" | "agent" | "shell" | "call";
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
// stages first, then the agents, then the shells, each kind in the order its tasks started, and last the call that blocks
// the conversation, while it does. A step goes by its kind's word, read from its design's record among records when that
// holds the step, and else from the words serve gives it. A pane's tasks are its lines as a headless conversation's are;
// a null conversation has none.
export function activityOf(
  conversation: WorkConversation | null,
  records: ReadonlyMap<string, { get: DesignsGetResponse | null }> = new Map(),
): ActivityLine[] {
  if (conversation === null) {
    return [];
  }
  const of = (type: Exclude<ActivityLine["type"], "call">) =>
    startedOrder(running(conversation.background, type)).map((task) => activityLineOf(task, type, records));
  const blocking = conversation.blocking === undefined ? [] : [callLineOf(conversation.blocking)];
  return [...of("step"), ...of("agent"), ...of("shell"), ...blocking];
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
    design: "",
    toolUseId: call.toolUseId,
  };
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
    return { ...line, ...stepWords(held.step, held.design) };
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

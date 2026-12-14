import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignContract, DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import type { Epic, EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { recordQuestionsOf, shippedPhase } from "./designrows";
import { deliveryStage } from "./designwords";
import { blockOf, type EpicBlock, repositoryName } from "./epics";
import type { HostSight } from "./hostreach";
import { epicNeeds } from "./needs";
import { type Row, waitsOnYou } from "./rows";

// EpicNode is a listed epic hung under its conversation with its running steps (block.steps, at most four, block.more
// for the rest, block.tail) and, when Contracts.List holds a contract of the same id, that contract. sight is each listed
// host's entry, which the epic's row reads for its host and its steps' hosts; absent reads every host as live.
export interface EpicNode { kind: "epic"; key: string /* `epic:${id}` */; block: EpicBlock; listed: Epic; contract: Contract | null; sight?: HostSight }
// ContractItem is a contract hung under its conversation: proposed, or accepted while no listed epic has its id.
export interface ContractItem { kind: "contract"; key: string /* `contract:${id}` */; contract: Contract }
export type Hung = EpicNode | ContractItem;
// DesignNode is a design hung under its conversation, keyed `design:${id}`. hung is the design's children in its
// contracts' position order, those of each contract whose epic shipped after the rest (a released epic is quiet at the
// foot), and they are the same Hung objects the conversation's hung holds. record is the design's record from Designs.Get,
// when the app holds it.
export interface DesignNode {
  kind: "design";
  key: string /* `design:${id}` */;
  design: Design;
  hung: Hung[];
  record?: DesignsGetResponse;
}

export interface Convo {
  key: string;        // row.key; a thing with no drawn conversation is its own row, keyed by the thing's key
  row: Row | null;    // null for a thing drawn as its own row, with no conversation drawn above it
  hung: Hung[];       // in the tree: its live epics (Epics.List order), then its contracts (Contracts.List order);
                      // behind the ended line: its ended epics
  folded: Hung[];     // in the tree: its ended epics, newest first, drawn under its row only while its fold is open;
                      // behind the ended line: none
  // designs: the designs hung under this conversation. Absent reads as none. convo.hung still holds every thing: things in
  // no design first, then each design's children in design order.
  designs?: DesignNode[];
}

export interface Project {
  key: string;        // `${host}|${dir}`; `repo:${repository}` for a card named by a repository name; "nodir"
  dir: string;        // the absolute project directory ("" for repo: and nodir cards)
  name: string;       // last path element ("~" for the home itself); repositoryName(repository); "No directory"
  path: string;       // the shown path: the whole directory with home as ~ (e.g. "~/code/lighthouse"); "" for repo:/nodir
  host: string;       // the host the rows run on, the serving host included; "" for repo: and nodir cards
  convos: Convo[];    // in the tree: conversations newest started first, then stand-ins oldest made first
  ended: Convo[];     // behind the project's ended line, newest ended first
}

export type View = "inbox" | "archived";
export interface TreeInput {
  rows: readonly Row[];
  epics: readonly Epic[];                         // Epics.List, archived ones included
  details: ReadonlyMap<string, EpicsGetResponse>; // Epics.Get answers by id
  contracts: readonly Contract[];                 // Contracts.List
  designs?: readonly Design[];                    // the designs; absent reads as none
  records?: ReadonlyMap<string, DesignsGetResponse>; // each design's record the app holds, by its id; absent holds none
  host: string;                                   // the serving host, "" when unknown
  sight?: HostSight;                              // each listed host's entry; absent reads every host as live
  view: View;
}

// The inbox and its rail share the same conversation rows. Build from the rows
// themselves so orphaned work cannot create a project, badge or cursor stop.
export function conversationTree(input: TreeInput): Project[] {
  return buildTree({ ...input, epics: [], contracts: [], designs: [] });
}

const homeParents = ["home", "Users"];
const worktreeSuffixes = [".worktrees", "-worktrees"];
const noDirectoryKey = "nodir";
const noDirectoryName = "No directory";

type Place = ReturnType<typeof projectOf>;

const noDirectoryPlace: Place = { key: noDirectoryKey, dir: "", name: noDirectoryName, path: "", host: "" };

// projectOf places a directory: its project key, absolute directory, name and shown path, and the host it runs on,
// the serving host's included. The key blanks the serving host, so a serving-host directory keeps its `|<dir>` key. A
// `<repo>.worktrees/<x>` or `<repo>-worktrees/<x>` pair folds to `<repo>`, and home is shown as ~ under /home/<user> or
// /Users/<user>.
export function projectOf(dir: string, host: string, serving: string): { key: string; dir: string; name: string; path: string; host: string } {
  const parts = dir.split("/").filter((part) => part !== "");
  const homed = parts.length >= 2 && homeParents.includes(parts[0]);
  const head = homed ? parts.slice(0, 2) : [];
  const folders = foldWorktrees(homed ? parts.slice(2) : parts);
  const absolute = `/${[...head, ...folders].join("/")}`;
  const keyHost = host === serving ? "" : host;
  const path = homed ? (folders.length === 0 ? "~" : `~/${folders.join("/")}`) : absolute;
  const name = folders.length === 0 ? (homed ? "~" : "/") : folders[folders.length - 1];
  return { key: `${keyHost}|${absolute}`, dir: absolute, name, path, host };
}

// foldWorktrees replaces each `<repo>.worktrees/<x>` pair with `<repo>`. A worktree segment with no name after it stays.
function foldWorktrees(parts: string[]): string[] {
  const folders: string[] = [];
  for (let index = 0; index < parts.length; index++) {
    const repo = index + 1 < parts.length ? repoOf(parts[index]) : null;
    if (repo !== null) {
      folders.push(repo);
      index++;
    } else {
      folders.push(parts[index]);
    }
  }
  return folders;
}

function repoOf(name: string): string | null {
  for (const suffix of worktreeSuffixes) {
    if (name.endsWith(suffix) && name.length > suffix.length) {
      return name.slice(0, -suffix.length);
    }
  }
  return null;
}

// A thing in the view before it is grouped: the conversation row it hangs under, or null when it is its own row; the
// project it sits in; whether its epic has ended; and the thing itself.
interface Item { row: Row | null; place: Place; ended: boolean; hung: Hung }

// A design placed in a view: the drawn conversation it hangs under, or null when it is a conversation of its own, and the
// items it takes, in position order.
interface DesignPlace { design: Design; row: Row | null; children: Item[] }

// idOf is the id of a hung thing: its epic's, or its contract's.
function idOf(hung: Hung): string {
  return hung.kind === "epic" ? hung.listed.id : hung.contract.id;
}

// standIn reports whether design is the stand-in the server makes for a contract proposed with no design: a design of one
// whose id is its one contract's own. A real design with one contract is a design like any other, and is drawn (round 8).
export function standIn(design: Design): boolean {
  return design.ofOne && design.contracts.length === 1 && design.contracts[0].id === design.id;
}

// byCreated orders designs by when they were created, then by id.
function byCreated(left: Design, right: Design): number {
  return Number(left.created - right.created) || left.id.localeCompare(right.id);
}

// byPosition orders a design's contracts by their place in its start order.
function byPosition(left: DesignContract, right: DesignContract): number {
  return Number(left.position - right.position);
}

// designChildren are the unclaimed items a design takes: each whose id is a contract's id or its non-empty epic, in the
// order of the contracts' positions, with the things of each contract whose epic shipped after the rest, so a released epic
// is quiet at the foot of its design.
function designChildren(design: Design, items: readonly Item[], claimed: ReadonlySet<Item>): Item[] {
  const children: Item[] = [];
  const shipped: Item[] = [];
  for (const contract of [...design.contracts].sort(byPosition)) {
    const into = shippedPhase(contract.epicPhase) ? shipped : children;
    for (const id of [contract.id, contract.epic]) {
      for (const item of items) {
        const taken = children.includes(item) || shipped.includes(item);
        if (id !== "" && idOf(item.hung) === id && !claimed.has(item) && !taken) {
          into.push(item);
        }
      }
    }
  }
  return [...children, ...shipped];
}

// inStartOrder is what a design's node holds in its contracts' start order, a shipped epic in its own place, as the list of
// a conversation's designs reads them (round 8's designsPage). The node's own order, the tree's, puts what shipped at its
// foot. A thing no contract of the design names, which the node never holds, would go last.
export function inStartOrder(node: DesignNode): Hung[] {
  const at = (hung: Hung): number => {
    const id = idOf(hung);
    const contract = node.design.contracts.find((listed) => listed.id === id || (listed.epic !== "" && listed.epic === id));
    return contract === undefined ? Number.MAX_SAFE_INTEGER : Number(contract.position);
  };
  return [...node.hung].sort((left, right) => at(left) - at(right));
}

// placeOf is the project a thing sits in: the project of its absolute path at the serving host, or else a card named by
// its repository.
function placeOf(path: string, repository: string, serving: string): Place {
  if (path.startsWith("/")) {
    return projectOf(path, serving, serving);
  }
  return { key: `repo:${repository}`, dir: "", name: repositoryName(repository), path: "", host: "" };
}

// buildTree places what the view draws: each drawn conversation's row with the epics and contracts that hang under it,
// each thing with no drawn conversation as a row of its own, and the ended lines; then it groups them into projects and
// orders them. Nothing moves for a state change: only starting, ending, archiving and unarchiving place a row.
export function buildTree(input: TreeInput): Project[] {
  const inbox = input.view === "inbox";
  const serving = input.host;
  const rowByConvo = new Map<string, Row>();
  for (const row of input.rows) {
    if (row.archiveId !== "") {
      rowByConvo.set(row.archiveId, row);
    }
  }
  const listedIds = new Set(input.epics.map((epic) => epic.id));
  const shown = input.contracts.filter(
    (contract) => contract.state === "proposed" || (contract.state === "accepted" && !listedIds.has(contract.id)),
  );
  // drawnRow is the conversation a thing hangs under in this view: listed and not archived in the inbox, listed and
  // archived in the Archived view. A conversation the view does not draw holds nothing.
  const drawnRow = (conversation: Row | undefined): Row | undefined =>
    conversation !== undefined && (inbox ? !conversation.archived : conversation.archived) ? conversation : undefined;

  // Each epic in Epics.List order, with the proposed contract of its id when there is one, drawn as the epic; then each
  // contract that is not drawn that way, in Contracts.List order. The inbox draws an epic unless it is archived; the
  // Archived view draws one that is archived, or whose conversation is. A thing with no drawn conversation is its own row.
  const items: Item[] = [];
  const attached = new Set<Contract>();
  for (const epic of input.epics) {
    const conversation = drawnRow(rowByConvo.get(epic.steering));
    const visible = inbox ? !epic.archived : epic.archived || conversation !== undefined;
    if (!visible) {
      continue;
    }
    const contract = shown.find((candidate) => candidate.state === "proposed" && candidate.id === epic.id) ?? null;
    if (contract !== null) {
      attached.add(contract);
    }
    items.push({
      row: conversation ?? null,
      place: placeOf(epic.path, epic.repository, serving),
      // An epic hung under a drawn conversation that carries a proposed contract stays in the tree: the contract's ask is
      // live work. An epic with no drawn conversation is its own row, ended once it is not live.
      ended: inbox && !epic.live && (conversation === undefined || contract === null),
      hung: {
        kind: "epic",
        key: `epic:${epic.id}`,
        block: blockOf(epic, input.details.get(epic.id)),
        listed: epic,
        contract,
        sight: input.sight,
      },
    });
  }
  for (const contract of shown) {
    if (attached.has(contract)) {
      continue;
    }
    const conversation = drawnRow(rowByConvo.get(contract.conversation));
    // The Archived view draws a contract only under an archived conversation.
    if (conversation === undefined && !inbox) {
      continue;
    }
    items.push({
      row: conversation ?? null,
      place: placeOf(contract.repository, contract.repository, serving),
      ended: false,
      hung: { kind: "contract", key: `contract:${contract.id}`, contract },
    });
  }

  // A design that is not a stand-in is placed where its conversation is drawn: under that row, or in the inbox as a
  // conversation of its own when no drawn conversation works it but a thing it holds is drawn, or its record holds questions
  // open, since it still waits on the owner, an archived conversation's design among them. Its children are the items its
  // contracts name, by id or by epic, in position order. A thing one design takes is no other design's child. The Archived
  // view leaves out a design with no drawn conversation, so its things stay as they are, ungrouped.
  const records = input.records ?? new Map<string, DesignsGetResponse>();
  const claimed = new Set<Item>();
  const placed: DesignPlace[] = [];
  for (const design of (input.designs ?? []).filter((candidate) => !standIn(candidate)).sort(byCreated)) {
    const conversation = drawnRow(rowByConvo.get(design.conversation));
    const children = designChildren(design, items, claimed);
    const asks = designHasQuestion(design, records.get(design.id));
    if (conversation === undefined && (!inbox || (children.length === 0 && !asks))) {
      continue;
    }
    for (const child of children) {
      claimed.add(child);
    }
    placed.push({ design, row: conversation ?? null, children });
  }
  const nodeOf = (place: DesignPlace): DesignNode => ({
    kind: "design",
    key: `design:${place.design.id}`,
    design: place.design,
    hung: place.children.map((child) => child.hung),
    record: records.get(place.design.id),
  });

  const anchoredTo = (row: Row): Item[] => items.filter((item) => item.row === row && !claimed.has(item));

  const projects = new Map<string, Project>();
  const projectAt = (place: Place): Project => {
    const existing = projects.get(place.key);
    if (existing !== undefined) {
      return existing;
    }
    const project: Project = { ...place, convos: [], ended: [] };
    projects.set(place.key, project);
    return project;
  };
  const placeOfRow = (row: Row): Place => (row.project === "" ? noDirectoryPlace : projectOf(row.project, row.host, serving));

  const drawn = new Set<Row>(input.rows.filter((row) => (inbox ? !row.archived : row.archived)));
  for (const item of items) {
    if (item.row !== null) {
      drawn.add(item.row);
    }
  }
  // A drawn conversation is placed by serve's fields: the Archived view draws each one it holds in the tree; the inbox
  // draws one that serve reports ended behind its project's ended line, with everything hung under it, and any other in
  // the tree, with its ended epics folded under it, newest first, and nothing of it behind the line.
  for (const row of drawn) {
    const own = anchoredTo(row);
    const project = projectAt(placeOfRow(row));
    const nodes = placed.filter((place) => place.row === row).map(nodeOf);
    const designHung = nodes.flatMap((node) => node.hung);
    // A design's children follow the row's own things, and are never folded: an ended one stays under its design.
    const convo = (hung: Hung[], folded: Hung[]): Convo => ({
      key: row.key,
      row,
      hung: [...hung, ...designHung],
      folded,
      designs: nodes,
    });
    if (!inbox) {
      project.convos.push(convo(own.map((item) => item.hung), []));
    } else if (row.ended === true) {
      project.ended.push(convo(own.map((item) => item.hung), []));
    } else {
      const live = own.filter((item) => !item.ended).map((item) => item.hung);
      const folded = own
        .filter((item) => item.ended)
        .map((item) => item.hung)
        .sort((left, right) => changedThing(right) - changedThing(left));
      project.convos.push(convo(live, folded));
    }
  }

  // A thing with no drawn conversation is its own row, holding just that thing, in its project: in the tree, or behind
  // the ended line once it has ended.
  for (const item of items) {
    if (item.row !== null || claimed.has(item)) {
      continue;
    }
    const convo: Convo = { key: item.hung.key, row: null, hung: [item.hung], folded: [] };
    const project = projectAt(item.place);
    if (item.ended) {
      project.ended.push(convo);
    } else {
      project.convos.push(convo);
    }
  }

  // A design with no drawn conversation is a conversation of its own, holding its children, in the project of the first of
  // them; a design with none, which is placed because it waits, is in its conversation's project when the list holds that
  // conversation, and in No directory otherwise. It is behind the ended line only when it has children and every one has
  // ended.
  for (const place of placed) {
    if (place.row !== null) {
      continue;
    }
    const node = nodeOf(place);
    const convo: Convo = { key: node.key, row: null, hung: node.hung, folded: [], designs: [node] };
    const [first] = place.children;
    const listed = rowByConvo.get(place.design.conversation);
    const project = projectAt(first?.place ?? (listed === undefined ? noDirectoryPlace : placeOfRow(listed)));
    if (place.children.length > 0 && place.children.every((child) => child.ended)) {
      project.ended.push(convo);
    } else {
      project.convos.push(convo);
    }
  }

  for (const project of projects.values()) {
    project.convos.sort(byStarted);
    project.ended.sort(byEndedAt);
  }
  return [...projects.values()].sort(byProjectName);
}

// compareText orders two strings by their code units.
function compareText(left: string, right: string): number {
  return left < right ? -1 : left > right ? 1 : 0;
}

// byStarted orders a project's conversations: the rows newest started first, ties by key, where a row with no start (0)
// comes after every row with one, since no start is the smallest; then the stand-ins, oldest made first, ties by key.
function byStarted(left: Convo, right: Convo): number {
  if (left.row !== null && right.row !== null) {
    return (right.row.started ?? 0) - (left.row.started ?? 0) || compareText(left.key, right.key);
  }
  if (left.row !== null || right.row !== null) {
    return left.row !== null ? -1 : 1;
  }
  return madeOf(left) - madeOf(right) || compareText(left.key, right.key);
}

// byEndedAt orders a project's ended line newest ended first, ties by key.
function byEndedAt(left: Convo, right: Convo): number {
  return endedOf(right) - endedOf(left) || compareText(left.key, right.key);
}

// byProjectName orders projects by name, lowercased, then path, host and key, with No directory last.
function byProjectName(left: Project, right: Project): number {
  return (
    Number(left.key === noDirectoryKey) - Number(right.key === noDirectoryKey) ||
    compareText(left.name.toLowerCase(), right.name.toLowerCase()) ||
    compareText(left.path, right.path) ||
    compareText(left.host, right.host) ||
    compareText(left.key, right.key)
  );
}

// madeOf is when a stand-in's first thing was made: the earliest created of its epics and contracts, and of its designs.
function madeOf(convo: Convo): number {
  const made = (convo.designs ?? []).map((node) => Number(node.design.created));
  for (const hung of convo.hung) {
    made.push(createdOf(hung));
    if (hung.kind === "epic" && hung.contract !== null) {
      made.push(Number(hung.contract.created));
    }
  }
  return Math.min(...made);
}

// createdOf is when a hung thing was created: its epic's, or its contract's.
function createdOf(hung: Hung): number {
  return Number(hung.kind === "epic" ? hung.listed.created : hung.contract.created);
}

// endedOf is when a conversation ended: its row's endedAt, or for a stand-in, the newest phaseAt of its epics.
function endedOf(convo: Convo): number {
  if (convo.row !== null) {
    return convo.row.endedAt ?? 0;
  }
  return Math.max(0, ...convo.hung.flatMap((hung) => (hung.kind === "epic" ? [Number(hung.listed.phaseAt)] : [])));
}

// waits says whether a hung thing waits on you (R4, DL27): a proposed contract, or a live, unarchived epic that raises a
// need. An epic that is not listed live never waits on its needs.
export function waits(hung: Hung): boolean {
  if (hung.kind === "contract") {
    return hung.contract.state === "proposed";
  }
  if (hung.contract?.state === "proposed") {
    return true;
  }
  const detail = hung.block.epic.detail;
  return (
    hung.listed.live &&
    !hung.listed.archived &&
    detail !== undefined &&
    epicNeeds([hung.listed], new Map([[hung.listed.id, detail]])).length > 0
  );
}

function designHasQuestion(design: Design, record: DesignsGetResponse | undefined): boolean {
  const delivery = deliveryStage(design.state);
  return delivery ? delivery.tone === "attention" : recordQuestionsOf(record).length > 0;
}

// designWaits says whether a design waits on you of itself: its record holds questions with no answer yet.
export function designWaits(node: DesignNode): boolean {
  return designHasQuestion(node.design, node.record);
}

// restingStates are the states of a row whose conversation is at rest: it is not working, and has neither failed nor
// stopped, so the owner can answer it.
const restingStates: ReadonlySet<string> = new Set(["", "done", "idle", "waiting", "interrupted", "lost"]);

// asksThroughDesign says whether a conversation's row turns to waiting because a design it works has questions open (round 8,
// section 4): its row is drawn and at rest, and is not archived, put off or ended, and one of its designs waits. The design's
// questions are asked in this conversation, so it is the conversation that waits while they are open.
export function asksThroughDesign(convo: Convo): boolean {
  const row = convo.row;
  return (
    row !== null &&
    restingStates.has(row.state) &&
    !row.archived &&
    !row.putOff &&
    row.ended !== true &&
    (convo.designs ?? []).some((node) => designWaits(node))
  );
}

// rowWaits says whether a conversation's own row waits on you: the row waits, or it turns to waiting through its design.
export function rowWaits(convo: Convo): boolean {
  return (convo.row !== null && waitsOnYou(convo.row)) || asksThroughDesign(convo);
}

// convoWaits says whether a conversation waits on you: its row waits on you, a thing hung under it waits, or, with no row,
// the design it is waits.
export function convoWaits(convo: Convo): boolean {
  return (
    rowWaits(convo) ||
    convo.hung.some((hung) => waits(hung)) ||
    (convo.row === null && (convo.designs ?? []).some((node) => designWaits(node)))
  );
}

// changedOf is when a conversation last changed: its row's, or for a row-less one the newest of its hung things', or, for a
// design that holds none, when the design was created.
export function changedOf(convo: Convo): number {
  if (convo.row !== null) {
    return convo.row.changed;
  }
  return Math.max(
    ...convo.hung.map((hung) => changedThing(hung)),
    ...(convo.hung.length > 0 ? [] : (convo.designs ?? []).map((node) => Number(node.design.created))),
  );
}

// changedThing is when a hung thing last changed: its epic's listed change, or its contract's.
function changedThing(hung: Hung): number {
  return Number(hung.kind === "epic" ? hung.listed.changed : hung.contract.changed);
}

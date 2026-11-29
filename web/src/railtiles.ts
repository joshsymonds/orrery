import { designName, type RunItem } from "./convorow";
import { designAsks, orderWaitOf, runningStepsOf } from "./designrows";
import { epicRowWords, hungName, type MarkDetail, nodeMarkDetail, unreachedMark } from "./epicrow";
import type { Row } from "./rows";
import { changedOf, countsOf, freshConvos, projectWaiting, waitOrder } from "./treefilter";
import type { Convo, DesignNode, Hung, Project } from "./tree";

// RailTileModel is one project's tile on the collapsed inbox's rail: its key, its whole name, its waiting count, its
// dots, whether it is quiet, whether it holds the open page, and its title.
export interface RailTileModel {
  key: string;     // the project key
  name: string;    // the project's whole name, set sideways on the tile
  n: number;       // projectWaiting(project)
  live: boolean;   // a conversation in the tree is working, or an epic hung in the tree has running steps
  fresh: boolean;  // countsOf([project]).fresh > 0
  quiet: boolean;  // nothing waits on you and nothing is new: n is 0 and fresh is false
  cur: boolean;    // the project holds the open page
  title: string;   // "<name>" or "<name>: <n> wait on you" ("waits" when n is 1)
  lineage?: LineageConvo[]; // railLineage of the project; absent reads as none
}

// RailRunning is what runs for the conversation whose stream the app holds: the conversation's key and its running things,
// its sub-agents and shells, which the rail's tab marks while that conversation holds the open thing.
export interface RailRunning {
  convo: string;
  items: readonly RunItem[];
}

// railTiles is a tile per project, in the tree's order. open is the open page's item key or project key, "" for none.
// thing is the open thing's tree key, "" for none, which the lineage marks as open: a design, an epic, a contract or a
// running thing. running is what runs for the conversation the app holds, which its tab marks.
export function railTiles(
  projects: readonly Project[],
  open: string,
  thing = "",
  running: RailRunning | null = null,
): RailTileModel[] {
  return projects.map((project) => {
    const n = projectWaiting(project);
    const fresh = countsOf([project]).fresh > 0;
    return {
      key: project.key,
      name: project.name,
      n,
      live: project.convos.some(isLive),
      fresh,
      quiet: n === 0 && !fresh,
      cur: holds(project, open),
      title: n === 0 ? project.name : `${project.name}: ${n} ${n === 1 ? "waits" : "wait"} on you`,
      lineage: railLineage(project, thing, running),
    };
  });
}

// LineageMark is one thing the rail's lineage marks under a design: an epic or a contract, keyed by its tree key, with its
// name, whether it is the open thing, and, for an epic, the detail its rim reads and whether it has ended.
export interface LineageMark {
  key: string;    // the thing's tree key, epic:<id> or contract:<id>
  kind: "epic" | "contract";
  name: string;
  open: boolean;  // the thing is the open thing
  detail: MarkDetail | null; // an epic's mark, as its tree row's mark reads it; null for a contract, and for an epic with
                             // no detail, which draws the planned ring
  ended: boolean; // an epic that has ended, whose mark is quiet
}

// LineageRun is a running thing on the rail's tab: a conversation's sub-agent or shell, or a design's running step, keyed
// running:<id>, with who it is, what it is for, whether it is quiet, and whether it is the open thing.
export interface LineageRun {
  key: string;
  who: string;
  what: string;
  quiet: boolean;
  open: boolean;
}

// LineageDesign is one design on the rail's lineage: its tree key, its name, whether it is the open thing, its running
// steps while its conversation is the tab (none otherwise), and the things it marks.
export interface LineageDesign {
  key: string;    // design:<id>
  name: string;
  open: boolean;  // the design is the open thing
  steps: LineageRun[];
  marks: LineageMark[];
}

// LineageConvo is one conversation on the rail's lineage: its key, whether it has a row of its own, whose mark opens it,
// whether it holds the open thing and so is the tab, what runs for it while it is the tab (none otherwise), the marks of the
// open epic or contract it steers in no design (own, empty otherwise), and the designs it works, each with its marks.
export interface LineageConvo {
  key: string;    // the Convo's key
  row: boolean;   // the conversation has a row, which its mark opens
  held: boolean;  // the conversation whose design, mark or running thing is open, or which steers the open designless thing
  running: LineageRun[];
  own: LineageMark[];
  designs: LineageDesign[];
}

// railLineage is the rail's lineage of a project: its conversations in the tree's order that work a design or hold the
// open thing, each with the designs it works and the marks of each design, with open the open thing's tree key ("" for
// none). An epic or contract steered in no design is on the lineage only as the open thing, as its conversation's own mark.
// The conversation that holds the open thing is the tab, and it marks what runs: its own running things from running, when
// that names it, and each of its designs' running steps.
export function railLineage(project: Project, open: string, running: RailRunning | null = null): LineageConvo[] {
  return project.convos
    .map((convo) => lineageConvo(convo, open, running?.convo === convo.key ? running.items : []))
    .filter((convo): convo is LineageConvo => convo !== null);
}

// lineageConvo is a conversation's lineage at open, or null when it works no design, steers no open designless thing, holds
// no open running thing and does not hold the list of its designs. items is what runs for it, when the app holds its stream.
// open is designs:<convo key> while that list is held, and the conversation is then held, its mark the neck, with no mark
// of its own open (round 8, subject-many-open).
function lineageConvo(convo: Convo, open: string, items: readonly RunItem[]): LineageConvo | null {
  const designs = convo.designs ?? [];
  const designed = new Set(designs.flatMap((node) => node.hung.map((hung) => hung.key)));
  const own = [...convo.hung, ...convo.folded]
    .filter((hung) => hung.key === open && !designed.has(hung.key))
    .map((hung) => lineageMark(hung, open));
  const holdsRun = items.some((item) => item.key === open);
  const holdsList = open === `designs:${convo.key}`;
  const holdsDesign = designs.some(
    (node) =>
      node.key === open ||
      node.hung.some((hung) => hung.key === open) ||
      runningStepsOf(node.design.id, node.record).some((step) => step.key === open),
  );
  if (designs.length === 0 && own.length === 0 && !holdsRun && !holdsList) {
    return null;
  }
  const held = own.length > 0 || holdsDesign || holdsRun || holdsList;
  const run = (item: RunItem): LineageRun => ({
    key: item.key,
    who: item.who,
    what: item.what,
    quiet: item.quiet,
    open: item.key === open,
  });
  return {
    key: convo.key,
    row: convo.row !== null,
    held,
    running: held ? items.map(run) : [],
    own,
    designs: designs.map((node) => ({
      key: node.key,
      name: node.design.title,
      open: node.key === open,
      steps: held
        ? runningStepsOf(node.design.id, node.record).map((step) =>
            run({ key: step.key, who: step.who, what: step.what, quiet: false }),
          )
        : [],
      marks: node.hung.map((hung) => lineageMark(hung, open, node)),
    })),
  };
}

// lineageMark is the rail's mark of an epic or contract, open when it is the open thing. An epic's mark reads the detail its
// tree row's mark reads, grey while its design's start order holds it.
function lineageMark(hung: Hung, open: string, node?: DesignNode): LineageMark {
  const epic = hung.kind === "epic" && hung.contract?.state !== "proposed" ? hung : null;
  const held = epic !== null && node !== undefined && orderWaitOf(node.design, epic.listed.id) !== "";
  const detail = epic === null ? null : held ? unreachedMark(nodeMarkDetail(epic)) : nodeMarkDetail(epic);
  return {
    key: hung.key,
    kind: epic === null ? "contract" : "epic",
    name: hungName(hung),
    open: hung.key === open,
    detail,
    ended: epic !== null && !epic.listed.live,
  };
}

// FlyoutRow is one row of a tile's flyout: a conversation's row, which waits on you or is new, or a hung epic or contract
// that waits on you, with its name, what it asks, and when it last changed.
export type FlyoutRow =
  | { kind: "row"; key: string; row: Row }
  | { kind: "hung"; key: string; name: string; ask: string; changed: number };

// FlyoutModel is what a tile's flyout holds: the project's key, name and path, its counts in words ("" for a zero
// count), the rows that wait on you, oldest first, then the new rows, and the line that counts the rest ("" when there
// is no rest).
export interface FlyoutModel {
  key: string;
  name: string;
  path: string;
  waits: string;
  fresh: string;
  rows: FlyoutRow[];
  rest: string;
}

// flyoutOf is the flyout of a project at now, in unix seconds. Its rows are what waits on you in waitOrder's order, which
// w scoped to the project walks, then each unseen conversation not already listed, in the tree and behind the ended
// line. The rest counts the tree's other conversation rows and hung or folded things, none of which waits, and the
// conversations behind the ended line.
export function flyoutOf(project: Project, now: number): FlyoutModel {
  const convos = [...project.convos, ...project.ended];
  const waiting = waitOrder([project]).map((key) => flyoutRow(convos, key, now));
  const listed = new Set(waiting.map((row) => row.key));
  const fresh = freshConvos(project);
  const unseen = fresh.flatMap((convo): FlyoutRow[] =>
    convo.row === null || listed.has(convo.key) ? [] : [{ kind: "row", key: convo.key, row: convo.row }],
  );
  const rows = [...waiting, ...unseen];
  const shown = new Set(rows.map((row) => row.key));
  const entries = project.convos.flatMap((convo) => [
    ...(convo.row === null ? [] : [convo.key]),
    ...[...convo.hung, ...convo.folded].map((hung) => hung.key),
  ]);
  const more = entries.filter((key) => !shown.has(key)).length;
  const rest = [more > 0 ? `and ${more} more, none waiting` : "", project.ended.length > 0 ? `${project.ended.length} ended` : ""];
  return {
    key: project.key,
    name: project.name,
    path: project.path,
    waits: waiting.length === 0 ? "" : `${waiting.length} ${waiting.length === 1 ? "waits" : "wait"}`,
    fresh: fresh.length === 0 ? "" : `${fresh.length} new`,
    rows,
    rest: rest.filter((part) => part !== "").join(" · "),
  };
}

// flyoutRow is the flyout's row for a counted thing's item key: the conversation whose row it is, or the hung epic or
// contract it names, with that thing's ask.
function flyoutRow(convos: readonly Convo[], key: string, now: number): FlyoutRow {
  for (const convo of convos) {
    if (convo.row !== null && convo.key === key) {
      return { kind: "row", key, row: convo.row };
    }
    const hung = convo.hung.find((candidate) => candidate.key === key);
    if (hung !== undefined) {
      return { kind: "hung", key, name: hungName(hung), ask: epicRowWords(hung, now).blocker, changed: changedOf(hung) };
    }
    const node = (convo.designs ?? []).find((candidate) => candidate.key === key);
    if (node !== undefined) {
      const name = designName(node.design.id);
      return { kind: "hung", key, name, ask: designAsks(node.design, node.record), changed: Number(node.design.created) };
    }
  }
  throw new Error(`waitOrder named ${key}, which its project does not hold`);
}

// isLive says a conversation in the tree is working, or an epic hung under it has running steps.
function isLive(convo: Convo): boolean {
  return convo.row?.state === "working" || convo.hung.some((hung) => hung.kind === "epic" && hung.block.full);
}

// holds says the project is the open key, or one of its conversations, in the tree or behind the ended line, is, or has
// a hung or folded thing that is.
function holds(project: Project, open: string): boolean {
  if (project.key === open) {
    return true;
  }
  return [...project.convos, ...project.ended].some(
    (convo) =>
      convo.key === open || convo.hung.some((hung) => hung.key === open) || convo.folded.some((hung) => hung.key === open),
  );
}

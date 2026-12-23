import type { Row } from "./rows";
import type { Convo, Project } from "./tree";
import { countsOf, freshConvos, projectWaiting, waitOrder } from "./treefilter";

// RailTileModel is one project's tile on the collapsed inbox's rail: its key, its whole name, its waiting count, its
// dots, whether it is quiet, whether it holds the open page, and its title.
export interface RailTileModel {
  key: string;     // the project key
  name: string;    // the project's whole name, set sideways on the tile
  n: number;       // projectWaiting(project)
  live: boolean;   // a conversation in the tree is working
  fresh: boolean;  // countsOf([project]).fresh > 0
  quiet: boolean;  // nothing waits on you and nothing is new: n is 0 and fresh is false
  cur: boolean;    // the project holds the open page
  title: string;   // "<name>" or "<name>: <n> wait on you" ("waits" when n is 1)
}

// railTiles is a tile per project, in the tree's order. open is the open page's item key or project key, "" for none.
export function railTiles(projects: readonly Project[], open: string): RailTileModel[] {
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
    };
  });
}

// FlyoutRow is one row of a tile's flyout: a conversation's row, which waits on you or is new, by its key.
export interface FlyoutRow {
  key: string;
  row: Row;
}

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

// flyoutOf is the flyout of a project. Its rows are what waits on you in waitOrder's order, then each unseen conversation
// not already listed, in the tree and behind the ended line. The rest counts the tree's other conversations, none of which
// waits, and the conversations behind the ended line.
export function flyoutOf(project: Project): FlyoutModel {
  const convos = new Map([...project.convos, ...project.ended].map((convo) => [convo.key, convo]));
  const waiting = waitOrder([project]).flatMap((key) => {
    const convo = convos.get(key);
    return convo === undefined ? [] : [flyoutRow(convo)];
  });
  const listed = new Set(waiting.map((row) => row.key));
  const fresh = freshConvos(project);
  const rows = [...waiting, ...fresh.filter((convo) => !listed.has(convo.key)).map(flyoutRow)];
  const shown = new Set(rows.map((row) => row.key));
  const more = project.convos.filter((convo) => !shown.has(convo.key)).length;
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

function flyoutRow(convo: Convo): FlyoutRow {
  return { key: convo.key, row: convo.row };
}

// isLive says a conversation in the tree is working.
function isLive(convo: Convo): boolean {
  return convo.row.state === "working";
}

// holds says the project is the open key, or one of its conversations, in the tree or behind the ended line, is.
function holds(project: Project, open: string): boolean {
  return project.key === open || [...project.convos, ...project.ended].some((convo) => convo.key === open);
}

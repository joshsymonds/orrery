import type { Row } from "./rows";

// Convo is a conversation of the tree: its row, and that row's key.
export interface Convo {
  key: string;        // row.key
  row: Row;
}

export interface Project {
  key: string;        // A mapped repository, fleet, host and directory, or nodir
  dir: string;        // the absolute project directory ("" for the nodir card)
  name: string;       // last path element ("~" for the home itself); "No directory"
  path: string;       // the shown path: the whole directory with home as ~ (e.g. "~/code/lighthouse"); "" for nodir
  host: string;       // the host the rows run on, the serving host included; "" for the nodir card
  convos: Convo[];    // in the tree: conversations newest started first
  ended: Convo[];     // behind the project's ended line, newest ended first
}

export type View = "inbox" | "archived";
export interface TreeInput {
  rows: readonly Row[];
  host: string;                                   // the serving host, "" when unknown
  view: View;
}

const homeParents = ["home", "Users"];
const worktreeSuffixes = [".worktrees", "-worktrees"];
const fleetKey = "fleet";
const noDirectoryKey = "nodir";
const noDirectoryName = "No directory";

type Place = Pick<Project, "key" | "dir" | "name" | "path" | "host">;

const noDirectoryPlace: Place = { key: noDirectoryKey, dir: "", name: noDirectoryName, path: "", host: "" };

// Use the exact host and directory for schedule lookup. Preserve the legacy
// blank prefix for the serving host.
export function checkoutKey(dir: string, host: string, serving: string): string {
  // The schedule service cleans directory separators before returning a project.
  const path = dir.replace(/\/+/g, "/").replace(/(.)\/$/, "$1");
  return `${host === serving ? "" : host}|${path}`;
}

// Fold only for legacy grouping. A mapped checkout may be an independent repo
// whose name happens to look like a worktree.
export function projectOf(dir: string, host: string, serving: string, mode: "group" | "checkout" = "group"): Place {
  const parts = dir.split("/").filter((part) => part !== "");
  const homed = parts.length >= 2 && homeParents.includes(parts[0]);
  const head = homed ? parts.slice(0, 2) : [];
  const rest = homed ? parts.slice(2) : parts;
  const folders = mode === "checkout" ? rest : foldWorktrees(rest);
  const absolute = mode === "checkout" ? dir : `/${[...head, ...folders].join("/")}`;
  const path = homed ? (folders.length === 0 ? "~" : `~/${folders.join("/")}`) : absolute;
  const name = folders.length === 0 ? (homed ? "~" : "/") : folders[folders.length - 1];
  return { key: checkoutKey(absolute, host, serving), dir: absolute, name, path, host };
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

function groupKey(row: Row, place: string): string {
  if (row.repositoryId) return "repository:" + row.repositoryId;
  return row.serviceRole === "shipper" ? row.key : place;
}

// buildTree groups the rows the view draws into projects by directory, and orders them. The inbox draws each row that is not
// archived, one that serve reports ended behind its project's ended line; the Archived view draws each archived row in the
// tree. Nothing moves for a state change: only starting, ending, archiving and unarchiving place a row.
export function buildTree(input: TreeInput): Project[] {
  const inbox = input.view === "inbox";
  const projects = new Map<string, Project>();
  // Only the service can join different checkouts. Keep the Shipper's display
  // context stable regardless of listing order or the most recent message.
  const shippers = new Map<string, Row>();
  for (const row of input.rows) {
    if (row.serviceRole === "shipper" && row.repositoryId) shippers.set(row.repositoryId, row);
  }
  for (const row of input.rows) {
    if (row.archived === inbox) {
      continue;
    }
    const context = shippers.get(row.repositoryId ?? "") ?? row;
    const place = row.serviceRole === "scheduler" ? { ...noDirectoryPlace, key: fleetKey, name: "Fleet" }
      : context.project === "" ? noDirectoryPlace : projectOf(context.project, context.host, input.host, context.repositoryId ? "checkout" : "group");
    const group = groupKey(row, place.key);
    let project = projects.get(group);
    if (!project) {
      project = { ...place, key: group, convos: [], ended: [] };
      projects.set(group, project);
    }
    (inbox && row.ended === true ? project.ended : project.convos).push({ key: row.key, row });
  }
  for (const project of projects.values()) {
    project.convos.sort((a, b) =>
      Number(b.row.serviceRole === "shipper") - Number(a.row.serviceRole === "shipper") || byStarted(a, b));
    project.ended.sort(byEndedAt);
  }
  return [...projects.values()].sort(byProjectName);
}

export type ScheduleRoutes = ReadonlyMap<string, string> & {
  readonly roots?: ReadonlySet<string>;
  readonly primaries?: ReadonlyMap<string, string>;
};

// Schedules are still addressed by host and directory. Map a schedule to
// the repository card only if that checkout names a single group. Never
// change a conversation route or merge two groups on a path match.
export function scheduleRoutes(rows: readonly Row[], serving: string): ScheduleRoutes {
  const roots = new Set<string>();
  const routes = new Map<string, string>();
  for (const row of rows) {
    if (!row.project || row.serviceRole === "scheduler") continue;
    const place = checkoutKey(row.project, row.host, serving);
    const group = groupKey(row, row.repositoryId ? place : projectOf(row.project, row.host, serving).key);
    if (row.serviceRole === "shipper" && row.repositoryId) roots.add(place);
    routes.set(place, routes.has(place) && routes.get(place) !== group ? place : group);
  }
  return Object.assign(routes, { roots });
}

// For project actions prefer the open checkout, then the most recent
// working checkout. The card keeps its stable repository route.
export function projectCheckout(project: Project, serving: string, cursor: string): Project {
  const rows = [...project.convos, ...project.ended];
  const checkout = (rows.find(item => item.key === cursor && item.row.project) ??
    rows.find(({ row }) => !row.serviceRole && row.project))?.row;
  if (!checkout?.repositoryId) return project;
  return {...project, ...projectOf(checkout.project, checkout.host, serving, "checkout"), key:project.key};
}

// withProjects adds each project the tree does not hold yet, in the tree's order.
export function withProjects(tree: Project[], more: readonly Project[]): Project[] {
  const added = new Map(more.map((project) => [project.key, project]));
  for (const project of tree) added.delete(project.key);
  return added.size === 0 ? tree : [...tree, ...added.values()].sort(byProjectName);
}

// compareText orders two strings by their code units.
function compareText(left: string, right: string): number {
  return left < right ? -1 : left > right ? 1 : 0;
}

// byStarted orders a project's conversations newest started first, ties by key. A row with no start (0) comes after every
// row with one, since no start is the smallest.
function byStarted(left: Convo, right: Convo): number {
  return (right.row.started ?? 0) - (left.row.started ?? 0) || compareText(left.key, right.key);
}

// byEndedAt orders a project's ended line newest ended first, ties by key.
function byEndedAt(left: Convo, right: Convo): number {
  return (right.row.endedAt ?? 0) - (left.row.endedAt ?? 0) || compareText(left.key, right.key);
}

// byProjectName orders projects by name, lowercased, then path, host and key, with No directory last.
function byProjectName(left: Project, right: Project): number {
  return (
    Number(right.key === fleetKey) - Number(left.key === fleetKey) ||
    Number(left.key === noDirectoryKey) - Number(right.key === noDirectoryKey) ||
    compareText(left.name.toLowerCase(), right.name.toLowerCase()) ||
    compareText(left.path, right.path) ||
    compareText(left.host, right.host) ||
    compareText(left.key, right.key)
  );
}

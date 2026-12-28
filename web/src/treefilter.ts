import { waitsOnYou } from "./rows";
import type { Convo, Project } from "./tree";

// Narrow is the chip the tree is narrowed by: none, what waits on you, or what is new (unseen).
export type Narrow = "" | "waiting" | "new";
export interface Counts { waiting: number; fresh: number }

// countsOf is the two chips: the conversations in the tree that wait on you, and the unseen rows, each once.
export function countsOf(projects: readonly Project[]): Counts {
  let waiting = 0;
  let fresh = 0;
  for (const project of projects) {
    waiting += waitingConvos(project).length;
    fresh += freshConvos(project).length;
  }
  return { waiting, fresh };
}

// projectWaiting is a folded project's waiting number: what countsOf counts over that project alone.
export function projectWaiting(project: Project): number {
  return waitingConvos(project).length;
}

// narrow keeps what the chip names: the projects with a waiting conversation, each keeping its waiting conversations; or
// the projects with an unseen row, each keeping its unseen conversations. Either way no ended line is kept. "" keeps every
// project as it is.
export function narrow(projects: readonly Project[], by: Narrow): Project[] {
  if (by === "") {
    return [...projects];
  }
  const kept: Project[] = [];
  for (const project of projects) {
    const convos = by === "waiting" ? waitingConvos(project) : freshConvos(project);
    if (convos.length > 0) {
      kept.push({ ...project, convos, ended: [] });
    }
  }
  return kept;
}

// waitOrder is the key of each conversation that waits on you, oldest change first, ties by key.
export function waitOrder(projects: readonly Project[]): string[] {
  return projects
    .flatMap(waitingConvos)
    .sort((left, right) => left.row.changed - right.row.changed || (left.key < right.key ? -1 : left.key > right.key ? 1 : 0))
    .map((convo) => convo.key);
}

// search keeps the projects with a conversation that holds every word, ignoring case. Ended conversations are searched the
// same way.
export function search(projects: readonly Project[], words: readonly string[]): Project[] {
  const needles = words.map((word) => word.toLowerCase());
  const kept: Project[] = [];
  for (const project of projects) {
    const matching = ({ row }: Convo) =>
      matches([row.label, row.state, row.host, row.project, row.roleStatus ?? "", project.name, project.path], needles);
    const convos = project.convos.filter(matching);
    const ended = project.ended.filter(matching);
    // A project held in the tree by its scheduled work alone is found by its own words.
    const bare = project.convos.length + project.ended.length === 0 && matches([project.host, project.name, project.path], needles);
    if (convos.length > 0 || ended.length > 0 || bare) {
      kept.push({ ...project, convos, ended });
    }
  }
  return kept;
}

// freshConvos is each conversation of a project whose row is unseen: in the tree, then behind the ended line.
export function freshConvos(project: Project): Convo[] {
  return [...project.convos, ...project.ended].filter(({ row }) => row.unseen && !row.archived);
}

// waitingConvos is each conversation of a project's tree that waits on you.
function waitingConvos(project: Project): Convo[] {
  return project.convos.filter(({ row }) => waitsOnYou(row));
}

// matches says every needle appears in one of the fields, ignoring case: a word does not span two fields.
function matches(fields: string[], needles: string[]): boolean {
  return needles.every((needle) => fields.some((field) => field.toLowerCase().includes(needle)));
}

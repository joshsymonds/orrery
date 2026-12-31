import type { Row } from "./rows";
import { projectOf } from "./tree";

export interface Target {
  host: string;
  dir: string;
  repositoryId: string;
}
export type Home = Target & {id: string; name: string};

export function checkout(target: Target): Home {
  const {host, dir, repositoryId} = target;
  return {host, dir, repositoryId, id: repositoryId ? JSON.stringify(["repository",repositoryId])
    : JSON.stringify(["directory",host,dir]), name: projectOf(dir,host,"","checkout").name};
}

export function rowCheckout(row: Row): Home | undefined {
  if (!row.host || !row.project.startsWith("/")) return;
  return checkout({host:row.host, dir:row.project, repositoryId:row.repositoryId ?? ""});
}

interface Entry {
  row?: Row;
  id: string;
  title: string;
  preview: string;
  activity: string;
  unread: boolean;
  director: boolean;
  sessionId?: string;
  unavailable?: string;
}
export interface Project {
  repositoryId?: string;
  id: string;
  name: string;
  targets: Home[];
  chats: Entry[];
}

export function fieldInventory(targets: Target[], rows: Row[], homes: ReadonlyMap<string, Home>, unlisted?: Home, desktop = false) {
  const projects = new Map<string,Project>();
  const sessions = new Map<string,{row: Row; home: Home; choices: Entry[]}>();
  // A remembered Field home survives a move. It is never authority to run
  // in a checkout that the current machine now maps to another repository.
  const location = (t: Target) => JSON.stringify([t.host,t.dir]);
  const current = new Map(targets.map(t => [location(t),checkout(t).id]));
  const added = new Set<string>();
  const add = (home: Home) => {
    const project = projects.get(home.id) ?? {id:home.id, name:home.name, targets:[], chats:[]} as Project;
    if (home.repositoryId) project.repositoryId = home.repositoryId;
    const key = location(home);
    const mapped = current.get(key);
    const identity = JSON.stringify([home.id,key]);
    if (home.dir && home.host && (!mapped || mapped === home.id) && !added.has(identity)) {
      added.add(identity);
      project.targets.push(home);
    }
    projects.set(home.id, project);
    return project;
  };
  for (const target of targets) add(checkout(target));
  if (unlisted) add(unlisted);
  const duplicates = new Set<string>();
  const seen = new Set<string>();
  for (const row of rows) {
    for (const id of [...(row.archiveId ? ["session:"+row.archiveId] : []), ...(row.directorDesigns ?? []).map(d => "design:"+d)]) {
      if (seen.has(id)) duplicates.add(id);
      seen.add(id);
    }
  }
  for (const row of rows) {
    const live = rowCheckout(row);
    const session = row.archiveId;
    const home = homes.get(session) ?? live ?? (desktop ? detached : undefined);
    if (!home) continue;
    if (row.serviceRole) {
      // A Shipper is itself evidence of a repository, even with no
      // checkout inventory or ordinary conversations.
      if (desktop && row.serviceRole === "shipper" && row.repositoryId && !row.archived) {
        const bound = checkout({host:row.host, dir:row.project, repositoryId:row.repositoryId});
        add({...bound, name:row.project ? bound.name : row.repositoryId});
      }
      continue;
    }
    const project = add(home);
    if (live && live !== home && live.id === home.id) add(live);
    if (row.archived) continue;
    const unavailable = desktop && !session && row.unbound && !row.liveIdentity ? "No conversation is bound to this pane."
      : !session && !desktop ? "Live pane only. No durable session to reopen."
      : duplicates.has("session:"+session) ? "Multiple rows for this session. Refresh to retry." : undefined;
    const choices: Entry[] = [];
    if (session && !unavailable) sessions.set(session, {row,home,choices});
    const designs = row.directorDesigns?.length ? row.directorDesigns : [""];
    for (const design of designs) {
      const reason = unavailable || (design && duplicates.has("design:"+design) ? "Ambiguous Director binding" : undefined);
      const entry = {
        ...(desktop && {row}),
        id: JSON.stringify([design || null,session || row.key]), title:design || row.label || "Conversation",
        preview:(row.question || row.summary || row.conversationSummary || "").slice(0,512),
        director:!!design, sessionId:reason ? undefined : session || undefined, unavailable:reason,
        activity:row.state === "done" ? "Completed" : row.state, unread:row.unseen,
      };
      project.chats.push(entry);
      if (!reason) choices.push(entry);
    }
  }
  if (desktop && !projects.size) add(detached);
  const names = new Set<string>();
  const repeated = new Set<string>();
  for (const project of projects.values()) {
    if (names.has(project.name)) repeated.add(project.name);
    names.add(project.name);
  }
  for (const project of projects.values()) {
    if (!repeated.has(project.name)) continue;
    if (!project.targets.length) { project.name += " · no current checkout"; continue; }
    const {host,dir} = project.targets[0];
    project.name += " · " + host + " " + dir;
  }
  return {projects, sessions};
}


const detached: Home = {id:"detached",name:"No project",host:"",dir:"",repositoryId:""};

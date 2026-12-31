import { useLayoutEffect, useMemo, useState } from "preact/hooks";
import { checkout, type Home } from "../fieldprojects";
import { resolveProject, useConversationModels } from "../fieldservices";
import { FieldStarter, useFieldStarts, type FieldStart } from "../fieldstarter";
import type { Square } from "../fieldstarter/starts";
import { liveHosts } from "../hostreach";
import { startedSession } from "../started";
import type { AppInputs } from "./context";
import { durableSession, type Workspace } from "./contracts";
import { orphanWindows } from "./orphans";
import type { Controls } from "./tabs";

interface Receipt { session: string; id?: string }

// The former Field strip journal used a preallocated tab id. New opens use
// native selection, so their receipt is keyed by durable session alone.
function journal(local: string, windowId: string) {
  const key = "vada.field.confirmed."+local;
  const legacy = "vada.field.tabs."+JSON.stringify([local,windowId]);
  const pending = new Map<string,Receipt>();
  const opening = new Set<string>();
  let last: Workspace | undefined;
  let listing: AppInputs["rows"] | undefined;
  let previous: {order:string[]; confirmed?:Receipt[]} | null = null;
  try {
    previous = JSON.parse(window.localStorage.getItem(legacy) ?? "null");
    for (const item of previous?.confirmed ?? []) {
      if (item?.id && previous?.order.includes(item.id) && typeof item.session === "string" && item.session)
        pending.set(item.session,item);
    }
  } catch { previous = null; }
  try {
    for (const session of JSON.parse(window.localStorage.getItem(key) ?? "[]")) {
      if (typeof session === "string" && session) pending.set(session,{session});
    }
  } catch { /* Ignore a damaged receipt list. */ }
  function save() {
    try {
      const ids = [...pending.values()].filter(item => !item.id).map(item => item.session);
      if (ids.length) window.localStorage.setItem(key,JSON.stringify(ids));
      else window.localStorage.removeItem(key);
      if (previous?.confirmed?.length) {
        previous.confirmed = previous.confirmed.filter((item) => pending.has(item.session));
        window.localStorage.setItem(legacy,JSON.stringify(previous));
      }
      return true;
    } catch { return false; }
  }
  function accept(sessions: string[]) {
    for (const session of sessions) pending.set(session,{session});
    last = undefined;
    return save();
  }
  return {
    accept,
    transfer(workspace: Workspace, receive: typeof accept) {
      if (!pending.size) return;
      const tabs = workspace.windows.flatMap(w => [...w.tabs,...w.recent]);
      const ids = new Set(tabs.map(tab => tab.id));
      const missing = [...pending.values()].filter(item => !item.id || !ids.has(item.id));
      if (missing.length && !receive(missing.map(item => item.session))) return;
      pending.clear();
      save();
    },
    confirmed: () => pending.keys(),
    record(starts: FieldStart[]) {
      return accept(starts.map(start => start.id));
    },
    recover(workspace: Workspace, controls: Controls, rows: AppInputs["rows"]) {
      if (!pending.size || (last === workspace && listing === rows)) return;
      listing = rows;
      last = workspace;
      const tabs = workspace.windows.flatMap(w => [...w.tabs,...w.recent]);
      const tabIds = new Set(tabs.map(tab => tab.id));
      const sessions = new Set(tabs.flatMap(tab => tab.panes.map(p => durableSession(p.target))));
      let changed = false;
      for (const [session,{id}] of pending) {
        if ((id && tabIds.has(id)) || sessions.has(session)) {
          pending.delete(session);
          opening.delete(session);
          changed = true;
        } else if (!opening.has(session)) {
          opening.add(session);
          // The native queue reports send failures. Only a snapshot proves
          // completion, so a later snapshot or listing can retry the open.
          const settled = () => opening.delete(session);
          void controls.open({kind:"session",session},"select").then(settled,settled);
        }
      }
      if (changed) save();
    },
  };
}

function repository(start: FieldStart) {
  if (start.expectedRepositoryId) return start.expectedRepositoryId;
  try {
    const [kind,id] = JSON.parse(start.project);
    if (kind === "repository" && typeof id === "string") return id;
  } catch { /* Older draft without a repository binding. */ }
  return "";
}

export function useDesktopStarts(app: AppInputs, scope: string, controls: Controls, workspace: Workspace | undefined,
  saveHome: (session:string, home:Home, square?:Square) => boolean) {
  const bridge = controls.scope;
  const owner = app.host?.ownerScope;
  const local = owner && bridge && scope === JSON.stringify([owner,bridge.profile])
    ? JSON.stringify([scope,bridge.window]) : "";
  const receipts = useMemo(() => local && bridge ? journal(local,bridge.window) : undefined,[local]);
  const hosts = liveHosts(app.host ?? null,app.now);
  const [active,setForm] = useState<{local:string; key:string; picking:boolean}>();
  const form = active?.local === local ? active : undefined;
  let listed: Set<string> | undefined;
  const sessionIds = () => listed ??= new Set(app.rows
    .filter(row => row.kind === "session" && row.archiveKind === "headless").map(row => row.id));
  const starts = useFieldStarts(app.clients,local,original => {
    setForm(current => current?.key === original.key ? undefined : current);
  },local ? undefined : null,{
    reachable: host => !!local && hosts.includes(host),
    record(originals) {
      const durable = receipts?.record(originals);
      const saved = new Set<string>();
      const known = sessionIds();
      let refresh = false;
      for (const original of originals) {
        const {id,host,dir,square,harness,model} = original;
        const repositoryId = repository(original);
        if (!saveHome(id,checkout({host,dir,repositoryId}),square) || !durable) continue;
        saved.add(id);
        if (!known.has(id)) {
          app.onSessionStarted?.({...startedSession(id,app.now),host,project:dir,harness,model,repositoryId});
          refresh = true;
        }
      }
      if (refresh) app.onRetry?.();
      return saved;
    },
  });
  const windows = JSON.stringify(workspace?.windows.map(w => w.id));
  useLayoutEffect(() => {
    if (!receipts || !workspace || workspace.windows[0]?.id !== bridge?.window) return;
    for (const id of orphanWindows(scope,workspace.windows.map(w => w.id))) {
      const source = JSON.stringify([scope,id]);
      const previous = journal(source,id);
      if (starts.adopt(source,new Set(previous.confirmed()))) {
        previous.transfer(workspace,receipts.accept);
      }
    }
  },[starts,receipts,windows]);
  useLayoutEffect(() => {
    if (!receipts || ![...starts.entries()].some(([,draft]) => draft.pending)) return;
    // A crash can leave both the receipt and its original pending draft.
    starts.reconcile([...receipts.confirmed(), ...sessionIds()]);
  },[starts,receipts,app.rows,windows]);
  useLayoutEffect(() => {
    if (workspace) receipts?.recover(workspace,controls,app.rows);
  });
  function resume(key: string) {
    if (local && starts.get(key)) setForm({local,key,picking:false});
  }
  function start(target?: Home, square?: Square) {
    if (!local) return;
    const key = crypto.randomUUID();
    starts.open(key,target ? {project:target.id,name:target.name,host:target.host,dir:target.dir} :
      {project:"",name:"Choose a folder",host:hosts[0] ?? "",dir:""},square);
    resume(key);
  }
  const draft = form && starts.get(form.key);
  const pick = form?.picking && draft ? {
    project:draft.project,
    onChoose: (square:Square) => { starts.place(form.key,square); resume(form.key); },
    onCancel: () => resume(form.key),
  } : undefined;
  const overlay = form && draft && !pick && <FieldStarter key={form.key} starts={starts} draftKey={form.key}
    clients={app.clients} hosts={hosts} sheet={false} useCatalog={useConversationModels}
    resolve={async (host,dir,signal) => {
      const home = checkout({host,...await resolveProject(app.clients,host,dir,signal)});
      const target = {...home,project:home.id};
      if (!signal.aborted) starts.bindSquare(form.key,target);
      return target;
    }} onClose={() => { starts.dismiss(form.key); setForm(undefined); }} onPick={() => setForm({...form,picking:true})}/>;
  return {starts,start,resume,overlay,pick};
}
